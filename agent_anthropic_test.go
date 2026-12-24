package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

func TestAnthropicCompactionSeedsATranscript(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	history.Record(history.Entry{Type: "user", Content: "Please fix the parser."})
	history.Record(history.Entry{Type: "assistant", Content: "Working on it.", ResponseID: "msg_old", Provider: provider.Anthropic})

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_sum").Thinking("sig").Text("Goal: fix the parser.").Stop("end_turn", ""))
	cfg := &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortHigh,
		conversation:    agent.State{Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"old"}]}`)}}},
		providers:       map[string]provider.Provider{provider.Anthropic: fake.Provider(true)},
	}

	if err := commandCompact(context.Background(), cfg, nil); err != nil {
		t.Fatalf("compact: %v", err)
	}
	if effort := fake.Request(0).Body["output_config"].(map[string]any)["effort"]; effort != "low" {
		t.Errorf("expected low effort for the summary, got %v", effort)
	}
	if _, ok := fake.Request(0).Body["tools"]; ok {
		t.Error("expected no tools on the summary request")
	}
	messages := cfg.conversation.Conversation.Messages
	if len(messages) != 2 || !strings.Contains(string(messages[0]), "Goal: fix the parser.") || !strings.Contains(string(messages[1]), "Context loaded.") {
		t.Fatalf("expected a seeded two-message transcript, got %d messages", len(messages))
	}
}

func TestAnthropicTurnCompactedBetweenToolRoundsSendsTheResultsAsText(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	big := &testutil.SSE{}
	big.Event("message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":%d,"output_tokens":1}}}`, overClaudeLimit))
	fake := testutil.NewFakeAnthropic(t,
		big.ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_sum").Text("Goal: look around.").Stop("end_turn", ""),
		testutil.NewSSE("msg_2").Text("done").Stop("end_turn", ""),
	)
	cfg := &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortHigh,
		providers:       map[string]provider.Provider{provider.Anthropic: fake.Provider(true)},
		approver:        &ui.Approver{},
	}

	if err := runPrompt(context.Background(), cfg, "look around"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if fake.RequestCount() != 3 {
		t.Fatalf("expected the turn, the summary and the continued turn, got %d requests", fake.RequestCount())
	}
	messages := testutil.MessagesOf(t, fake.Request(2))
	encoded, _ := json.Marshal(messages)
	if strings.Contains(string(encoded), "tool_result") || strings.Contains(string(encoded), "tool_use") {
		t.Fatalf("expected no tool blocks after compacting, got %s", encoded)
	}
	last, _ := json.Marshal(messages[len(messages)-1])
	if !strings.Contains(string(last), `"role":"user"`) || !strings.Contains(string(last), "Result of read_dir (ok)") || !strings.Contains(string(encoded), "Goal: look around.") {
		t.Fatalf("expected the summary transcript and a user message carrying the tool results, got %s", encoded)
	}
}
