package main

import (
	"context"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
)

func TestCommandCompactCreatesFreshResponseChain(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	history.Record(history.Entry{Type: "user", Content: "Please fix the rate-limit handling."})
	history.Record(history.Entry{Type: "assistant", Content: "Working on it.", ResponseID: "resp-old"})
	history.Record(history.Entry{Type: "tool_call", ToolName: "read_file", Arguments: "{\"path\":\"main.go\"}", ResponseID: "resp-old"})
	history.Record(history.Entry{Type: "tool_output", ToolName: "read_file", Content: "package main", ResponseID: "resp-old", Status: "ok"})

	var receivedParams []responses.ResponseNewParams
	create := func(ctx context.Context, params responses.ResponseNewParams) (*responses.Response, error) {
		receivedParams = append(receivedParams, params)
		switch len(receivedParams) {
		case 1:
			return &responses.Response{
				ID: "resp-summary",
				Output: []responses.ResponseOutputItemUnion{
					testutil.OutputItem(t, `{"type":"message","id":"msg-sum","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Goal: finish the rate-limit fix. Files changed: main.go. Next step: verify retries and compact the session."}]}`),
				},
			}, nil
		case 2:
			return &responses.Response{
				ID: "resp-seeded",
				Output: []responses.ResponseOutputItemUnion{
					testutil.OutputItem(t, `{"type":"message","id":"msg-seed","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Context loaded."}]}`),
				},
			}, nil
		default:
			t.Fatalf("unexpected create call %d", len(receivedParams))
			return nil, nil
		}
	}

	cfg := &config{
		model:           provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel},
		reasoningEffort: provider.DefaultEffort,
		conversation:    agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-old"}},
		providers:       map[string]provider.Provider{provider.OpenAI: provider.NewOpenAIWith(create, nil)},
	}

	if err := commandCompact(context.Background(), cfg, nil); err != nil {
		t.Fatalf("commandCompact: %v", err)
	}
	if cfg.conversation.Conversation.ResponseID != "resp-seeded" {
		t.Fatalf("expected compacted response ID resp-seeded, got %q", cfg.conversation.Conversation.ResponseID)
	}
	if len(receivedParams) != 2 {
		t.Fatalf("expected 2 create calls, got %d", len(receivedParams))
	}
	if receivedParams[0].PreviousResponseID.Value != "" {
		t.Fatalf("expected local-history compaction summary to avoid previous response chaining, got %q", receivedParams[0].PreviousResponseID.Value)
	}
	if receivedParams[0].Reasoning.Effort != shared.ReasoningEffortLow {
		t.Fatalf("expected low reasoning for compaction summary, got %q", receivedParams[0].Reasoning.Effort)
	}
	if !strings.Contains(receivedParams[0].Input.OfString.Value, "Please fix the rate-limit handling.") {
		t.Fatalf("expected summary request to include local history, got %q", receivedParams[0].Input.OfString.Value)
	}
	if receivedParams[1].PreviousResponseID.Value != "" {
		t.Fatalf("expected seed request to start a fresh chain, got %q", receivedParams[1].PreviousResponseID.Value)
	}

	latestResponseID, _, err := history.LatestResumable()
	if err != nil {
		t.Fatalf("load latest response ID: %v", err)
	}
	if latestResponseID != "resp-seeded" {
		t.Fatalf("expected persisted compacted response ID resp-seeded, got %q", latestResponseID)
	}
}

func TestMaybeAutoCompactConversationCompactsAndUpdatesResponseID(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	history.Record(history.Entry{Type: "user", Content: "request"})
	history.Record(history.Entry{Type: "assistant", Content: "Previous context", ResponseID: "resp-old", ContextTokens: overOpenAILimit})

	var receivedParams []responses.ResponseNewParams
	create := func(ctx context.Context, params responses.ResponseNewParams) (*responses.Response, error) {
		receivedParams = append(receivedParams, params)
		switch len(receivedParams) {
		case 1:
			return &responses.Response{
				ID: "resp-summary-auto",
				Output: []responses.ResponseOutputItemUnion{
					testutil.OutputItem(t, `{"type":"message","id":"msg-sum","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Auto summary."}]}`),
				},
			}, nil
		case 2:
			return &responses.Response{
				ID: "resp-auto-seeded",
				Output: []responses.ResponseOutputItemUnion{
					testutil.OutputItem(t, `{"type":"message","id":"msg-seed","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Context loaded."}]}`),
				},
			}, nil
		default:
			t.Fatalf("unexpected create call %d", len(receivedParams))
			return nil, nil
		}
	}

	cfg := &config{
		model:           provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel},
		reasoningEffort: provider.DefaultEffort,
		conversation:    agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-old"}},
		providers:       map[string]provider.Provider{provider.OpenAI: provider.NewOpenAIWith(create, nil)},
	}

	compacted, err := maybeAutoCompactConversation(context.Background(), cfg, "", "")
	if err != nil {
		t.Fatalf("maybeAutoCompactConversation: %v", err)
	}
	if !compacted {
		t.Fatal("expected conversation to be auto-compacted")
	}
	if cfg.conversation.Conversation.ResponseID != "resp-auto-seeded" {
		t.Fatalf("expected auto compacted response ID resp-auto-seeded, got %q", cfg.conversation.Conversation.ResponseID)
	}
	if len(receivedParams) != 2 {
		t.Fatalf("expected 2 create calls, got %d", len(receivedParams))
	}

	entries, err := history.Load()
	if err != nil {
		t.Fatalf("load conversation history: %v", err)
	}
	foundAutoCompact := false
	for _, entry := range entries {
		if entry.Type == "compact" && entry.Status == "auto" {
			foundAutoCompact = true
			break
		}
	}
	if !foundAutoCompact {
		t.Fatal("expected history to record an auto compaction entry")
	}
}
