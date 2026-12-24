// The tests here talk to a fake API through internal/testutil, which imports provider, so
// they are in a package of their own.
package provider_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestAnthropicOneOffCallsAreNotCached(t *testing.T) {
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

func TestAnthropicThinkingBindingErrorIsRecognised(t *testing.T) {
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

func TestDeepSeekReasoningRejectionTriggersRecovery(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t)
	fake.Reject = func(body map[string]any) (int, string, bool) {
		return http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"The reasoning_content in the thinking mode must be passed back to the API."}}`, true
	}
	_, _, err := testutil.NewDeepSeek(fake).Send(context.Background(), provider.Request{Model: "deepseek-flash", UserText: "hi"}, nil)
	if !provider.IsThinkingBindingError(err) {
		t.Fatalf("expected the rejection to be recognised, got %v", err)
	}
}
