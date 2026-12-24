package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func deepSeekThinking(s *testutil.SSE, text string) *testutil.SSE {
	// DeepSeek's thinking blocks carry the reasoning text and may have no signature.
	s.Event("content_block_start", `{"type":"content_block_start","index":`+itoa(s.Index)+`,"content_block":{"type":"thinking","thinking":""}}`)
	s.Event("content_block_delta", `{"type":"content_block_delta","index":`+itoa(s.Index)+`,"delta":{"type":"thinking_delta","thinking":`+quote(text)+`}}`)
	s.Event("content_block_stop", `{"type":"content_block_stop","index":`+itoa(s.Index)+`}`)
	s.Index++
	return s
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func quote(text string) string {
	b, _ := json.Marshal(text)
	return string(b)
}

func TestDeepSeekRequestsAndReasoningReplay(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	// Credentials meant for Anthropic must never reach DeepSeek.
	// With only the auth token set, the SDK's defaults would send it as a bearer token.
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "anthropic-token")
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")

	keepAlive := ": keep-alive\n\n"
	fake := testutil.NewFakeAnthropic(t,
		keepAlive+deepSeekThinking(testutil.NewSSE("ds_1"), "Need to list files.").ToolUse("call_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		deepSeekThinking(testutil.NewSSE("ds_2"), "Now answer.").Text("Two files.").Stop("end_turn", ""),
		testutil.NewSSE("ds_3").Text("Bye.").Stop("end_turn", ""),
	)
	fake.DeepSeekModels = testutil.DeepSeekModels
	p := testutil.NewDeepSeek(fake)

	conv, err := sendPromptStream(context.Background(), p, "list files", conversationState{}, turnOptions{model: "deepseek-v4-pro", effort: provider.EffortMedium})
	if err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}
	if conv.conversation.Provider != provider.DeepSeek {
		t.Fatalf("expected a deepseek conversation, got %q", conv.conversation.Provider)
	}

	var messageRequests []testutil.Request
	for i := 0; i < fake.RequestCount(); i++ {
		if req := fake.Request(i); req.Body != nil {
			messageRequests = append(messageRequests, req)
		}
	}
	first := messageRequests[0]
	if got := first.Header.Get("X-Api-Key"); got != "ds-key" {
		t.Errorf("expected the DeepSeek key, got %q", got)
	}
	if auth := first.Header.Get("Authorization"); auth != "" {
		t.Errorf("expected no Anthropic bearer token to be sent, got %q", auth)
	}
	if _, ok := first.Body["thinking"]; ok {
		t.Errorf("expected thinking to be left at DeepSeek's default, got %v", first.Body["thinking"])
	}
	if effort := first.Body["output_config"].(map[string]any)["effort"]; effort != "high" {
		t.Errorf("expected medium to be sent as high, got %v", effort)
	}
	for _, field := range []string{"fallbacks", "cache_control"} {
		if _, ok := first.Body[field]; ok {
			t.Errorf("expected no %s for DeepSeek", field)
		}
	}
	if first.Body["max_tokens"].(float64) != 32000 {
		t.Errorf("expected max_tokens from DeepSeek's model list, got %v", first.Body["max_tokens"])
	}

	replayed := testutil.MessagesOf(t, messageRequests[1])[1].(map[string]any)["content"].([]any)[0].(map[string]any)
	if replayed["type"] != "thinking" || replayed["thinking"] != "Need to list files." {
		t.Fatalf("expected the reasoning to be sent back, got %v", replayed)
	}

	// The next user turn must still carry every earlier turn's reasoning.
	if _, err := sendPromptStream(context.Background(), p, "thanks", conv, turnOptions{model: "deepseek-v4-pro", effort: provider.EffortMedium}); err != nil {
		t.Fatalf("second turn: %v", err)
	}
	third := testutil.MessagesOf(t, messageRequests[0])
	_ = third
	last := fake.Request(fake.RequestCount() - 1)
	messages := testutil.MessagesOf(t, last)
	thinkingTexts := []string{}
	for _, message := range messages {
		if message.(map[string]any)["role"] != "assistant" {
			continue
		}
		for _, block := range message.(map[string]any)["content"].([]any) {
			if block.(map[string]any)["type"] == "thinking" {
				thinkingTexts = append(thinkingTexts, block.(map[string]any)["thinking"].(string))
			}
		}
	}
	if strings.Join(thinkingTexts, "|") != "Need to list files.|Now answer." {
		t.Fatalf("expected all earlier reasoning to be replayed, got %v", thinkingTexts)
	}
}

func TestDeepSeekEffortMapping(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	cases := map[provider.Effort]string{provider.EffortMinimal: "low", provider.EffortLow: "low", provider.EffortHigh: "high", provider.EffortXhigh: "high", provider.EffortMax: "max"}
	for effort, want := range cases {
		fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("ds").Text("ok").Stop("end_turn", ""))
		if _, err := sendPromptStream(context.Background(), testutil.NewDeepSeek(fake), "hi", conversationState{}, turnOptions{model: "deepseek-flash", effort: effort}); err != nil {
			t.Fatalf("%s: %v", effort, err)
		}
		if got := fake.Request(0).Body["output_config"].(map[string]any)["effort"]; got != want {
			t.Errorf("%s: expected %s, got %v", effort, want, got)
		}
	}

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("ds").Text("ok").Stop("end_turn", ""))
	if _, err := sendPromptStream(context.Background(), testutil.NewDeepSeek(fake), "hi", conversationState{}, turnOptions{model: "deepseek-flash", effort: provider.EffortNone}); err != nil {
		t.Fatalf("none: %v", err)
	}
	body := fake.Request(0).Body
	if thinking := body["thinking"].(map[string]any); thinking["type"] != "disabled" {
		t.Errorf("expected effort none to turn thinking off, got %v", thinking)
	}
	if _, ok := body["output_config"]; ok {
		t.Error("expected no effort when thinking is off")
	}
}

func TestDeepSeekBusyServerIsRetried(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("ds_1").Stop("insufficient_system_resource", ""),
		testutil.NewSSE("ds_2").Text("ok").Stop("end_turn", ""),
	)
	conv, err := sendPromptStream(context.Background(), testutil.NewDeepSeek(fake), "hi", conversationState{}, turnOptions{model: "deepseek-flash", effort: provider.EffortHigh})
	if err != nil {
		t.Fatalf("expected a retry, got %v", err)
	}
	if fake.RequestCount() != 2 || len(conv.conversation.Messages) != 2 {
		t.Fatalf("expected the busy response to be retried and discarded, got %d requests, %d messages", fake.RequestCount(), len(conv.conversation.Messages))
	}
}

func TestDeepSeekModelsAndCredentials(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, false)
	t.Setenv("DEEPSEEK_API_KEY", "ds-key")

	choices := provider.ModelChoices(provider.Model{}, nil)
	if len(choices) == 0 {
		t.Fatal("expected DeepSeek models")
	}
	for _, choice := range choices {
		if choice.Provider != provider.DeepSeek {
			t.Fatalf("expected only DeepSeek models with only a DeepSeek key, got %v", choice)
		}
	}
	if model := provider.DefaultModel(); model != (provider.Model{Provider: provider.DeepSeek, ID: provider.DefaultDeepSeekModel}) {
		t.Fatalf("expected the DeepSeek default, got %v", model)
	}
	t.Setenv("GOAT_MODEL", "deepseek-flash")
	if model, _ := startupModel(nil, ""); model != (provider.Model{Provider: provider.DeepSeek, ID: "deepseek-flash"}) {
		t.Fatalf("expected GOAT_MODEL to pick DeepSeek, got %v", model)
	}

	fake := testutil.NewFakeAnthropic(t)
	fake.DeepSeekModels = testutil.DeepSeekModels
	ids, err := testutil.NewDeepSeek(fake).ListModels(context.Background())
	if err != nil || strings.Join(ids, ",") != "deepseek-v4-pro,deepseek-flash" {
		t.Fatalf("expected DeepSeek's model list, got %v (%v)", ids, err)
	}
	if auth := fake.Request(0).Header.Get("Authorization"); auth != "Bearer ds-key" {
		t.Fatalf("expected the DeepSeek key on the model list, got %q", auth)
	}
}

func TestDeepSeekReasoningRejectionTriggersRecovery(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t)
	fake.Reject = func(body map[string]any) (int, string, bool) {
		return http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"The reasoning_content in the thinking mode must be passed back to the API."}}`, true
	}
	_, _, err := testutil.NewDeepSeek(fake).Send(context.Background(), provider.Request{Model: "deepseek-flash", UserText: "hi"}, nil)
	if !provider.IsThinkingBindingError(err) {
		t.Fatalf("expected the rejection to be recognised, got %v", err)
	}
}

func TestDeepSeekUnknownModelIsRefused(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, false)
	t.Setenv("DEEPSEEK_API_KEY", "ds-key")

	fake := testutil.NewFakeAnthropic(t)
	fake.DeepSeekModels = testutil.DeepSeekModels
	cfg := &config{model: provider.Model{Provider: provider.DeepSeek, ID: "deepseek-v4-pro"}, reasoningEffort: provider.EffortHigh, providers: map[string]provider.Provider{provider.DeepSeek: testutil.NewDeepSeek(fake)}}

	err := commandModel(context.Background(), cfg, []string{"deepseek-v4-por"})
	if err == nil || !strings.Contains(err.Error(), "no model named") {
		t.Fatalf("expected a typo to be refused, got %v", err)
	}
	if err := commandModel(context.Background(), cfg, []string{"deepseek-flash"}); err != nil {
		t.Fatalf("expected a listed model to be accepted, got %v", err)
	}
}

func TestStreamDroppedAfterKeepAliveOrPingIsRetried(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	for name, prelude := range map[string]string{"keep-alive": ": keep-alive\n\n", "ping": "event: ping\ndata: {\"type\":\"ping\"}\n\n"} {
		fake := testutil.NewFakeAnthropic(t, "unused", testutil.NewSSE("ds_2").Text("ok").Stop("end_turn", ""))
		fake.DropAfter = prelude
		if _, err := sendPromptStream(context.Background(), testutil.NewDeepSeek(fake), "hi", conversationState{}, turnOptions{model: "deepseek-flash", effort: provider.EffortHigh}); err != nil {
			t.Fatalf("%s: expected the dropped stream to be retried, got %v", name, err)
		}
	}
}
