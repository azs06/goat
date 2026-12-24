package ui

import (
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestPromptHistoryBrowsing(t *testing.T) {
	e := &promptEditor{history: []string{"first", "second\nline"}, historyIndex: 2}
	e.setText("draft")
	typeKeys(t, e, "\x1b[A")
	if string(e.buf) != "second\nline" {
		t.Fatalf("Up gave %q", string(e.buf))
	}
	// Inside a multi-line entry Up moves a line first, then goes further back.
	typeKeys(t, e, "\x1b[A", "\x1b[A")
	if string(e.buf) != "first" {
		t.Fatalf("got %q", string(e.buf))
	}
	typeKeys(t, e, "\x1b[A")
	if string(e.buf) != "first" {
		t.Fatal("expected Up at the oldest entry to stay")
	}
	typeKeys(t, e, "\x1b[B", "\x1b[B", "\x1b[B")
	if string(e.buf) != "draft" {
		t.Fatalf("expected Down to return to the draft, got %q", string(e.buf))
	}
}

func TestPromptHistoryFile(t *testing.T) {
	workDir := t.TempDir()
	testutil.Chdir(t, workDir)

	history := LoadPromptHistory()
	history = RememberPrompt(history, "one")
	history = RememberPrompt(history, "one")
	history = RememberPrompt(history, "two\nlines")
	history = RememberPrompt(history, "   ")
	if got := strings.Join(LoadPromptHistory(), "|"); got != "one|two\nlines" || len(history) != 2 {
		t.Fatalf("reloaded %q", got)
	}
}
