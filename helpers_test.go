package main

import (
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

// Conversation sizes, in tokens, just past where goat compacts by default.
const (
	overClaudeLimit = 120_001
	overOpenAILimit = 60_001
)

// opusNote goes in front of every message sent to Claude Opus 5.5.
const opusNote = "[goat is using the model claude-opus-5-5 via anthropic.]\n\n"

// chdirForTest makes dir the working directory for the rest of the test, with no
// conversation going on in it.
func chdirForTest(t *testing.T, dir string) {
	t.Helper()
	testutil.Chdir(t, dir)
	testutil.Set(t, &history.ActiveConversationID, "")
}

// captureTerminal returns everything fn writes to the terminal, tool calls included.
func captureTerminal(t *testing.T, fn func()) string {
	t.Helper()
	return testutil.CaptureTerminal(t, fn, &ui.ActivityOut)
}

// captureActivity is testutil.CaptureStdout with tool calls and verify runs included.
func captureActivity(t *testing.T, fn func()) string {
	t.Helper()
	return testutil.CaptureStdout(t, fn, &ui.ActivityOut)
}
