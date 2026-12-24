package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

func TestInterruptReturnsTheQueueToThePrompt(t *testing.T) {
	ResetQueueForTest(t)
	turnQueue.items = []string{"one", "/compact"}
	input := NewLineReader(strings.NewReader(""))
	input.Partial = "half typed"

	ReturnQueueToPrompt(input)
	// One line each: a queued ! command must not take the messages after it as its
	// arguments.
	if input.Partial != "one\n/compact\nhalf typed" || len(turnQueue.items) != 0 {
		t.Fatalf("expected everything back in the prompt, got %q and %v", input.Partial, turnQueue.items)
	}
}

func TestKeyCaptureCarriesTheUnsentLine(t *testing.T) {
	ResetQueueForTest(t)
	input := NewLineReader(strings.NewReader("queued\runsent"))
	input.Partial = "from before: "

	StartKeyCapture(context.Background(), input)
	// The reader runs out of input after "unsent"; wait for it to stop.
	<-currentKeyCapture().done
	StopKeyCapture()

	if text := TakeQueuedText(); text != "from before: queued" {
		t.Fatalf("expected the earlier line to be continued and queued, got %q", text)
	}
	if input.Partial != "unsent" {
		t.Fatalf("expected the unsent line back in the prompt, got %q", input.Partial)
	}
}

func TestQueueKeysQueueLinesAndUpTakesTheLastBack(t *testing.T) {
	ResetQueueForTest(t)

	TypeForTest("fix the tests\r")
	TypeForTest("  \r") // blank lines are not queued
	TypeForTest("/compact\r")
	TypeForTest("then the readme\r")
	if got := strings.Join(turnQueue.items, "|"); got != "fix the tests|/compact|then the readme" {
		t.Fatalf("unexpected queue %q", got)
	}

	queueKey("\x1b[A")
	if string(turnQueue.editor.buf) != "then the readme" || len(turnQueue.items) != 2 {
		t.Fatalf("expected Up to take the last message back, got %q and %v", string(turnQueue.editor.buf), turnQueue.items)
	}
	queueKey("\x1b[A")
	if len(turnQueue.items) != 2 {
		t.Fatal("expected Up to do nothing while a line is being typed")
	}
	queueKey("\x04")
	queueKey("\t")
	if string(turnQueue.editor.buf) != "then the readme" {
		t.Fatalf("expected Ctrl-D and Tab to be ignored, got %q", string(turnQueue.editor.buf))
	}
}

func TestQueuedInputLines(t *testing.T) {
	ResetQueueForTest(t)
	testutil.WithColor(t, true)

	if lines, _ := queuedInputLines(80); lines != nil {
		t.Fatalf("expected nothing while keys are not captured, got %q", lines)
	}

	turnQueue.capturing = true
	lines, cursor := queuedInputLines(80)
	if len(lines) != 1 || !strings.Contains(style.StripANSI(lines[0]), "type a message") || cursor != style.VisibleWidth(promptPrefix())+1 {
		t.Fatalf("expected the empty input line with a hint, got %q (cursor %d)", lines, cursor)
	}

	turnQueue.items = []string{"first"}
	turnQueue.editor.setText(strings.Repeat("x", 200))
	lines, cursor = queuedInputLines(40)
	if len(lines) != 2 || !strings.Contains(style.StripANSI(lines[0]), "queued") {
		t.Fatalf("expected the queued message above the input, got %q", lines)
	}
	for _, line := range lines {
		if width := style.VisibleWidth(line); width >= 40 {
			t.Errorf("expected every line to fit, got width %d: %q", width, line)
		}
	}
	if cursor > 40 {
		t.Errorf("expected the cursor inside the terminal, got column %d", cursor)
	}
}

func TestQueuedInputOrder(t *testing.T) {
	ResetQueueForTest(t)
	turnQueue.items = []string{"one", "two", "/compact", "three"}

	if text := TakeQueuedText(); text != "one\ntwo" {
		t.Fatalf("expected the leading text joined, got %q", text)
	}
	if text := TakeQueuedText(); text != "" {
		t.Fatalf("expected steering to stop at a command, got %q", text)
	}
	if text, ok := NextQueuedInput(); !ok || text != "/compact" {
		t.Fatalf("expected the command on its own, got %q %v", text, ok)
	}
	if text, ok := NextQueuedInput(); !ok || text != "three" {
		t.Fatalf("expected the remaining text, got %q %v", text, ok)
	}
	if _, ok := NextQueuedInput(); ok {
		t.Fatal("expected an empty queue")
	}

	// A ! shell command waits for the turn to end and runs on its own, like a slash
	// command.
	turnQueue.items = []string{"look", "!git status", "then this"}
	if text := TakeQueuedText(); text != "look" {
		t.Fatalf("expected steering to stop at the shell command, got %q", text)
	}
	if text, ok := NextQueuedInput(); !ok || text != "!git status" {
		t.Fatalf("expected the shell command on its own, got %q %v", text, ok)
	}
}

func TestQueuedLinesGoBackToTheEditorOnDetach(t *testing.T) {
	ResetQueueForTest(t)
	TypeForTest("one\rtwo\rthr")
	if line, ok := TakeQueuedLine(); !ok || line != "one" {
		t.Fatalf("got %q", line)
	}
	ReturnQueuedLinesToEditor()
	if turnQueue.editorText() != "two\nthr" || len(turnQueue.items) != 0 {
		t.Fatalf("got %q %q", turnQueue.editorText(), turnQueue.items)
	}
}

func TestQueuedPasteStaysOneMessage(t *testing.T) {
	ResetQueueForTest(t)
	queueKey(pasteStart)
	TypeForTest("line one\rline two")
	queueKey(pasteEnd)
	TypeForTest("\r")
	if len(turnQueue.items) != 1 || turnQueue.items[0] != "line one\nline two" {
		t.Fatalf("expected the paste queued as one message, got %q", turnQueue.items)
	}
}

func TestTurnFrameLinesFitTheScreenWithALongQueue(t *testing.T) {
	ResetQueueForTest(t)
	testutil.WithColor(t, true)
	turnQueue.capturing = true
	SetTurnFooter([]string{"FOOTER"})
	for i := range 30 {
		turnQueue.items = append(turnQueue.items, fmt.Sprintf("q%d", i+1))
	}
	for _, maxRows := range []int{3, 5, 12} {
		lines, row, _ := turnFrameLines(60, maxRows)
		if len(lines) > maxRows || len(lines) == 0 {
			t.Fatalf("maxRows %d: %d lines", maxRows, len(lines))
		}
		plain := style.StripANSI(strings.Join(lines, "\n"))
		if maxRows >= 12 && (!strings.Contains(plain, "more queued") || !strings.Contains(plain, "q30") || strings.Contains(plain, "q1\n")) {
			t.Fatalf("maxRows %d: expected the latest messages under a count:\n%s", maxRows, plain)
		}
		if !strings.Contains(style.StripANSI(lines[row]), promptPrefixText()) {
			t.Fatalf("maxRows %d: row %d is not the input: %q", maxRows, row, plain)
		}
	}
}

func TestTurnFrameLinesFrameTheInputLikeThePrompt(t *testing.T) {
	ResetQueueForTest(t)
	testutil.WithColor(t, true)
	if lines, _, _ := turnFrameLines(80, 20); lines != nil {
		t.Fatalf("expected nothing while keys are not captured, got %q", lines)
	}
	turnQueue.capturing = true

	// Without a footer the input is drawn on its own.
	lines, row, _ := turnFrameLines(80, 20)
	if len(lines) != 1 || row != 0 {
		t.Fatalf("got %q, row %d", lines, row)
	}

	SetTurnFooter([]string{"anthropic:claude-opus-5-5", "effort high"})
	turnQueue.items = []string{"queued one"}
	turnQueue.editor.setText("typing")
	for _, width := range []int{20, 40, 120} {
		lines, row, cursor := turnFrameLines(width, 20)
		plain := make([]string, len(lines))
		for i, line := range lines {
			plain[i] = style.StripANSI(line)
			if w := style.VisibleWidth(line); w >= width {
				t.Errorf("width %d: line %d is %d wide", width, i, w)
			}
		}
		if len(lines) != 5 || row != 2 || !strings.Contains(plain[0], "queued") || !strings.HasPrefix(plain[1], style.Glyphs().HLine) ||
			!strings.Contains(plain[2], "typing") || !strings.HasPrefix(plain[3], style.Glyphs().HLine) || !strings.Contains(plain[4], "anthropic") {
			t.Fatalf("width %d: got %q, row %d", width, plain, row)
		}
		if cursor != style.VisibleWidth(promptPrefix())+len("typing")+1 {
			t.Errorf("width %d: cursor %d", width, cursor)
		}
	}

	// Too short a screen for the frame: the input on its own again.
	if lines, row, _ := turnFrameLines(80, 4); len(lines) != 2 || row != 1 {
		t.Fatalf("got %q, row %d", lines, row)
	}
}

func promptPrefixText() string { return style.StripANSI(promptPrefix()) }
