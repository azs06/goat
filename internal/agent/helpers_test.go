package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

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

// lastToolResult is the content of the last tool_result block a request sent.
func lastToolResult(t *testing.T, req testutil.Request) map[string]any {
	t.Helper()
	messages := testutil.MessagesOf(t, req)
	blocks := messages[len(messages)-1].(map[string]any)["content"].([]any)
	return blocks[0].(map[string]any)
}

func toolResultText(block map[string]any) string {
	switch content := block["content"].(type) {
	case string:
		return content
	case []any:
		var parts []string
		for _, part := range content {
			parts = append(parts, fmt.Sprint(part.(map[string]any)["text"]))
		}
		return strings.Join(parts, "")
	}
	return fmt.Sprint(block["content"])
}
