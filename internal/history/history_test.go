package history

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestHistoryCacheReadsOnlyNewLines(t *testing.T) {
	newWorkspace(t)

	Record(Entry{Type: "user", Content: "one"})
	first, err := Load()
	if err != nil || len(first) != 1 {
		t.Fatalf("got %d entries (%v)", len(first), err)
	}
	if info, err := os.Stat(testutil.StatePath(t, "history.jsonl")); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("expected a private history file, got %v", info.Mode().Perm())
	}
	Record(Entry{Type: "assistant", Content: "two"})
	second, _ := Load()
	if len(second) != 2 || second[1].Content != "two" {
		t.Fatalf("expected the appended entry, got %+v", second)
	}
	// Appending to the returned slice must not disturb the cache.
	_ = append(second, Entry{Content: "caller's own"})
	if again, _ := Load(); len(again) != 2 {
		t.Fatalf("cache was modified: %+v", again)
	}

	// A replaced file is read again from the start.
	if err := os.Remove(testutil.StatePath(t, "history.jsonl")); err != nil {
		t.Fatal(err)
	}
	Record(Entry{Type: "user", Content: "fresh"})
	fresh, _ := Load()
	if len(fresh) != 1 || fresh[0].Content != "fresh" {
		t.Fatalf("expected the new file's entries, got %+v", fresh)
	}
}

func TestHistorySurvivesHugeAndCorruptEntries(t *testing.T) {
	newWorkspace(t)

	Record(Entry{Type: "tool_output", ToolName: "run_bash", Content: strings.Repeat("x", 2<<20)})
	Record(Entry{Type: "assistant", Content: "done", ResponseID: "resp-1"})

	historyPath := filepath.Join(testutil.StatePath(t, ""), "history.jsonl")
	file, err := os.OpenFile(historyPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("open history: %v", err)
	}
	file.WriteString(`{"type":"assistant","content":"cut sho` + "\n")
	file.Close()

	info, err := os.Stat(historyPath)
	if err != nil {
		t.Fatalf("stat history: %v", err)
	}
	if info.Size() > 1<<20 {
		t.Fatalf("expected huge content to be truncated before saving, history is %d bytes", info.Size())
	}

	entries, err := Load()
	if err != nil {
		t.Fatalf("expected history to load, got %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 readable entries, got %d", len(entries))
	}
	responseID, _, err := LatestResumable()
	if err != nil || responseID != "resp-1" {
		t.Fatalf("expected resp-1, got %q (%v)", responseID, err)
	}
}
