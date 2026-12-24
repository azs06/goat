package history

import (
	"fmt"
	"strings"
	"testing"
)

func TestToolOutputsAreNumberedFromTheStartOfTheHistory(t *testing.T) {
	newWorkspace(t)
	ActiveConversationID = "c-first"
	if _, ok := latestNumber(Warnf); ok {
		t.Fatal("expected no outputs in a new workspace")
	}
	for i, content := range []string{"first", "second"} {
		Record(Entry{Type: "tool_call", ToolName: "read_file", Arguments: `{"path":"a.txt"}`, ResponseID: fmt.Sprint("r", i)})
		Record(Entry{Type: "tool_output", ToolName: "read_file", Content: content, ResponseID: fmt.Sprint("r", i), Status: "ok"})
	}
	if n, ok := latestNumber(Warnf); !ok || n != 2 {
		t.Fatalf("got %d, %v", n, ok)
	}
	// A new conversation, as compaction starts, goes on from the same numbers.
	ActiveConversationID = "c-second"
	Record(Entry{Type: "tool_call", ToolName: "read_file", Arguments: `{"path":"b.txt"}`, ResponseID: "r0"})
	Record(Entry{Type: "tool_output", ToolName: "read_file", Content: "third", ResponseID: "r0", Status: "ok"})
	if n, ok := latestNumber(Warnf); !ok || n != 3 {
		t.Fatalf("got %d, %v", n, ok)
	}
	for n, want := range map[int]string{1: "first", 2: "second", 3: "third"} {
		if run, err := ToolRunNumbered(n, Warnf); err != nil || run.Output.Content != want {
			t.Errorf("output %d: got %q %v, want %q", n, run.Output.Content, err, want)
		}
	}
	if _, err := ToolRunNumbered(4, Warnf); err == nil || !strings.Contains(err.Error(), "there is no output 4; the latest is 3") {
		t.Fatalf("got %v", err)
	}
}
