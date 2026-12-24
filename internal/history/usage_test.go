package history

import "testing"

func TestTurnUsageText(t *testing.T) {
	newWorkspace(t)
	if err := appendEntry(Entry{Type: "assistant", ResponseID: "r1", Model: "claude-opus-5-5", PromptTokens: 1000, CacheWriteTokens: 1000, ContextTokens: 1000}); err != nil {
		t.Fatal(err)
	}
	before, _ := Load()
	if cost, cache := TurnUsageText(before); cost != "" || cache != "" {
		t.Fatalf("expected nothing for a turn that recorded nothing, got %q %q", cost, cache)
	}
	// A turn of two responses, the first counted once over its two tool calls: 1500 of
	// 2000 prompt tokens read from cache. The turn before it is not counted.
	for _, entry := range []Entry{
		{Type: "tool_call", ResponseID: "r2", Model: "claude-opus-5-5", PromptTokens: 1000, CacheReadTokens: 1000, ContextTokens: 1000},
		{Type: "tool_call", ResponseID: "r2", Model: "claude-opus-5-5", PromptTokens: 1000, CacheReadTokens: 1000, ContextTokens: 1000},
		{Type: "assistant", ResponseID: "r3", Model: "claude-opus-5-5", PromptTokens: 1000, CacheReadTokens: 500, ContextTokens: 1000},
	} {
		if err := appendEntry(entry); err != nil {
			t.Fatal(err)
		}
	}
	if cost, cache := TurnUsageText(before); cost == "" || cache != "75% cached" {
		t.Fatalf("got cost %q, cache %q", cost, cache)
	}
	if got := (CacheUsage{}).HitText(); got != "" {
		t.Errorf("expected no text without usage, got %q", got)
	}
}
