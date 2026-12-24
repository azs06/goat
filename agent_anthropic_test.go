package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
)

func TestAnthropicToolRoundTripKeepsHistoryAppendOnly(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Thinking("sig-1").Text("Let me look.").ToolUse("toolu_1", "read_dir", `{"path":`, `"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Thinking("sig-2").Text("Done.").Stop("end_turn", ""),
	)
	fake.ModelInfo = map[string]any{
		"id": "claude-opus-5-5", "type": "model", "display_name": "Claude Opus 5.5", "created_at": "2026-01-01T00:00:00Z",
		"max_tokens": 128000, "max_input_tokens": 900000,
		"capabilities": map[string]any{
			"thinking": map[string]any{"supported": true, "types": map[string]any{"adaptive": map[string]any{"supported": true}, "enabled": map[string]any{"supported": false}}},
			"effort":   map[string]any{"supported": true, "low": map[string]any{"supported": true}, "medium": map[string]any{"supported": true}, "high": map[string]any{"supported": true}, "xhigh": map[string]any{"supported": true}, "max": map[string]any{"supported": true}},
		},
	}
	p := fake.Provider(true)

	conv, err := sendPromptStream(context.Background(), p, "list files", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortHigh})
	if err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}

	if limits := provider.ModelLimits(p, "claude-opus-5-5"); limits.ContextWindow != 900000 {
		t.Errorf("expected the window the Models API reported, got %+v", limits)
	}
	first := fake.Request(0)
	if first.Body["max_tokens"].(float64) != 64000 {
		t.Errorf("expected max_tokens %d, got %v", 64000, first.Body["max_tokens"])
	}
	if thinking := first.Body["thinking"].(map[string]any); thinking["type"] != "adaptive" {
		t.Errorf("expected adaptive thinking, got %v", thinking)
	}
	if effort := first.Body["output_config"].(map[string]any)["effort"]; effort != "high" {
		t.Errorf("expected effort high, got %v", effort)
	}
	if _, ok := first.Body["cache_control"]; !ok {
		t.Error("expected automatic caching on the official API")
	}
	system := first.Body["system"].([]any)[0].(map[string]any)
	if system["text"] != systemPrompt || system["cache_control"] == nil {
		t.Errorf("expected the cached system prompt, got %v", system)
	}
	if first.Body["fallbacks"] != "default" || !strings.Contains(first.Header.Get("anthropic-beta"), "server-side-fallback-2026-07-01") {
		t.Errorf("expected fallbacks:default with its beta header, got %v / %q", first.Body["fallbacks"], first.Header.Get("anthropic-beta"))
	}
	sent := first.Body["tools"].([]any)
	if len(sent) != len(tools.Specs)+len(tools.AgentSpecs) {
		t.Fatalf("expected %d tools, got %d", len(tools.Specs)+len(tools.AgentSpecs), len(sent))
	}
	if _, eager := sent[0].(map[string]any)["eager_input_streaming"]; eager {
		t.Error("expected eager input streaming to stay off")
	}

	second := testutil.MessagesOf(t, fake.Request(1))
	if len(second) != 3 {
		t.Fatalf("expected user, assistant, user in the second request, got %d messages", len(second))
	}
	firstMessages := testutil.MessagesOf(t, first)
	if fmt.Sprint(firstMessages[0]) != fmt.Sprint(second[0]) {
		t.Fatalf("expected the second request to start with the first request's messages")
	}
	if got := strings.Join(testutil.ContentTypes(second[1]), ","); got != "thinking,text,tool_use" {
		t.Errorf("expected the assistant turn replayed whole, got %s", got)
	}
	assistantBlocks := second[1].(map[string]any)["content"].([]any)
	if assistantBlocks[0].(map[string]any)["signature"] != "sig-1" {
		t.Errorf("expected the thinking signature to be replayed, got %v", assistantBlocks[0])
	}
	if input := assistantBlocks[2].(map[string]any)["input"].(map[string]any); input["path"] != "." {
		t.Errorf("expected the tool input to be replayed, got %v", input)
	}
	toolResult := second[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if toolResult["type"] != "tool_result" || toolResult["tool_use_id"] != "toolu_1" {
		t.Errorf("expected the tool result first in the next user message, got %v", toolResult)
	}

	if len(conv.conversation.Messages) != 4 || conv.conversation.Provider != provider.Anthropic || len(conv.pendingToolResults) != 0 {
		t.Fatalf("expected a four-message anthropic conversation, got %+v", conv)
	}

	entries, _ := loadConversationHistoryEntries()
	last := entries[len(entries)-1]
	if last.Type != "assistant" || last.ResponseID != "msg_2" || last.ContextTokens != 180 || last.Provider != provider.Anthropic {
		t.Fatalf("expected the assistant entry with usage, got %+v", last)
	}
	if last.PromptTokens != 130 || last.CacheReadTokens != 20 || last.CacheWriteTokens != 10 {
		t.Errorf("expected the cache usage recorded, got %+v", last)
	}
	// The first response's usage is on its tool call entry; it counts once.
	if usage := conversationCacheUsage(entries); usage.responses != 2 || usage.promptTokens != 260 || usage.read != 40 || usage.written != 20 {
		t.Errorf("expected the cache usage of two responses, got %+v", usage)
	}
}

func TestAnthropicCustomBaseURLSkipsOfficialOnlyFeatures(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("hi").Stop("end_turn", ""))
	if _, err := sendPromptStream(context.Background(), fake.Provider(false), "hello", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}

	body := fake.Request(0).Body
	if _, ok := body["fallbacks"]; ok {
		t.Error("expected no fallbacks behind a custom base URL")
	}
	if _, ok := body["cache_control"]; ok {
		t.Error("expected no automatic caching behind a custom base URL")
	}
}

func lastBlockCacheControl(message any) any {
	blocks := message.(map[string]any)["content"].([]any)
	return blocks[len(blocks)-1].(map[string]any)["cache_control"]
}

func TestAnthropicCustomBaseURLMarksOnlyTheNewestMessageForCaching(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Done.").Stop("end_turn", ""),
	)
	conv, err := sendPromptStream(context.Background(), fake.Provider(false), "list files", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium})
	if err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}

	first := testutil.MessagesOf(t, fake.Request(0))
	if lastBlockCacheControl(first[0]) == nil {
		t.Error("expected a cache breakpoint on the prompt")
	}
	second := testutil.MessagesOf(t, fake.Request(1))
	if lastBlockCacheControl(second[0]) != nil {
		t.Error("expected the earlier breakpoint to be gone from the next request")
	}
	if lastBlockCacheControl(second[2]) == nil {
		t.Error("expected a cache breakpoint on the tool results")
	}
	for i, raw := range conv.conversation.Messages {
		if strings.Contains(string(raw), "cache_control") {
			t.Errorf("expected the stored transcript to carry no breakpoints, message %d: %s", i, raw)
		}
	}
}

func TestAnthropicOneOffCallsAreNotCached(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("summary").Stop("end_turn", ""))
	if _, err := fake.Provider(true).Complete(context.Background(), "claude-opus-5-5", "Summarize.", "history"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	body := fake.Request(0).Body
	if _, ok := body["cache_control"]; ok {
		t.Error("expected no automatic caching on a one-off call")
	}
	if system := body["system"].([]any)[0].(map[string]any); system["cache_control"] != nil {
		t.Errorf("expected no breakpoint on a one-off system prompt, got %v", system)
	}
}

func TestAnthropicLegacyModelsGetNoThinkingOrEffort(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("hi").Stop("end_turn", ""))
	if _, err := sendPromptStream(context.Background(), fake.Provider(true), "hello", conversationState{}, turnOptions{model: "claude-haiku-4-5-20251001", effort: provider.EffortHigh}); err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}

	body := fake.Request(0).Body
	for _, field := range []string{"thinking", "output_config", "fallbacks"} {
		if _, ok := body[field]; ok {
			t.Errorf("expected no %s for a legacy model, got %v", field, body[field])
		}
	}
	if body["max_tokens"].(float64) != 32000 {
		t.Errorf("expected max_tokens %d, got %v", 32000, body["max_tokens"])
	}
}

func TestAnthropicRefusalDiscardsTheResponse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("I can").Stop("refusal", `,"stop_details":{"type":"refusal","category":"cyber","explanation":"policy"}`))
	start := conversationState{
		conversation:       provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"}]}`), json.RawMessage(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_9","name":"read_dir","input":{"path":"."}}]}`)}},
		pendingToolResults: []provider.ToolResult{{CallID: "toolu_9", Name: "read_dir", Output: "a.txt"}},
	}

	conv, err := sendPromptStream(context.Background(), fake.Provider(true), "next", start, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium})
	if err == nil || !strings.Contains(err.Error(), "declined") || !strings.Contains(err.Error(), "cyber") {
		t.Fatalf("expected a refusal error naming the category, got %v", err)
	}
	if len(conv.conversation.Messages) != 2 || len(conv.pendingToolResults) != 1 {
		t.Fatalf("expected the conversation and pending results to be unchanged, got %+v", conv)
	}
}

func TestAnthropicIncompleteStreamIsRetriedAndNeverStored(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Thinking("sig-cut").Unfinished(),
		// message_stop without a stop reason: the message is still incomplete.
		testutil.NewSSE("msg_2").Thinking("sig-cut").Event("message_stop", `{"type":"message_stop"}`).Unfinished(),
		testutil.NewSSE("msg_3").Text("ok").Stop("end_turn", ""),
	)
	conv, err := sendPromptStream(context.Background(), fake.Provider(true), "hello", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium})
	if err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if fake.RequestCount() != 3 {
		t.Fatalf("expected two retries, got %d request(s)", fake.RequestCount())
	}
	if strings.Contains(string(conv.conversation.Messages[1]), "sig-cut") {
		t.Fatal("expected the unfinished response to be discarded")
	}
}

func TestAnthropicOverloadedStreamErrorIsRetried(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	overloaded := testutil.NewSSE("msg_1").Event("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`).Unfinished()
	fake := testutil.NewFakeAnthropic(t, overloaded, testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""))
	if _, err := sendPromptStream(context.Background(), fake.Provider(true), "hello", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("expected the overload to be retried, got %v", err)
	}
	if fake.RequestCount() != 2 {
		t.Fatalf("expected two requests, got %d", fake.RequestCount())
	}
}

func TestAnthropicCutOffToolCallIsNotRun(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "write_file", `{"path":"a.txt","content":"par`).Stop("max_tokens", ""),
		testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""),
	)
	p := fake.Provider(true)

	conv, err := sendPromptStream(context.Background(), p, "write it", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium})
	if err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("expected a cut-off error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "a.txt")); statErr == nil {
		t.Fatal("expected the cut-off write not to run")
	}
	if len(conv.pendingToolResults) != 1 || !conv.pendingToolResults[0].IsError {
		t.Fatalf("expected an error result to be pending, got %+v", conv.pendingToolResults)
	}

	if _, err := sendPromptStream(context.Background(), p, "try again", conv, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("next prompt: %v", err)
	}
	user := testutil.MessagesOf(t, fake.Request(1))[2].(map[string]any)["content"].([]any)
	if user[0].(map[string]any)["is_error"] != true || user[1].(map[string]any)["text"] != modelNote("claude-opus-5-5", "anthropic")+"try again" {
		t.Fatalf("expected the error result before the new prompt, got %v", user)
	}
}

func TestAnthropicFallbackTurnOnlyRunsServedToolCalls(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Thinking("sig-declined").Text("Partial ").ToolUse("toolu_declined", "delete_dir", `{"path":"src"}`).
			Fallback("claude-opus-5-5", "claude-opus-4-8").Text("Served.").ToolUse("toolu_served", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("done").Stop("end_turn", ""),
	)
	if err := os.Mkdir(filepath.Join(workDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}

	conv, err := sendPromptStream(context.Background(), fake.Provider(true), "go", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium})
	if err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "src")); statErr != nil {
		t.Fatal("expected the declined delete_dir not to run")
	}

	second := testutil.MessagesOf(t, fake.Request(1))
	if got := strings.Join(testutil.ContentTypes(second[1]), ","); got != "text,fallback,text,tool_use" {
		t.Fatalf("expected only text before the fallback block, got %s", got)
	}
	results := second[2].(map[string]any)["content"].([]any)
	if len(results) != 1 || results[0].(map[string]any)["tool_use_id"] != "toolu_served" {
		t.Fatalf("expected a result for the served call only, got %v", results)
	}
	if len(conv.conversation.Messages) != 4 {
		t.Fatalf("expected four messages, got %d", len(conv.conversation.Messages))
	}
}

func TestAnthropicFallbacksAreDroppedWhenRejected(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""), testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""))
	fake.Reject = func(body map[string]any) (int, string, bool) {
		if _, ok := body["fallbacks"]; ok {
			return http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"fallbacks: not available for this organization"}}`, true
		}
		return 0, "", false
	}
	p := fake.Provider(true)

	if _, err := sendPromptStream(context.Background(), p, "hello", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("expected a retry without fallbacks, got %v", err)
	}
	if _, err := sendPromptStream(context.Background(), p, "again", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	if fake.RequestCount() != 3 {
		t.Fatalf("expected one rejected and two successful requests, got %d", fake.RequestCount())
	}
	if _, ok := fake.Request(2).Body["fallbacks"]; ok {
		t.Fatal("expected fallbacks to stay off for the rest of the session")
	}
}

func TestAnthropicAnswersEveryUnansweredToolUse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	start := conversationState{conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{
		json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"}]}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_a","name":"read_dir","input":{"path":"."}},{"type":"tool_use","id":"toolu_b","name":"read_dir","input":{"path":"."}}]}`),
	}}, pendingToolResults: []provider.ToolResult{{CallID: "toolu_b", Output: "b"}, {CallID: "toolu_stale", Output: "x"}}}

	if _, err := sendPromptStream(context.Background(), fake.Provider(true), "next", start, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}
	user := testutil.MessagesOf(t, fake.Request(0))[2].(map[string]any)["content"].([]any)
	if len(user) != 3 || user[0].(map[string]any)["tool_use_id"] != "toolu_a" || user[0].(map[string]any)["is_error"] != true || user[1].(map[string]any)["tool_use_id"] != "toolu_b" {
		t.Fatalf("expected results for exactly toolu_a (error) and toolu_b, then the prompt; got %v", user)
	}
}

func TestAnthropicCompactionSeedsATranscript(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	recordHistory(historyEntry{Type: "user", Content: "Please fix the parser."})
	recordHistory(historyEntry{Type: "assistant", Content: "Working on it.", ResponseID: "msg_old", Provider: provider.Anthropic})

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_sum").Thinking("sig").Text("Goal: fix the parser.").Stop("end_turn", ""))
	cfg := &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortHigh,
		conversation:    conversationState{conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"old"}]}`)}}},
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
	messages := cfg.conversation.conversation.Messages
	if len(messages) != 2 || !strings.Contains(string(messages[0]), "Goal: fix the parser.") || !strings.Contains(string(messages[1]), "Context loaded.") {
		t.Fatalf("expected a seeded two-message transcript, got %d messages", len(messages))
	}
}

func TestAnthropicThinkingBindingErrorIsRecognised(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t)
	fake.Reject = func(body map[string]any) (int, string, bool) {
		return http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: thinking block is bound to a different conversation"}}`, true
	}
	_, _, err := fake.Provider(true).Send(context.Background(), provider.Request{Model: "claude-opus-5-5", UserText: "hi"}, nil)
	if !provider.IsThinkingBindingError(err) {
		t.Fatalf("expected a thinking binding error, got %v", err)
	}
	var apiErr *anthropic.Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected an API error, got %T", err)
	}
}

func TestAnthropicDroppedConnectionIsRetried(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	fake := testutil.NewFakeAnthropic(t, "unused", testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""))
	fake.DropAfter = testutil.NewSSE("msg_1").Thinking("sig").Unfinished()
	if _, err := sendPromptStream(context.Background(), fake.Provider(true), "hello", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("expected the dropped connection to be retried, got %v", err)
	}
	if fake.RequestCount() != 2 {
		t.Fatalf("expected two requests, got %d", fake.RequestCount())
	}
}

func TestAnthropicTurnCompactedBetweenToolRoundsSendsTheResultsAsText(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	big := &testutil.SSE{}
	big.Event("message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":%d,"output_tokens":1}}}`, defaultClaudeAutoCompactTokens+1))
	fake := testutil.NewFakeAnthropic(t,
		big.ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_sum").Text("Goal: look around.").Stop("end_turn", ""),
		testutil.NewSSE("msg_2").Text("done").Stop("end_turn", ""),
	)
	cfg := &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortHigh,
		providers:       map[string]provider.Provider{provider.Anthropic: fake.Provider(true)},
		approver:        &bashApprover{},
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
