package ui

import (
	"fmt"
	"strings"
	"sync"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
)

// While a turn runs on an interactive color terminal, keys go to a line under the
// spinner instead of being thrown away. Enter queues the line: plain text is sent to the
// model with the next tool results, so it can steer a turn that is still working, and
// whatever is left when the turn ends is sent as the next prompt. During main's turn,
// /agents, Ctrl-G and the commands RunsAtPause picks run at the turn's next pause; other
// slash commands and ! shell commands wait for the turn to end. Up on an empty line takes the last queued message back to edit it. After Ctrl-C
// or a failed turn nothing is sent; the queue goes back into the prompt instead.

// queueState is the queue and what is drawn with it under the spinner.
type queueState struct {
	mu     sync.Mutex
	items  []string
	editor promptEditor
	// capturing is true while keys are read into editor, which is when it is drawn.
	capturing bool
	// footer is the status under the input while a turn runs, taken when it starts:
	// building it runs git, too slow for every redraw. Without it the input is drawn
	// without its frame. The subagents' part is added live at each redraw.
	footer []string
	// emptyHint replaces the hint on the empty input line, such as in the attach view.
	emptyHint string
	// openAgents is set by Ctrl-G during a turn: /agents runs at main's next pause, or
	// once the turn is over, before anything else queued.
	openAgents bool
	// midTurn is set while main's own turn runs and takes commands at its pauses
	// (TakeMidTurnCommand); it is off in the attach view.
	midTurn bool
	// status, when set, goes first in the footer, such as in the attach view opened
	// during main's turn.
	status string
}

var turnQueue queueState

// What the queue has to ask the app, which sets these when it starts.
var (
	// RunsAtPause reports whether a line typed during main's turn is a command that
	// runs at the turn's next pause.
	RunsAtPause = func(line string) bool { return false }
	// LiveFooterParts adds what changes while a turn runs, the subagents' badge, to the
	// footer's parts.
	LiveFooterParts = func(parts []string) []string { return parts }
)

// LineQueued receives a value when a line is queued, the line being typed is emptied,
// or Ctrl-G is pressed: for the attach view, which handles each line as it comes and
// asks about approvals only while nothing is typed, and for main's pauses during its
// turn, which run the commands typed for them. It holds at most one. Only the key
// capture sends on it; what it wakes runs on main.
var LineQueued = make(chan struct{}, 1)

// nudgeLineQueued wakes whoever waits on LineQueued.
func nudgeLineQueued() {
	select {
	case LineQueued <- struct{}{}:
	default:
	}
}

// editorText is the line being typed; the caller holds mu.
func (q *queueState) editorText() string {
	return string(q.editor.buf)
}

// QueueEditorEmpty reports whether no line is being typed under the spinner.
func QueueEditorEmpty() bool {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	return len(turnQueue.editor.buf) == 0
}

// Enqueue adds text to the end of the queue, to run as if the user had typed it
// during a turn.
func Enqueue(text string) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	turnQueue.items = append(turnQueue.items, text)
}

// queueKey applies one key typed during a turn.
func queueKey(key string) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	editor := &turnQueue.editor
	// The command menu is never shown under the spinner.
	editor.menuClosed = true
	defer func() { editor.menuClosed = true }()

	switch {
	case !editor.pasting && key == "\x07": // Ctrl-G: the agents picker, at main's next pause or once the turn is over
		turnQueue.openAgents = true
		nudgeLineQueued()
	case !editor.pasting && (key == "\x10" || key == "\x1b[A" || key == "\x1bOA") && len(editor.buf) == 0: // Ctrl-P, Up
		if len(turnQueue.items) > 0 {
			last := len(turnQueue.items) - 1
			editor.setText(turnQueue.items[last])
			turnQueue.items = turnQueue.items[:last]
		}
	case !editor.pasting && (key == "\x04" || key == "\t"): // Ctrl-D does not end input mid-turn; Tab has no menu here.
	case key == "?": // the shortcuts panel belongs to the prompt; here it is just text
		editor.insert(key)
	default:
		typed := len(editor.buf) > 0
		if done, _ := editor.handleKey(key); done {
			if text := strings.TrimSpace(string(editor.buf)); text != "" {
				turnQueue.items = append(turnQueue.items, text)
			}
			editor.setText("")
		}
		if typed && len(editor.buf) == 0 {
			nudgeLineQueued()
		}
	}
}

// isQueuedCommand reports whether a queued line is a slash command or a ! shell
// command, which run on their own once the turn is over.
func isQueuedCommand(item string) bool {
	return strings.HasPrefix(item, "/") || strings.HasPrefix(item, "!")
}

// TakeQueuedText removes the plain text messages at the front of the queue and joins
// them, stopping at the first command. It returns "" when there are none.
func TakeQueuedText() string {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	n := 0
	for n < len(turnQueue.items) && !isQueuedCommand(turnQueue.items[n]) {
		n++
	}
	text := strings.Join(turnQueue.items[:n], "\n")
	turnQueue.items = turnQueue.items[n:]
	return text
}

// NextQueuedInput is what runs next once a turn is over: a command on its own, or the
// plain text messages up to the next command, joined.
func NextQueuedInput() (string, bool) {
	turnQueue.mu.Lock()
	if turnQueue.openAgents {
		turnQueue.openAgents = false
		turnQueue.mu.Unlock()
		return AgentsCommand, true
	}
	if len(turnQueue.items) > 0 && isQueuedCommand(turnQueue.items[0]) {
		command := turnQueue.items[0]
		turnQueue.items = turnQueue.items[1:]
		turnQueue.mu.Unlock()
		return command, true
	}
	turnQueue.mu.Unlock()
	text := TakeQueuedText()
	return text, text != ""
}

// AgentsCommand is what Ctrl-G runs.
const AgentsCommand = "/agents"

// BeginMidTurn marks main's turn as running, so the commands RunsAtPause picks run at
// its pauses when typed meanwhile; the returned func ends that.
func BeginMidTurn() func() {
	previous := SetMidTurn(true)
	return func() { SetMidTurn(previous) }
}

// SetMidTurn sets whether queued commands may run at main's pauses and returns what it
// was.
func SetMidTurn(on bool) bool {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	previous := turnQueue.midTurn
	turnQueue.midTurn = on
	return previous
}

// TakeMidTurnCommand removes and returns the first command queued to run at main's
// next pause: the /agents of a Ctrl-G, or else the first queued line RunsAtPause picks.
// Everything else stays queued in order. It returns false outside main's turn.
func TakeMidTurnCommand() (string, bool) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	if !turnQueue.midTurn {
		return "", false
	}
	if turnQueue.openAgents {
		turnQueue.openAgents = false
		return AgentsCommand, true
	}
	for i, item := range turnQueue.items {
		if RunsAtPause(item) {
			turnQueue.items = append(turnQueue.items[:i:i], turnQueue.items[i+1:]...)
			return item, true
		}
	}
	return "", false
}

// midTurnWaiting is the commands waiting for main's next pause, for the footer; the
// caller holds mu.
func (q *queueState) midTurnWaiting() []string {
	if !q.midTurn {
		return nil
	}
	var waiting []string
	if q.openAgents {
		waiting = append(waiting, AgentsCommand)
	}
	for _, item := range q.items {
		if RunsAtPause(item) {
			waiting = append(waiting, item)
		}
	}
	return waiting
}

// turnStatusPart is what goes first in the footer during a turn: the status set for
// the attach view, or the commands waiting for main's next pause, or "".
func turnStatusPart() string {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	if turnQueue.status != "" {
		return turnQueue.status
	}
	waiting := turnQueue.midTurnWaiting()
	if len(waiting) == 0 {
		return ""
	}
	text := strings.Fields(flattenBreaks(waiting[0]))[0]
	if len(waiting) > 1 {
		text += fmt.Sprintf(" +%d", len(waiting)-1)
	}
	return text + " waiting for a pause"
}

// SetTurnStatus sets the part shown first in the footer during a turn; "" clears it.
func SetTurnStatus(status string) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	turnQueue.status = status
}

// TakeQueuedLine removes and returns the first queued line, whatever it is, or the
// /agents of a Ctrl-G. The attach view handles lines one at a time.
func TakeQueuedLine() (string, bool) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	if turnQueue.openAgents {
		turnQueue.openAgents = false
		return AgentsCommand, true
	}
	if len(turnQueue.items) == 0 {
		return "", false
	}
	line := turnQueue.items[0]
	turnQueue.items = turnQueue.items[1:]
	return line, true
}

// HeldInput is what was queued or being typed for main when the attach view opened.
type HeldInput struct {
	lines []string
	draft string
}

// HoldQueuedInput takes the queued lines and the line being typed out of the queue,
// for RestoreQueuedInput to put back, so the attach view sends none of what was meant
// for main to its agent.
func HoldQueuedInput() HeldInput {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	held := HeldInput{lines: turnQueue.items, draft: turnQueue.editorText()}
	turnQueue.items = nil
	turnQueue.editor.setText("")
	return held
}

// RestoreQueuedInput puts held back: the draft in front of the text being typed, and
// the lines at the front of the queue, or, when toEditor is set, in front of the draft
// in the input, so they are not sent before the user sees them again.
func RestoreQueuedInput(held HeldInput, toEditor bool) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	var parts []string
	if toEditor {
		parts = append(parts, held.lines...)
	} else if len(held.lines) > 0 {
		turnQueue.items = append(held.lines, turnQueue.items...)
	}
	parts = append(parts, held.draft, turnQueue.editorText())
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	if text := strings.Join(kept, "\n"); text != turnQueue.editorText() {
		turnQueue.editor.setText(text)
		turnQueue.editor.menuClosed = true
	}
}

// ReturnQueuedLinesToEditor puts the lines still queued back in front of the text
// being typed, so leaving the attach view sends none of them anywhere.
func ReturnQueuedLinesToEditor() {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	turnQueue.openAgents = false
	if len(turnQueue.items) == 0 {
		return
	}
	parts := append(turnQueue.items, turnQueue.editorText())
	turnQueue.items = nil
	turnQueue.editor.setText(strings.TrimRight(strings.Join(parts, "\n"), "\n"))
	turnQueue.editor.menuClosed = true
}

// ReturnQueueToPrompt empties the queue into the next prompt's text, after Ctrl-C or an
// error, so nothing is sent that the user has not seen again.
func ReturnQueueToPrompt(input *LineReader) {
	turnQueue.mu.Lock()
	parts := append(turnQueue.items, strings.TrimSpace(input.Partial))
	turnQueue.items = nil
	turnQueue.openAgents = false
	turnQueue.mu.Unlock()
	var kept []string
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	// One line each, so a queued ! command does not run the messages after it as its
	// arguments.
	input.Partial = strings.Join(kept, "\n")
}

// queuedInputLines is the part of the live block under the spinner: the queued
// messages and the line being typed, each cut to fit in width-1 cells. cursor is the
// column (1-based) of the cursor on the last line. It returns nothing when keys are
// not being captured.
func queuedInputLines(width int) (lines []string, cursor int) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	if !turnQueue.capturing {
		return nil, 0
	}
	available := max(width-1, 10)
	midTurn := turnQueue.midTurn
	var items []string
	if turnQueue.openAgents && !midTurn {
		items = append(items, AgentsCommand)
	}
	for _, item := range turnQueue.items {
		// During main's turn the commands for its next pause show in the footer.
		if !midTurn || !RunsAtPause(item) {
			items = append(items, item)
		}
	}
	for _, item := range items {
		label := "  queued  "
		note := ""
		if midTurn && isQueuedCommand(item) {
			// Said once, where the command waits: it does not run at a pause.
			note = " " + style.Glyphs().Dot + " runs after the turn"
		}
		text := style.TruncateToWidth(flattenBreaks(item), max(available-len(label)-style.VisibleWidth(note), 1))
		lines = append(lines, style.Subtle.Render(label)+style.Muted.Render(text)+style.Subtle.Render(note))
	}

	prefix := promptPrefix()
	prefixWidth := style.VisibleWidth(prefix)
	editor := turnQueue.editor
	if len(editor.buf) == 0 {
		hint := turnQueue.emptyHint
		if hint == "" {
			hint = "type a message to send when goat is ready"
		}
		if len(turnQueue.items) > 0 {
			hint = "enter queues another · ↑ edits the last one"
		}
		lines = append(lines, prefix+style.Subtle.Render(style.TruncateToWidth(hint, available-prefixWidth)))
		return lines, prefixWidth + 1
	}

	// Show the end of a line too long to fit, keeping the cursor in view.
	room := max(available-prefixWidth, 1)
	start := 0
	if editor.pos > room {
		start = editor.pos - room
	}
	end := min(len(editor.buf), start+room)
	lines = append(lines, prefix+textfmt.EscapeControls(flattenBreaks(string(editor.buf[start:end]))))
	return lines, prefixWidth + editor.pos - start + 1
}

// SetQueueHint sets the hint on the empty input line under the spinner.
func SetQueueHint(hint string) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	turnQueue.emptyHint = hint
}

// SetTurnFooter sets the status shown under the input while the turn runs.
func SetTurnFooter(parts []string) {
	turnQueue.mu.Lock()
	defer turnQueue.mu.Unlock()
	turnQueue.footer = parts
}

// turnFrameLines is the live block under the status line while keys are captured: the
// queued messages, then the input in the same frame as the prompt has between turns
// (a rule, the input line, a rule and the footer), so the bottom of the screen keeps
// its shape while goat works. cursorRow is the index of the input line in lines and
// cursor its 1-based column. When the footer is unknown or the frame would not fit in
// maxRows, the input is drawn on its own as the last line.
func turnFrameLines(width, maxRows int) (lines []string, cursorRow, cursor int) {
	lines, cursor = queuedInputLines(width)
	if len(lines) == 0 {
		return nil, 0, 0
	}
	turnQueue.mu.Lock()
	footer := turnQueue.footer
	turnQueue.mu.Unlock()
	if footer != nil {
		footer = LiveFooterParts(footer)
		if status := turnStatusPart(); status != "" {
			footer = append([]string{status}, footer...)
		}
	}
	frame := 3
	if footer == nil || maxRows < 1+frame+1 {
		frame = 0
	}
	lines = capQueuedLines(lines, max(maxRows-frame, 1), width)
	if frame == 0 {
		return lines, len(lines) - 1, cursor
	}
	queued, input := lines[:len(lines)-1], lines[len(lines)-1]
	rule := renderRule(width - 1)
	framed := append(append([]string{}, queued...), rule, input, rule, RenderFooter(footer, width))
	return framed, len(queued) + 1, cursor
}

// capQueuedLines keeps the queued messages and the input line within rows lines, so the
// block always fits on the screen: the latest messages stay, under a line counting the
// ones left out.
func capQueuedLines(lines []string, rows, width int) []string {
	if len(lines) <= rows {
		return lines
	}
	input := lines[len(lines)-1]
	keep := rows - 2 // the count line and the input line
	if keep < 0 {
		return []string{input}
	}
	queued := lines[:len(lines)-1]
	hidden := len(queued) - keep
	more := style.Subtle.Render(style.TruncateToWidth(fmt.Sprintf("  +%d more queued", hidden), max(width-1, 1)))
	return append(append([]string{more}, queued[hidden:]...), input)
}

// flattenBreaks shows a message with line breaks on a single line, one cell per break so
// cursor positions still match.
func flattenBreaks(text string) string {
	return strings.ReplaceAll(text, "\n", "↵")
}
