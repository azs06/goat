package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

func TestPrintAboveSpinnerKeepsTheBlockUnderTheText(t *testing.T) {
	ResetQueueForTest(t)
	testutil.WithColor(t, true)
	turnQueue.capturing = true
	SetTurnFooter([]string{"FOOTER"})

	out := testutil.CaptureStdout(t, func() {
		PrintAboveSpinner("no spinner\n")
		StartSpinner("Thinking")
		time.Sleep(30 * time.Millisecond)
		RelabelSpinner("Writing")
		PrintAboveSpinner("a streamed line\n")
		StopSpinner()
	})
	plain := style.StripANSI(out)
	line := strings.Index(plain, "a streamed line")
	if !strings.HasPrefix(plain, "no spinner\n") || line < 0 || !strings.Contains(plain[line:], "Writing") || !strings.Contains(plain[line:], "FOOTER") {
		t.Fatalf("expected the block drawn again under the line: %q", plain)
	}
}

func TestSpinnerDrawsTheQueuedInput(t *testing.T) {
	ResetQueueForTest(t)
	testutil.WithColor(t, true)
	turnQueue.capturing = true
	turnQueue.items = []string{"queued thing"}
	turnQueue.editor.setText("typing")

	out := testutil.CaptureStdout(t, func() {
		StartSpinner("Thinking")
		time.Sleep(30 * time.Millisecond)
		redrawSpinner()
		StopSpinner()
	})
	plain := style.StripANSI(out)
	for _, want := range []string{"Thinking", "queued thing", "typing"} {
		if !strings.Contains(plain, want) {
			t.Errorf("spinner block lacks %q: %q", want, plain)
		}
	}
	// Each redraw moves up over the 3-line block before drawing; the stop clears it.
	if !strings.Contains(out, "\x1b[2A\r\x1b[J") || !strings.HasSuffix(out, "\x1b[2A\r\x1b[J") {
		t.Errorf("expected the block to be erased in place: %q", out)
	}

	// With the turn's footer the input sits in its frame: status, queued, rule, input,
	// rule, footer. The cursor is left on the input line, two lines above the bottom,
	// and erasing moves up from there.
	SetTurnFooter([]string{"FOOTER"})
	out = testutil.CaptureStdout(t, func() {
		StartSpinner("Thinking")
		time.Sleep(30 * time.Millisecond)
		redrawSpinner()
		StopSpinner()
	})
	if !strings.Contains(style.StripANSI(out), "FOOTER") || !strings.Contains(out, "\x1b[2A\x1b[") || !strings.HasSuffix(out, "\x1b[3A\r\x1b[J") {
		t.Errorf("expected the framed block, erased from the input line: %q", out)
	}
}

func TestSpinnerStatusLineFitsANarrowTerminal(t *testing.T) {
	ResetQueueForTest(t)
	testutil.WithColor(t, true)
	s := &spinner{label: "Running " + strings.Repeat("a", 60), started: time.Now()}
	if line, _, _ := strings.Cut(style.StripANSI(s.render()), "\n"); style.VisibleWidth(strings.TrimPrefix(line, "\r\x1b[2K")) >= TerminalWidth() {
		t.Fatalf("status line wider than the terminal: %q", line)
	}
}
