package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

func TestCtrlCAtTheIdlePromptClearsTheLine(t *testing.T) {
	testutil.WithColor(t, true)
	EditWithoutTerminalForTest(t)
	input, keys := keyPipe(t)
	var checks atomic.Int32
	events := &PromptEvents{Interrupt: func(bool) bool { checks.Add(1); return false }}
	// The prompt's context ends the way the app ends it on Ctrl-C: a plain cancel.
	ctx, cancel := context.WithCancel(context.Background())
	result := editInBackground(t, ctx, input, events)
	io.WriteString(keys, "typed")
	testutil.WaitFor(t, "the keys", func() bool { return checks.Load() == 6 })
	cancel()
	if r := <-result; !errors.Is(r.err, context.Canceled) || input.Partial != "" {
		t.Fatalf("Ctrl-C should clear the line as before: %v, partial %q", r.err, input.Partial)
	}

	// A toolchain whose signal.NotifyContext cancels with a cause naming the signal is
	// still the user's Ctrl-C: the line is cleared.
	ctx, cancelCause := context.WithCancelCause(context.Background())
	checks.Store(0)
	result = editInBackground(t, ctx, input, events)
	io.WriteString(keys, "typed")
	testutil.WaitFor(t, "the keys", func() bool { return checks.Load() == 6 })
	cancelCause(errors.New("interrupt signal received"))
	if r := <-result; !errors.Is(r.err, context.Canceled) || input.Partial != "" {
		t.Fatalf("Ctrl-C with a cause should clear the line: %v, partial %q", r.err, input.Partial)
	}

	// Ctrl-G gives way to the picker and keeps the text for the prompt after it.
	result = editInBackground(t, context.Background(), input, events)
	io.WriteString(keys, "hi\x07")
	if r := <-result; !errors.Is(r.err, ErrOpenAgents) || input.Partial != "hi" {
		t.Fatalf("got %v, partial %q", r.err, input.Partial)
	}
}

func TestCtrlGOpensTheAgentsPicker(t *testing.T) {
	e := &promptEditor{}
	if done, err := typeKeys(t, e, "h", "i", "\x07"); !done || !errors.Is(err, ErrOpenAgents) || string(e.buf) != "hi" {
		t.Fatalf("got done=%v err=%v buf=%q", done, err, string(e.buf))
	}

	// During a turn it leaves a marker: /agents runs first once the turn is over.
	ResetQueueForTest(t)
	TypeForTest("later\r")
	queueKey("\x07")
	TypeForTest("typing")
	if len(LineQueued) == 0 {
		t.Error("Ctrl-G should wake the attach view")
	}
	turnQueue.capturing = true
	lines, _ := queuedInputLines(80)
	if !strings.Contains(style.StripANSI(strings.Join(lines, "\n")), "queued  /agents") {
		t.Errorf("the marker should show: %q", lines)
	}
	if text, ok := NextQueuedInput(); !ok || text != "/agents" {
		t.Fatalf("got %q %v", text, ok)
	}
	if text, _ := NextQueuedInput(); text != "later" || turnQueue.editorText() != "typing" {
		t.Fatalf("got %q, editor %q", text, turnQueue.editorText())
	}
	// After an interrupted turn the marker is dropped, not put in the prompt.
	queueKey("\x07")
	input := NewLineReader(strings.NewReader(""))
	ReturnQueueToPrompt(input)
	if input.Partial != "" || turnQueue.openAgents {
		t.Fatalf("got %q", input.Partial)
	}
}

func TestEditPromptGivesWayToAgentEventsAndKeepsTheText(t *testing.T) {
	testutil.WithColor(t, true)
	EditWithoutTerminalForTest(t)
	input, keys := keyPipe(t)
	changed := make(chan struct{}, 1)
	var checks atomic.Int32
	var fire, footers atomic.Int32
	events := &PromptEvents{
		Changed: changed,
		Interrupt: func(empty bool) bool {
			checks.Add(1)
			return fire.Load() == 1
		},
		Footer: func() string { footers.Add(1); return "FOOTER" },
	}
	result := editInBackground(t, context.Background(), input, events)
	io.WriteString(keys, "ab")
	testutil.WaitFor(t, "two keys", func() bool { return checks.Load() == 3 })
	// A nudge that changes nothing only redraws the footer.
	changed <- struct{}{}
	testutil.WaitFor(t, "the footer redrawn", func() bool { return footers.Load() == 2 })
	fire.Store(1)
	changed <- struct{}{}
	if r := <-result; !errors.Is(r.err, ErrEvent) || input.Partial != "ab" || r.text != "" {
		t.Fatalf("got %v, partial %q", r.err, input.Partial)
	}

	// The prompt comes back with the text, and goes on from there.
	fire.Store(0)
	result = editInBackground(t, context.Background(), input, events)
	io.WriteString(keys, "c\r")
	if r := <-result; r.err != nil || r.text != "abc" || input.Partial != "" {
		t.Fatalf("got %v %q, partial %q", r.err, r.text, input.Partial)
	}

	// A context ended to make the prompt give way keeps the text too.
	ctx, cancel := context.WithCancelCause(context.Background())
	checks.Store(0)
	result = editInBackground(t, ctx, input, events)
	io.WriteString(keys, "xy")
	testutil.WaitFor(t, "two keys", func() bool { return checks.Load() == 3 })
	cancel(fmt.Errorf("an agent event: %w", errPromptYield))
	if r := <-result; !errors.Is(r.err, context.Canceled) || input.Partial != "xy" {
		t.Fatalf("got %v, partial %q", r.err, input.Partial)
	}
}

func TestEditorAttachesImages(t *testing.T) {
	attacher := &fakeAttacher{}
	e := &promptEditor{images: attacher}
	for _, key := range []string{"l", "o", "o", "k", "\x16"} {
		e.handleKey(key)
	}
	if string(e.buf) != "look [image 1] " {
		t.Fatalf("Ctrl-V: %q", string(e.buf))
	}
	for _, key := range append([]string{pasteStart}, append(strings.Split("/tmp/a.png", ""), pasteEnd)...) {
		e.handleKey(key)
	}
	if string(e.buf) != "look [image 1] [image 2] " {
		t.Fatalf("pasted path: %q", string(e.buf))
	}
	for _, key := range append([]string{pasteStart}, append(strings.Split("plain", ""), pasteEnd)...) {
		e.handleKey(key)
	}
	if !strings.HasSuffix(string(e.buf), "plain") || attacher.pasted[1] != "plain" {
		t.Fatalf("plain paste: %q", string(e.buf))
	}

	attacher.pasteErr = errors.New("the clipboard holds no image")
	e.handleKey("\x1bv")
	if !strings.Contains(e.render("footer", 80), "the clipboard holds no image") {
		t.Error("the reason should replace the footer")
	}
	e.handleKey("x")
	if strings.Contains(e.render("footer", 80), "clipboard") {
		t.Error("the notice should go with the next key")
	}

	// Without an attacher, as in the fuzz test, Ctrl-V does nothing.
	plain := &promptEditor{}
	plain.handleKey("\x16")
	if len(plain.buf) != 0 {
		t.Error("Ctrl-V inserted text")
	}
}

// An agent event while a paste is coming in waits for the paste to end: the rest of it
// would otherwise be typed into the next prompt and its newline would send the line.
func TestIdlePromptDoesNotGiveWayInTheMiddleOfAPaste(t *testing.T) {
	testutil.WithColor(t, true)
	EditWithoutTerminalForTest(t)
	input, keys := keyPipe(t)
	changed := make(chan struct{}, 1)
	var checks, fire, footers atomic.Int32
	events := &PromptEvents{
		Changed: changed,
		Interrupt: func(empty bool) bool {
			checks.Add(1)
			return fire.Load() == 1
		},
		Footer: func() string { footers.Add(1); return "FOOTER" },
	}
	result := editInBackground(t, context.Background(), input, events)
	testutil.WaitFor(t, "the prompt", func() bool { return checks.Load() == 1 })
	io.WriteString(keys, pasteStart+"rm -rf build")
	// Wake the prompt until a wake finds it inside the paste: interrupt is only asked
	// outside one, so a redraw with no check means the paste has begun.
	inPaste := false
	for range 50 {
		before, redraws := checks.Load(), footers.Load()
		changed <- struct{}{}
		testutil.WaitFor(t, "the redraw", func() bool { return footers.Load() > redraws })
		if checks.Load() == before {
			inPaste = true
			break
		}
	}
	if !inPaste {
		t.Fatal("the paste never began")
	}
	// Now an event arrives with the paste still coming in.
	fire.Store(1)
	redraws := footers.Load()
	changed <- struct{}{}
	select {
	case r := <-result:
		t.Fatalf("the prompt gave way mid-paste: %v, partial %q", r.err, input.Partial)
	case <-time.After(5 * time.Second):
		t.Fatal("the wake was not handled")
	case <-waitChan(func() bool { return footers.Load() > redraws }):
	}
	fire.Store(0)
	io.WriteString(keys, "\rsecond"+pasteEnd+"\r")
	if r := <-result; r.err != nil || r.text != "rm -rf build\nsecond" {
		t.Fatalf("got %v %q", r.err, r.text)
	}
}

func TestPromptEditorEditing(t *testing.T) {
	e := &promptEditor{}
	typeKeys(t, e, "h", "e", "l", "o", "\x1b[D", "l", "\x01", ">", "\x05", "!", "\x7f", "\x1b[Z", "\x07")
	if string(e.buf) != ">hello" || e.pos != len(e.buf) {
		t.Fatalf("got %q at %d", string(e.buf), e.pos)
	}
	typeKeys(t, e, " ", "w", "o", "r", "l", "d", "\x17")
	if string(e.buf) != ">hello " {
		t.Fatalf("Ctrl-W left %q", string(e.buf))
	}
	typeKeys(t, e, "\x1b[H", "\x1b[3~", "\x0b")
	if string(e.buf) != "" {
		t.Fatalf("Delete then Ctrl-K left %q", string(e.buf))
	}
	if done, err := e.handleKey("\x04"); !done || !errors.Is(err, io.EOF) {
		t.Fatalf("Ctrl-D on an empty line: done=%v err=%v, want io.EOF", done, err)
	}
}

func TestPromptEditorEnterRunsSelectedCommand(t *testing.T) {
	e := &promptEditor{}
	if done, _ := typeKeys(t, e, "/", "m", "o", "\r"); !done || string(e.buf) != "/model" {
		t.Fatalf("got %q done=%v, want /model submitted", string(e.buf), done)
	}

	e = &promptEditor{}
	typeKeys(t, e, "/", "r", "e", "\x1b[B", "\x1b[B", "\x1b[B", "\x1b[A", "\r")
	if string(e.buf) != "/reset" {
		t.Fatalf("Down, Down, Down (wrapping), Up selected %q, want /reset", string(e.buf))
	}

	// Text that already names a command is submitted as typed, alias included.
	e = &promptEditor{}
	typeKeys(t, e, "/", "n", "e", "w", "\r")
	if string(e.buf) != "/new" {
		t.Fatalf("exact alias was replaced: %q", string(e.buf))
	}

	// Esc closes the menu, so Enter sends what was typed.
	e = &promptEditor{}
	typeKeys(t, e, "/", "m", "\x1b", "\r")
	if string(e.buf) != "/m" {
		t.Fatalf("Enter after Esc gave %q, want /m", string(e.buf))
	}
}

func TestPromptEditorMultiLine(t *testing.T) {
	e := &promptEditor{}
	// Ctrl-J, Alt-Enter and a backslash before Enter all start a new line.
	if done, _ := typeKeys(t, e, "a", "\n", "b", "\x1b\r", "c", "\\", "\r", "d"); done {
		t.Fatal("expected no submit")
	}
	if string(e.buf) != "a\nb\nc\nd" {
		t.Fatalf("got %q", string(e.buf))
	}
	// Up and Down move between lines when no menu is open; Home and Ctrl-U act on the
	// current line only.
	typeKeys(t, e, "\x1b[A", "\x1b[A", "\x01", "X", "\x1b[B", "\x05", "\x15")
	if string(e.buf) != "a\nXb\n\nd" {
		t.Fatalf("got %q", string(e.buf))
	}
	if done, _ := typeKeys(t, e, "\r"); !done {
		t.Fatal("expected Enter to submit")
	}
}

func TestPromptEditorPasteKeepsLineBreaks(t *testing.T) {
	e := &promptEditor{}
	done, _ := typeKeys(t, e, pasteStart, "l", "1", "\r", "l", "2", "\t", "x", pasteEnd)
	if done || string(e.buf) != "l1\nl2    x" {
		t.Fatalf("got %q done=%v", string(e.buf), done)
	}
	if e.completions() != nil {
		t.Fatal("expected no menu for multi-line text")
	}
}

func TestPromptEditorRenderMultiLine(t *testing.T) {
	testutil.WithColor(t, true)
	e := &promptEditor{}
	e.setText("one\ntwo")
	out := style.StripANSI(e.render("F", 40))
	if !strings.Contains(out, "❯ one\n  two\n") || e.cursorRow != 1 {
		t.Fatalf("got %q cursorRow=%d", out, e.cursorRow)
	}
}

func TestPromptEditorRenderShowsMenuInPlaceOfFooter(t *testing.T) {
	testutil.WithColor(t, true)
	e := &promptEditor{}
	typeKeys(t, e, "/", "u")
	out := e.render("FOOTER", 40)
	plain := style.StripANSI(out)
	if strings.Contains(plain, "FOOTER") || !strings.Contains(plain, "/undo") {
		t.Fatalf("menu not drawn in place of the footer: %q", plain)
	}
	// Prompt row, rule and one menu row were printed: the cursor goes back up two
	// rows to column 2 + len("/u") + 1.
	if !strings.HasSuffix(out, "\x1b[2A\x1b[5G") {
		t.Fatalf("cursor not returned to the input: %q", out)
	}

	typeKeys(t, e, "\x7f", "\x7f", "x")
	if out := style.StripANSI(e.render("FOOTER", 40)); !strings.Contains(out, "FOOTER") {
		t.Fatalf("footer missing without a menu: %q", out)
	}
}

func TestPromptEditorRenderWrapsLongInput(t *testing.T) {
	testutil.WithColor(t, true)
	e := &promptEditor{}
	// Rows hold 9 cells: the 2-cell prefix and 7 letters, then the indent and "h".
	e.setText("abcdefgh")
	out := e.render("F", 10)
	if e.cursorRow != 1 || !strings.Contains(out, "abcdefg\n  h\n") || !strings.HasSuffix(out, "\x1b[2A\x1b[4G") {
		t.Fatalf("cursorRow=%d out=%q", e.cursorRow, out)
	}
	if again := e.render("F", 10); !strings.HasPrefix(again, "\x1b[1A\r\x1b[J") {
		t.Fatalf("redraw does not start from the prompt row: %q", again)
	}
	if got := e.clear(); got != "\x1b[2A\r\x1b[J" {
		t.Fatalf("clear = %q", got)
	}
}

func TestPromptEditorShowsTheShellHint(t *testing.T) {
	testutil.WithColor(t, true)
	e := &promptEditor{}
	typeKeys(t, e, "!", "l", "s")
	plain := style.StripANSI(e.render("FOOTER", 60))
	if strings.Contains(plain, "FOOTER") || !strings.Contains(plain, "workspace shell") {
		t.Fatalf("expected the shell hint in place of the footer: %q", plain)
	}
	if w := style.VisibleWidth(renderShellHint(30)); w > 29 {
		t.Fatalf("hint is %d wide", w)
	}
}

func TestPromptEditorTabCompletes(t *testing.T) {
	e := &promptEditor{}
	typeKeys(t, e, "/", "e", "f", "\t", "h", "i", "g", "h")
	if string(e.buf) != "/effort high" || e.completions() != nil {
		t.Fatalf("got %q with menu %v, want /effort high and no menu", string(e.buf), e.completions())
	}
}

// editInBackground runs EditPrompt on its own goroutine, with stdout captured.
func editInBackground(t *testing.T, ctx context.Context, input *LineReader, events *PromptEvents) <-chan editResult {
	t.Helper()
	result := make(chan editResult, 1)
	go func() {
		var r editResult
		testutil.CaptureStdout(t, func() {
			r.text, _, r.err = EditPrompt(ctx, input, nil, "", 80, nil, events)
		})
		result <- r
	}()
	return result
}

type editResult struct {
	text string
	err  error
}

type fakeAttacher struct {
	pasteErr error
	pasted   []string
}

func (f *fakeAttacher) PasteClipboard() (string, error) {
	if f.pasteErr != nil {
		return "", f.pasteErr
	}
	return "[image 1]", nil
}

func (f *fakeAttacher) AttachPasted(text string) (string, bool) {
	f.pasted = append(f.pasted, text)
	if strings.HasSuffix(text, ".png") {
		return "[image 2]", true
	}
	return "", false
}

// keyPipe is typed input for the prompt editor.
func keyPipe(t *testing.T) (*LineReader, *io.PipeWriter) {
	t.Helper()
	r, w := io.Pipe()
	t.Cleanup(func() { w.Close() })
	return NewLineReader(r), w
}

func typeKeys(t *testing.T, e *promptEditor, keys ...string) (bool, error) {
	t.Helper()
	for i, key := range keys {
		done, err := e.handleKey(key)
		if done || err != nil {
			if i != len(keys)-1 {
				t.Fatalf("editor finished at key %d of %d", i+1, len(keys))
			}
			return done, err
		}
	}
	return false, nil
}

// waitChan is closed once cond holds.
func waitChan(cond func() bool) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for !cond() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if cond() {
			close(done)
		}
	}()
	return done
}
