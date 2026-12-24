package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
)

func TestCompactionCountsImages(t *testing.T) {
	plain := []history.Entry{{Type: "user", Content: "look"}}
	withImage := []history.Entry{{Type: "user", Content: "look", Images: 2}}
	if EstimateConversationTokens(withImage)-EstimateConversationTokens(plain) < 3000 {
		t.Error("two images should count for about 3,200 tokens")
	}
	if !strings.Contains(historyEntryCompactionText(withImage[0]), "[2 image(s) attached]") {
		t.Errorf("got %q", historyEntryCompactionText(withImage[0]))
	}
}

func TestShouldCompactCountsEveryToolOutputOfLatestResponse(t *testing.T) {
	entries := []history.Entry{
		{Type: "tool_call", ToolName: "read_file", ResponseID: "resp-1", ContextTokens: 70000},
		{Type: "tool_output", ToolName: "read_file", Content: strings.Repeat("x", 16000), ResponseID: "resp-1"},
		{Type: "tool_call", ToolName: "read_file", ResponseID: "resp-1", ContextTokens: 70000},
		{Type: "tool_output", ToolName: "read_file", Content: strings.Repeat("y", 16000), ResponseID: "resp-1"},
		{Type: "tool_call", ToolName: "read_file", ResponseID: "resp-1", ContextTokens: 70000},
		{Type: "tool_output", ToolName: "read_file", Content: strings.Repeat("z", 16000), ResponseID: "resp-1"},
	}

	if shouldCompact, _ := ShouldCompact(entries, 80000); !shouldCompact {
		t.Fatal("expected all of the latest response's pending tool outputs to count")
	}
}

func TestShouldCompactCountsOutputAfterLatestUsage(t *testing.T) {
	entries := []history.Entry{
		{Type: "user", Content: "first"},
		{Type: "assistant", Content: "ok", ResponseID: "resp-1", ContextTokens: 50000},
		{Type: "user", Content: "read everything"},
	}
	for i := 0; i < 40; i++ {
		responseID := fmt.Sprintf("resp-round-%d", i)
		entries = append(entries,
			history.Entry{Type: "tool_call", ToolName: "read_file", Arguments: `{"path":"big.txt"}`, ResponseID: responseID, ContextTokens: int64(50000 + i*100)},
			history.Entry{Type: "tool_output", ToolName: "read_file", Content: strings.Repeat("x", 16000), ResponseID: responseID, Status: "ok"},
		)
	}
	entries = append(entries, history.Entry{Type: "error", Content: "stopped after 40 tool rounds", Status: "error"})

	shouldCompact, reason := ShouldCompact(entries, 80000)
	if shouldCompact {
		t.Fatalf("expected the latest per-round usage plus one tool output to stay under the threshold, got %q", reason)
	}

	// Without per-round usage, the tool output after the last reported usage must count.
	for i := range entries {
		if entries[i].Type == "tool_call" {
			entries[i].ContextTokens = 0
		}
	}
	if shouldCompact, _ := ShouldCompact(entries, 80000); !shouldCompact {
		t.Fatal("expected tool output recorded after the last usage to trigger compaction")
	}
}

func TestShouldCompactFallsBackToCharacters(t *testing.T) {
	entries := []history.Entry{{Type: "user", Content: strings.Repeat("x", 4000)}}

	shouldCompact, reason := ShouldCompact(entries, 500)
	if !shouldCompact {
		t.Fatal("expected history without usage to compact by size")
	}
	if !strings.Contains(reason, "tokens") {
		t.Fatalf("expected token estimate reason, got %q", reason)
	}
}

func TestShouldCompactIgnoresManySmallEntries(t *testing.T) {
	var entries []history.Entry
	for i := 0; i < 100; i++ {
		entries = append(entries, history.Entry{Type: "tool_output", ToolName: "read_dir", Content: "a.txt"})
	}

	if shouldCompact, reason := ShouldCompact(entries, 50000); shouldCompact {
		t.Fatalf("expected small history not to compact, got %q", reason)
	}
}

func TestShouldCompactUsesLatestTokenUsage(t *testing.T) {
	entries := []history.Entry{
		{Type: "user", Content: "first"},
		{Type: "assistant", Content: "big", ResponseID: "resp-1", ContextTokens: 90000},
		{Type: "user", Content: "second"},
		{Type: "assistant", Content: "small", ResponseID: "resp-2", ContextTokens: 1000},
	}

	if shouldCompact, _ := ShouldCompact(entries, 50000); shouldCompact {
		t.Fatal("expected only the latest turn's usage to count")
	}

	entries = append(entries, history.Entry{Type: "assistant", Content: "bigger", ResponseID: "resp-3", ContextTokens: 60000})
	shouldCompact, reason := ShouldCompact(entries, 50000)
	if !shouldCompact {
		t.Fatal("expected auto compaction once usage passes the threshold")
	}
	if !strings.Contains(reason, "tokens") {
		t.Fatalf("expected token reason, got %q", reason)
	}
}
