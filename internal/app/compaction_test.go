package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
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

// Conversation sizes, in tokens, just past where goat compacts by default.
const (
	overClaudeLimit = 120_001
	overOpenAILimit = 60_001
)

// opusNote goes in front of every message sent to Claude Opus 5.5.
const opusNote = "[goat is using the model claude-opus-5-5 via anthropic.]\n\n"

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

func TestStaleConversationIsCompactedBeforeUse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	history.Record(history.Entry{Type: "user", Content: "earlier work"})

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "Summary."}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"old":true}`)}}}
	cfg.staleConversation = true

	compacted, err := maybeAutoCompactConversation(context.Background(), cfg, "", "")
	if err != nil || !compacted {
		t.Fatalf("expected compaction, got %v %v", compacted, err)
	}
	if cfg.staleConversation || string(cfg.conversation.Conversation.Messages[0]) != `{"seed":true}` {
		t.Fatalf("expected a fresh seeded conversation, got %+v", cfg.conversation)
	}
}

func TestCompactionSummaryIsCountedOnce(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: provider.OpenAI, Summary: "UNIQUESUMMARY", CompleteFailures: 1}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, p)
	startConversation(cfg, agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}})
	history.Record(history.Entry{Type: "user", Content: "work"})

	if err := commandCompact(context.Background(), cfg, nil); err != nil {
		t.Fatalf("expected compaction to retry a transient failure, got %v", err)
	}
	if p.CompleteCalls != 2 {
		t.Fatalf("expected one retry, got %d call(s)", p.CompleteCalls)
	}
	entries, _ := history.Load()
	if count := strings.Count(agent.CompactionSource(entries), "UNIQUESUMMARY"); count != 1 {
		t.Fatalf("expected the summary once in the new conversation, got %d", count)
	}
}

func TestAutoCompactThresholdDefaultsAndOverride(t *testing.T) {
	for _, tc := range []struct {
		model    provider.Model
		override int64
		want     int64
		why      string
	}{
		{provider.Model{Provider: provider.OpenAI, ID: "gpt-6-luna"}, 0, 60_000, "cost limit"},
		{provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, 0, 120_000, "cost limit"},
		{provider.Model{Provider: provider.DeepSeek, ID: "deepseek-v4-pro"}, 0, 200_000, "cost limit"},
		// Claude Haiku 5.5 costs five times as much past 100K prompt tokens.
		{provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}, 0, 90000, "price step"},
		// A chosen size wins over the price step, but not over the window.
		{provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}, 150000, 150000, "configured"},
		{provider.Model{Provider: provider.OpenAI, ID: "gpt-6-luna"}, 2_000_000, 922_000 - 160_000, "context window"},
		// A model goat knows nothing about is assumed to have a 128K window.
		{provider.Model{Provider: "ollama", ID: "qwen3:8b"}, 200000, provider.DefaultContextWindow * 3 / 4, "context window"},
	} {
		cfg := &config{model: tc.model, autoCompactTokens: tc.override}
		got, why := autoCompactThreshold(cfg)
		if got != tc.want || !strings.Contains(why, tc.why) {
			t.Errorf("%s with override %d: got %d (%s), want %d (%s)", tc.model, tc.override, got, why, tc.want, tc.why)
		}
	}
}

func TestLongTurnIsCompactedBetweenToolRounds(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "MIDSUMMARY", Responses: []*provider.Response{
		{ID: "r1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "read_dir", Arguments: `{"path":"."}`}}, Usage: provider.Usage{InputTokens: overClaudeLimit}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":1}`)}}},
		{ID: "r2", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":2}`)}}},
	}}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.planMode = true

	if err := runPrompt(context.Background(), cfg, "look around"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 1 || len(p.Requests) != 2 {
		t.Fatalf("expected one compaction between the two requests, got %d summaries and %d requests", p.CompleteCalls, len(p.Requests))
	}
	next := p.Requests[1]
	if len(next.Conversation.Messages) != 1 || string(next.Conversation.Messages[0]) != `{"seed":true}` || len(next.ToolResults) != 0 {
		t.Fatalf("expected the second round to continue from the summary without the old tool results, got %+v", next)
	}
	if !strings.HasPrefix(next.UserText, "[Plan mode is on: ") || !strings.Contains(next.UserText, "]\n\n"+opusNote+"[The conversation was compacted partway through this task. The results") || !strings.Contains(next.UserText, "Result of read_dir (ok):") {
		t.Fatalf("expected the model to get the tool results and be told to carry on, in plan mode, got %q", next.UserText)
	}
	if string(cfg.conversation.Conversation.Messages[0]) != `{"n":2}` {
		t.Fatalf("expected the turn to end on the compacted conversation, got %+v", cfg.conversation)
	}
	if previous, _ := history.LoadSession(history.PreviousSessionPath); previous != nil {
		t.Fatalf("expected auto-compaction to leave session.prev.json to the conversation /resume brings back, got %+v", previous)
	}
}

// toolRounds scripts n tool rounds that each report usage tokens, then a final answer.
func toolRounds(n int, usage int64) []*provider.Response {
	var responses []*provider.Response
	for i := 1; i <= n; i++ {
		responses = append(responses, &provider.Response{ID: fmt.Sprintf("r%d", i), Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: fmt.Sprintf("t%d", i), Name: "read_dir", Arguments: `{"path":"."}`}}, Usage: provider.Usage{InputTokens: usage}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	}
	return append(responses, &provider.Response{ID: "end", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
}

func TestMidTurnCompactionStopsWhenItCannotHelp(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	// Every round stays over the threshold, even right after compacting.
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: toolRounds(4, overClaudeLimit)}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	if err := runPrompt(context.Background(), cfg, "work"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 1 {
		t.Fatalf("expected one compaction for the turn, got %d", p.CompleteCalls)
	}

	// A failed summary is not retried every round either.
	p = &testutil.FakeProvider{ProviderName: provider.Anthropic, CompleteErr: errors.New("summary refused"), Responses: toolRounds(4, overClaudeLimit)}
	cfg = newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	if err := runPrompt(context.Background(), cfg, "work"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 1 {
		t.Fatalf("expected one failed compaction attempt for the turn, got %d", p.CompleteCalls)
	}
}

func TestShortTurnIsNotCompactedBetweenToolRounds(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: []*provider.Response{
		{ID: "r1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "read_dir", Arguments: `{"path":"."}`}}, Usage: provider.Usage{InputTokens: 1000}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":1}`)}}},
		{ID: "r2", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":2}`)}}},
	}}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)

	if err := runPrompt(context.Background(), cfg, "look around"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 0 || len(p.Requests[1].ToolResults) != 1 || p.Requests[1].UserText != "" {
		t.Fatalf("expected the tool results to go straight back, got %d summaries and %+v", p.CompleteCalls, p.Requests[1])
	}
}

func TestOverflowingPromptIsCompactedAndSentAgain(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	history.Record(history.Entry{Type: "user", Content: "earlier work"})

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s",
		SendErrs:  []error{errors.New("400 invalid_request_error: prompt is too long: 1000500 tokens > 1000000 maximum")},
		Responses: []*provider.Response{{ID: "r1", Stop: provider.StopEndTurn, Text: "ok", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}},
	}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"old":true}`)}}}

	if err := runPrompt(context.Background(), cfg, "next step"); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if p.CompleteCalls != 1 || len(p.Requests) != 2 {
		t.Fatalf("expected one compaction and one retry, got %d summaries and %d requests", p.CompleteCalls, len(p.Requests))
	}
	if retry := p.Requests[1]; retry.UserText != opusNote+"next step" || string(retry.Conversation.Messages[0]) != `{"seed":true}` {
		t.Fatalf("expected the prompt again in the compacted conversation, got %+v", retry)
	}
}

func TestOverflowPartwayThroughATurnCarriesOnInsteadOfStartingOver(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	rounds := toolRounds(1, 1000)
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s",
		SendErrs:  []error{nil, errors.New("400: This model's maximum context length is 128000 tokens")},
		Responses: rounds,
	}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)

	if err := runPrompt(context.Background(), cfg, "do the work"); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if len(p.Requests) != 3 {
		t.Fatalf("expected the turn, the failed round and the retry, got %d requests", len(p.Requests))
	}
	retry := p.Requests[2]
	if strings.Contains(retry.UserText, "do the work") || !strings.Contains(retry.UserText, "[The conversation was compacted partway through this task because it could not be continued as it was.") || !strings.Contains(retry.UserText, "Result of read_dir (ok):") || len(retry.ToolResults) != 0 {
		t.Fatalf("expected the retry to carry on with the owed tool results, got %+v", retry)
	}
}

func TestTurnStartCountsThePromptAboutToBeSent(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	// Claude Haiku 5.5 compacts at 90K, under its 100K price step.
	model := provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}
	setup := func() (*testutil.FakeProvider, *config) {
		startConversation(&config{model: model}, agent.State{})
		history.Record(history.Entry{Type: "assistant", Content: "earlier", ResponseID: "r0", ContextTokens: 85000})
		p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: []*provider.Response{{ID: "r1", Stop: provider.StopEndTurn, Text: "ok", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}}}
		cfg := newModelTestConfig(t, model, p)
		cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}
		return p, cfg
	}

	p, cfg := setup()
	if err := runPrompt(context.Background(), cfg, "short"); err != nil || p.CompleteCalls != 0 {
		t.Fatalf("expected a short prompt to go without compacting, got %v after %d summaries", err, p.CompleteCalls)
	}
	p, cfg = setup()
	if err := runPrompt(context.Background(), cfg, strings.Repeat("log line\n", 4000)); err != nil || p.CompleteCalls != 1 {
		t.Fatalf("expected a 10K-token prompt to bring compaction forward, got %v after %d summaries", err, p.CompleteCalls)
	}
}

func TestPromptTooBigByItselfIsRefusedWithoutCompacting(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: "ollama", Summary: "s", SendErrs: []error{errors.New("400: This model's maximum context length is 131072 tokens")}}
	cfg := newModelTestConfig(t, provider.Model{Provider: "ollama", ID: "deepseek-r1:8b"}, p)
	err := runPrompt(context.Background(), cfg, strings.Repeat("x", 4*provider.DefaultContextWindow))
	if err == nil || !strings.Contains(err.Error(), "prompt itself is too big") || p.CompleteCalls != 0 {
		t.Fatalf("expected the prompt to be refused without a summary, got %v after %d summaries", err, p.CompleteCalls)
	}
}

func TestRecoveryAfterCompactingPartwayCarriesOnFromTheTurn(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	// The conversation starts in the same shape a compaction leaves, so only the turn
	// itself shows that the model had already started.
	seeded := provider.Conversation{Provider: provider.Anthropic, ResponseID: "seeded-claude-opus-5-5", Messages: []json.RawMessage{json.RawMessage(`{"seed":true}`)}}
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s",
		Responses: toolRounds(1, overClaudeLimit),
		SendErrs:  []error{nil, errors.New("prompt is too long")},
	}
	p.Responses[0].Conversation = seeded
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.conversation = agent.State{Conversation: seeded}

	if err := runPrompt(context.Background(), cfg, "do the work"); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	retry := p.Requests[len(p.Requests)-1]
	if strings.Contains(retry.UserText, "do the work") || !strings.Contains(retry.UserText, "Result of read_dir (ok):") {
		t.Fatalf("expected the retry to carry on with the owed results, got %q", retry.UserText)
	}
}
