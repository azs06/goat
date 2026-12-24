package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
)

func TestAnthropicAnswersEveryUnansweredToolUse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	start := State{Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{
		json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"}]}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_a","name":"read_dir","input":{"path":"."}},{"type":"tool_use","id":"toolu_b","name":"read_dir","input":{"path":"."}}]}`),
	}}, PendingToolResults: []provider.ToolResult{{CallID: "toolu_b", Output: "b"}, {CallID: "toolu_stale", Output: "x"}}}

	if _, err := RunTurn(context.Background(), fake.Provider(true), "next", start, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}
	user := testutil.MessagesOf(t, fake.Request(0))[2].(map[string]any)["content"].([]any)
	if len(user) != 3 || user[0].(map[string]any)["tool_use_id"] != "toolu_a" || user[0].(map[string]any)["is_error"] != true || user[1].(map[string]any)["tool_use_id"] != "toolu_b" {
		t.Fatalf("expected results for exactly toolu_a (error) and toolu_b, then the prompt; got %v", user)
	}
}

func TestAnthropicCustomBaseURLMarksOnlyTheNewestMessageForCaching(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Done.").Stop("end_turn", ""),
	)
	conv, err := RunTurn(context.Background(), fake.Provider(false), "list files", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium})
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
	for i, raw := range conv.Conversation.Messages {
		if strings.Contains(string(raw), "cache_control") {
			t.Errorf("expected the stored transcript to carry no breakpoints, message %d: %s", i, raw)
		}
	}
}

func TestAnthropicCustomBaseURLSkipsOfficialOnlyFeatures(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("hi").Stop("end_turn", ""))
	if _, err := RunTurn(context.Background(), fake.Provider(false), "hello", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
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

func TestAnthropicCutOffToolCallIsNotRun(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "write_file", `{"path":"a.txt","content":"par`).Stop("max_tokens", ""),
		testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""),
	)
	p := fake.Provider(true)

	conv, err := RunTurn(context.Background(), p, "write it", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium})
	if err == nil || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("expected a cut-off error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workDir, "a.txt")); statErr == nil {
		t.Fatal("expected the cut-off write not to run")
	}
	if len(conv.PendingToolResults) != 1 || !conv.PendingToolResults[0].IsError {
		t.Fatalf("expected an error result to be pending, got %+v", conv.PendingToolResults)
	}

	if _, err := RunTurn(context.Background(), p, "try again", conv, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
		t.Fatalf("next prompt: %v", err)
	}
	user := testutil.MessagesOf(t, fake.Request(1))[2].(map[string]any)["content"].([]any)
	if user[0].(map[string]any)["is_error"] != true || user[1].(map[string]any)["text"] != modelNote("claude-opus-5-5", "anthropic")+"try again" {
		t.Fatalf("expected the error result before the new prompt, got %v", user)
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
	if _, err := RunTurn(context.Background(), fake.Provider(true), "hello", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
		t.Fatalf("expected the dropped connection to be retried, got %v", err)
	}
	if fake.RequestCount() != 2 {
		t.Fatalf("expected two requests, got %d", fake.RequestCount())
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

	conv, err := RunTurn(context.Background(), fake.Provider(true), "go", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium})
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
	if len(conv.Conversation.Messages) != 4 {
		t.Fatalf("expected four messages, got %d", len(conv.Conversation.Messages))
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

	if _, err := RunTurn(context.Background(), p, "hello", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
		t.Fatalf("expected a retry without fallbacks, got %v", err)
	}
	if _, err := RunTurn(context.Background(), p, "again", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
		t.Fatalf("second prompt: %v", err)
	}
	if fake.RequestCount() != 3 {
		t.Fatalf("expected one rejected and two successful requests, got %d", fake.RequestCount())
	}
	if _, ok := fake.Request(2).Body["fallbacks"]; ok {
		t.Fatal("expected fallbacks to stay off for the rest of the session")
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
	conv, err := RunTurn(context.Background(), fake.Provider(true), "hello", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium})
	if err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if fake.RequestCount() != 3 {
		t.Fatalf("expected two retries, got %d request(s)", fake.RequestCount())
	}
	if strings.Contains(string(conv.Conversation.Messages[1]), "sig-cut") {
		t.Fatal("expected the unfinished response to be discarded")
	}
}

func TestAnthropicLegacyModelsGetNoThinkingOrEffort(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("hi").Stop("end_turn", ""))
	if _, err := RunTurn(context.Background(), fake.Provider(true), "hello", State{}, Options{Model: "claude-haiku-4-5-20251001", Effort: provider.EffortHigh}); err != nil {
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

func TestAnthropicOverloadedStreamErrorIsRetried(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	overloaded := testutil.NewSSE("msg_1").Event("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`).Unfinished()
	fake := testutil.NewFakeAnthropic(t, overloaded, testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""))
	if _, err := RunTurn(context.Background(), fake.Provider(true), "hello", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium}); err != nil {
		t.Fatalf("expected the overload to be retried, got %v", err)
	}
	if fake.RequestCount() != 2 {
		t.Fatalf("expected two requests, got %d", fake.RequestCount())
	}
}

func TestAnthropicRefusalDiscardsTheResponse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("I can").Stop("refusal", `,"stop_details":{"type":"refusal","category":"cyber","explanation":"policy"}`))
	start := State{
		Conversation:       provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"}]}`), json.RawMessage(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_9","name":"read_dir","input":{"path":"."}}]}`)}},
		PendingToolResults: []provider.ToolResult{{CallID: "toolu_9", Name: "read_dir", Output: "a.txt"}},
	}

	conv, err := RunTurn(context.Background(), fake.Provider(true), "next", start, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium})
	if err == nil || !strings.Contains(err.Error(), "declined") || !strings.Contains(err.Error(), "cyber") {
		t.Fatalf("expected a refusal error naming the category, got %v", err)
	}
	if len(conv.Conversation.Messages) != 2 || len(conv.PendingToolResults) != 1 {
		t.Fatalf("expected the conversation and pending results to be unchanged, got %+v", conv)
	}
}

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

	conv, err := RunTurn(context.Background(), p, "list files", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortHigh})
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

	if len(conv.Conversation.Messages) != 4 || conv.Conversation.Provider != provider.Anthropic || len(conv.PendingToolResults) != 0 {
		t.Fatalf("expected a four-message anthropic conversation, got %+v", conv)
	}

	entries, _ := history.Load()
	last := entries[len(entries)-1]
	if last.Type != "assistant" || last.ResponseID != "msg_2" || last.ContextTokens != 180 || last.Provider != provider.Anthropic {
		t.Fatalf("expected the assistant entry with usage, got %+v", last)
	}
	if last.PromptTokens != 130 || last.CacheReadTokens != 20 || last.CacheWriteTokens != 10 {
		t.Errorf("expected the cache usage recorded, got %+v", last)
	}
	// The first response's usage is on its tool call entry; it counts once.
	if usage := history.ConversationCacheUsage(entries); usage.Responses != 2 || usage.PromptTokens != 260 || usage.Read != 40 || usage.Written != 20 {
		t.Errorf("expected the cache usage of two responses, got %+v", usage)
	}
}

func lastBlockCacheControl(message any) any {
	blocks := message.(map[string]any)["content"].([]any)
	return blocks[len(blocks)-1].(map[string]any)["cache_control"]
}
