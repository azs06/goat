package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/responses"
)

func TestMaxToolRoundsHasNoLimitByDefault(t *testing.T) {
	for _, raw := range []string{"", "0", "-5", "many"} {
		t.Setenv("GOAT_MAX_TOOL_ROUNDS", raw)
		if got := maxToolRounds(); got != 0 {
			t.Fatalf("GOAT_MAX_TOOL_ROUNDS=%q: expected no limit, got %d", raw, got)
		}
	}
	t.Setenv("GOAT_MAX_TOOL_ROUNDS", " 500 ")
	if got := maxToolRounds(); got != 500 {
		t.Fatalf("expected 500, got %d", got)
	}
}

// Steered messages and agents' reports taken partway through a turn go again with the
// next request when the request that carried them fails.
func TestMidTurnTextSurvivesAFailedRequest(t *testing.T) {
	chdirForTest(t, t.TempDir())
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Done.").Stop("end_turn", ""),
	)
	var requests atomic.Int32
	fake.Reject = func(map[string]any) (int, string, bool) {
		if requests.Add(1) == 2 {
			return 400, `{"type":"error","error":{"type":"invalid_request_error","message":"flaky"}}`, true
		}
		return 0, "", false
	}
	steering, notices := "STEERED MESSAGE", "AGENT REPORT"
	opts := Options{
		Model:        "claude-opus-5-5",
		Effort:       provider.EffortMedium,
		TakeSteering: func() string { text := steering; steering = ""; return text },
		TakeNotices:  func() string { text := notices; notices = ""; return text },
	}
	p := fake.Provider(true)
	state, err := RunTurn(context.Background(), p, "list files", State{}, opts)
	if err == nil {
		t.Fatal("the second request should fail")
	}
	if !strings.Contains(state.PendingText, "STEERED MESSAGE") || !strings.Contains(state.PendingText, "AGENT REPORT") {
		t.Fatalf("the failed request's text should be kept: %q", state.PendingText)
	}
	if _, err := RunTurn(context.Background(), p, "go on", state, opts); err != nil {
		t.Fatal(err)
	}
	third := fake.Request(2).Raw
	if !strings.Contains(third, "STEERED MESSAGE") || !strings.Contains(third, "AGENT REPORT") || !strings.Contains(third, "go on") {
		t.Fatalf("the next request should carry the text again: %.2000s", third)
	}
}

func TestOpenAIRefusalThroughTheLoopKeepsPendingResults(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		var resp responses.Response
		json.Unmarshal([]byte(`{"id":"r-refused","status":"completed","output":[{"type":"message","id":"m","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"No."}]}]}`), &resp)
		return &resp, false, nil
	}

	start := State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-prev"}, PendingToolResults: []provider.ToolResult{{CallID: "call-1", Output: "x"}}}
	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "hello", start, Options{Model: provider.DefaultOpenAIModel, Effort: provider.EffortMedium})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected a refusal error, got %v", err)
	}
	if conv.Conversation.ResponseID != "resp-prev" || len(conv.PendingToolResults) != 1 {
		t.Fatalf("expected the state to be unchanged, got %+v", conv)
	}
}

func TestQueuedTextSteersTheNextToolRound(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Done.").Stop("end_turn", ""),
	)
	steering := []string{"also check the tests"}
	takeSteering := func() string {
		if len(steering) == 0 {
			return ""
		}
		text := steering[0]
		steering = steering[1:]
		return text
	}

	if _, err := RunTurn(context.Background(), fake.Provider(true), "list files", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortMedium, TakeSteering: takeSteering}); err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}

	second := testutil.MessagesOf(t, fake.Request(1))
	if got := strings.Join(testutil.ContentTypes(second[2]), ","); got != "tool_result,text" {
		t.Fatalf("expected the tool result followed by the queued text, got %s", got)
	}
	if text := second[2].(map[string]any)["content"].([]any)[1].(map[string]any)["text"]; text != "also check the tests" {
		t.Fatalf("expected the queued text, got %v", text)
	}

	entries, _ := history.Load()
	found := false
	for _, entry := range entries {
		found = found || entry.Type == "user" && entry.Content == "also check the tests"
	}
	if !found {
		t.Error("expected the queued message in the history")
	}
}

// A subagent of a conversation with no ID, as a continued older OpenAI one may be, is
// still told apart from main.
func TestResumeFromHistorySkipsSubagentsOfAnUnnamedConversation(t *testing.T) {
	chdirForTest(t, t.TempDir())
	child := Options{Subagent: true}
	for _, e := range []history.Entry{
		{Type: "user", Content: "hi", Provider: provider.OpenAI},
		{Type: "assistant", Content: "hello", ResponseID: "resp_main", Provider: provider.OpenAI},
		child.stamp(history.Entry{Type: "user", Content: "task", Provider: provider.OpenAI}),
		child.stamp(history.Entry{Type: "assistant", Content: "done", ResponseID: "resp_sub", Provider: provider.OpenAI}),
	} {
		history.Record(e)
	}
	response, _, err := history.LatestResumable()
	if err != nil || response != "resp_main" {
		t.Fatalf("got %q %v, want main's response", response, err)
	}
}

func TestRunTurnAnswersRemainingCallsWhenInterrupted(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	ctx, cancel := context.WithCancel(context.Background())
	callCount := 0
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		callCount++
		cancel()
		return &responses.Response{
			ID: "resp-calls",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"function_call","name":"read_dir","call_id":"call-1","arguments":"{\"path\":\".\"}"}`),
				testutil.OutputItem(t, `{"type":"function_call","name":"read_dir","call_id":"call-2","arguments":"{\"path\":\".\"}"}`),
			},
		}, false, nil
	}

	conv, err := RunTurn(ctx, provider.NewOpenAIWith(nil, stream), "list", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if callCount != 1 {
		t.Fatalf("expected no follow-up request after interruption, got %d request(s)", callCount)
	}
	if conv.Conversation.ResponseID != "resp-calls" || len(conv.PendingToolResults) != 2 {
		t.Fatalf("expected both calls to be answered and kept pending, got %+v", conv)
	}
}

func TestRunTurnContinuesThroughToolCallRounds(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	responsesToReturn := []*responses.Response{
		{
			ID: "resp-1",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"function_call","name":"read_dir","call_id":"call-1","arguments":"{\"path\":\".\"}"}`),
			},
		},
		{
			ID: "resp-2",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"function_call","name":"read_dir","call_id":"call-2","arguments":"{\"path\":\".\"}"}`),
			},
		},
		{
			ID: "resp-3",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Done."}]}`),
			},
		},
	}

	var receivedParams []responses.ResponseNewParams
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		receivedParams = append(receivedParams, params)
		index := len(receivedParams) - 1
		if index >= len(responsesToReturn) {
			t.Fatalf("unexpected streamed response request %d", index+1)
		}
		return responsesToReturn[index], false, nil
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "list files twice", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err != nil {
		t.Fatalf("send prompt stream: %v", err)
	}

	if conv.Conversation.ResponseID != "resp-3" {
		t.Fatalf("expected final response ID resp-3, got %q", conv.Conversation.ResponseID)
	}

	if len(receivedParams) != 3 {
		t.Fatalf("expected 3 streamed response requests, got %d", len(receivedParams))
	}

	if receivedParams[0].PreviousResponseID.Value != "" {
		t.Fatalf("expected initial request to omit previous response ID, got %q", receivedParams[0].PreviousResponseID.Value)
	}

	if receivedParams[1].PreviousResponseID.Value != "resp-1" {
		t.Fatalf("expected second request to continue from resp-1, got %q", receivedParams[1].PreviousResponseID.Value)
	}

	if receivedParams[2].PreviousResponseID.Value != "resp-2" {
		t.Fatalf("expected third request to continue from resp-2, got %q", receivedParams[2].PreviousResponseID.Value)
	}

	if len(receivedParams[1].Input.OfInputItemList) != 1 {
		t.Fatalf("expected one tool output in second request, got %d", len(receivedParams[1].Input.OfInputItemList))
	}

	secondToolOutputJSON, err := json.Marshal(receivedParams[1].Input.OfInputItemList[0])
	if err != nil {
		t.Fatalf("marshal second tool output: %v", err)
	}

	if !strings.Contains(string(secondToolOutputJSON), `"call_id":"call-1"`) {
		t.Fatalf("expected second request to include tool output for call-1, got %s", secondToolOutputJSON)
	}

	if len(receivedParams[2].Input.OfInputItemList) != 1 {
		t.Fatalf("expected one tool output in third request, got %d", len(receivedParams[2].Input.OfInputItemList))
	}

	thirdToolOutputJSON, err := json.Marshal(receivedParams[2].Input.OfInputItemList[0])
	if err != nil {
		t.Fatalf("marshal third tool output: %v", err)
	}

	if !strings.Contains(string(thirdToolOutputJSON), `"call_id":"call-2"`) {
		t.Fatalf("expected third request to include tool output for call-2, got %s", thirdToolOutputJSON)
	}
}

func TestRunTurnKeepsUnansweredToolOutputsWhenFollowupFails(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	argumentsJSON, err := json.Marshal(map[string]string{"path": "."})
	if err != nil {
		t.Fatalf("marshal read_dir arguments: %v", err)
	}

	var receivedParams []responses.ResponseNewParams
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		receivedParams = append(receivedParams, params)
		switch len(receivedParams) {
		case 1:
			return &responses.Response{
				ID: "resp-tool-round",
				Output: []responses.ResponseOutputItemUnion{
					testutil.OutputItem(t, fmt.Sprintf(`{"type":"function_call","name":"read_dir","call_id":"call-1","arguments":%q}`, string(argumentsJSON))),
				},
			}, false, nil
		case 2:
			return nil, false, fmt.Errorf("upstream failure")
		default:
			return &responses.Response{
				ID: "resp-recovered",
				Output: []responses.ResponseOutputItemUnion{
					testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Recovered."}]}`),
				},
			}, false, nil
		}
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "list files", State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-prev"}}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err == nil {
		t.Fatal("expected follow-up failure to be returned")
	}
	if conv.Conversation.ResponseID != "resp-tool-round" {
		t.Fatalf("expected latest successful response ID, got %q", conv.Conversation.ResponseID)
	}
	if len(conv.PendingToolResults) != 1 {
		t.Fatalf("expected the undelivered tool output to be kept, got %d", len(conv.PendingToolResults))
	}

	conv, err = RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "try again", conv, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err != nil {
		t.Fatalf("expected the next prompt to succeed, got %v", err)
	}
	if conv.Conversation.ResponseID != "resp-recovered" || len(conv.PendingToolResults) != 0 {
		t.Fatalf("expected a clean state after recovery, got %+v", conv)
	}

	retry := receivedParams[2]
	if retry.PreviousResponseID.Value != "resp-tool-round" {
		t.Fatalf("expected retry to continue from resp-tool-round, got %q", retry.PreviousResponseID.Value)
	}
	items := retry.Input.OfInputItemList
	if len(items) != 2 {
		t.Fatalf("expected pending tool output plus the new prompt, got %d item(s)", len(items))
	}
	itemsJSON, err := json.Marshal(items)
	if err != nil {
		t.Fatalf("marshal retry input: %v", err)
	}
	if !strings.Contains(string(itemsJSON), `"call_id":"call-1"`) || !strings.Contains(string(itemsJSON), "try again") {
		t.Fatalf("expected tool output for call-1 and the new prompt, got %s", itemsJSON)
	}
}

func TestRunTurnRetriesRateLimitErrors(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	defer func() {
		streamRetrySleeper = previousSleeper
	}()

	var callCount int
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		callCount++
		if callCount == 1 {
			return nil, false, &ssestream.StreamError{
				Message: "received error while streaming: rate limit",
				Event: ssestream.Event{
					Data: []byte(`{"error":{"type":"tokens","code":"rate_limit_exceeded","message":"Rate limit reached. Please try again in 1.022s.","param":null}}`),
				},
			}
		}

		return &responses.Response{
			ID: "resp-after-retry",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Recovered."}]}`),
			},
		}, false, nil
	}

	var slept []time.Duration
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error {
		slept = append(slept, delay)
		return nil
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "retry please", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err != nil {
		t.Fatalf("expected retry to succeed, got %v", err)
	}

	if conv.Conversation.ResponseID != "resp-after-retry" {
		t.Fatalf("expected resp-after-retry, got %q", conv.Conversation.ResponseID)
	}
	if callCount != 2 {
		t.Fatalf("expected 2 streamed calls, got %d", callCount)
	}
	if len(slept) != 1 {
		t.Fatalf("expected 1 sleep, got %d", len(slept))
	}
	if slept[0] < time.Second || slept[0] > 1100*time.Millisecond {
		t.Fatalf("expected parsed retry delay around 1.022s, got %s", slept[0])
	}
}

func TestRunTurnReturnsErrorAfterPartialOutputInterruption(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	var callCount int
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		callCount++
		return nil, true, &ssestream.StreamError{
			Message: "received error while streaming: rate limit",
			Event: ssestream.Event{
				Data: []byte(`{"error":{"type":"tokens","code":"rate_limit_exceeded","message":"Rate limit reached. Please try again in 1.022s.","param":null}}`),
			},
		}
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "partial retry", State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-prev"}}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err == nil {
		t.Fatal("expected interrupted partial output to return an error")
	}
	if !strings.Contains(err.Error(), "interrupted after partial text") {
		t.Fatalf("expected partial-output error, got %v", err)
	}
	if conv.Conversation.ResponseID != "resp-prev" {
		t.Fatalf("expected response ID to remain unchanged, got %q", conv.Conversation.ResponseID)
	}
	if callCount != 1 {
		t.Fatalf("expected no retry after partial output, got %d call(s)", callCount)
	}
}

func TestRunTurnReturnsErrorAfterRateLimitRetriesExhausted(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	previousSleeper := streamRetrySleeper
	defer func() {
		streamRetrySleeper = previousSleeper
	}()

	var callCount int
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		callCount++
		return nil, false, &ssestream.StreamError{
			Message: "received error while streaming: rate limit",
			Event: ssestream.Event{
				Data: []byte(`{"error":{"type":"tokens","code":"rate_limit_exceeded","message":"Rate limit reached. Please try again in 0.500s.","param":null}}`),
			},
		}
	}

	var slept []time.Duration
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error {
		slept = append(slept, delay)
		return nil
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "still limited", State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-prev"}}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err == nil {
		t.Fatal("expected rate-limit exhaustion to return an error")
	}
	if !strings.Contains(err.Error(), "request failed after") {
		t.Fatalf("expected exhausted-retries error, got %v", err)
	}
	if !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("expected original rate-limit detail to be preserved, got %v", err)
	}
	if conv.Conversation.ResponseID != "resp-prev" {
		t.Fatalf("expected response ID to remain unchanged, got %q", conv.Conversation.ResponseID)
	}
	if callCount != maxStreamRateLimitRetries+1 {
		t.Fatalf("expected %d streamed calls, got %d", maxStreamRateLimitRetries+1, callCount)
	}
	if len(slept) != maxStreamRateLimitRetries {
		t.Fatalf("expected %d sleeps, got %d", maxStreamRateLimitRetries, len(slept))
	}
}

func TestRunTurnRunsPastFortyRoundsByDefault(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	t.Setenv("GOAT_MAX_TOOL_ROUNDS", "")

	const rounds = 60
	callCount := 0
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		callCount++
		if callCount > rounds {
			return &responses.Response{
				ID:     fmt.Sprintf("resp-%d", callCount),
				Output: []responses.ResponseOutputItemUnion{testutil.OutputItem(t, `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}`)},
			}, false, nil
		}
		return &responses.Response{
			ID: fmt.Sprintf("resp-%d", callCount),
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, fmt.Sprintf(`{"type":"function_call","name":"read_dir","call_id":"call-%d","arguments":"{\"path\":\".\"}"}`, callCount)),
			},
		}, false, nil
	}

	_, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "keep going", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err != nil {
		t.Fatalf("expected the turn to finish, got %v", err)
	}
	if callCount != rounds+1 {
		t.Fatalf("expected %d requests, got %d", rounds+1, callCount)
	}
}

func TestRunTurnStopsAfterMaxToolRounds(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	t.Setenv("GOAT_MAX_TOOL_ROUNDS", "3")

	callCount := 0
	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		callCount++
		return &responses.Response{
			ID: fmt.Sprintf("resp-%d", callCount),
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, fmt.Sprintf(`{"type":"function_call","name":"read_dir","call_id":"call-%d","arguments":"{\"path\":\".\"}"}`, callCount)),
			},
		}, false, nil
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "loop forever", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err == nil || !strings.Contains(err.Error(), "tool rounds") {
		t.Fatalf("expected tool round limit error, got %v", err)
	}
	if callCount != 3 {
		t.Fatalf("expected 3 requests, got %d", callCount)
	}
	if len(conv.PendingToolResults) != 1 {
		t.Fatalf("expected the last round's output to stay pending, got %d", len(conv.PendingToolResults))
	}
}

func TestRunTurnWritesConversationHistory(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		return &responses.Response{
			ID: "resp-history",
			Output: []responses.ResponseOutputItemUnion{
				testutil.OutputItem(t, `{"type":"message","id":"msg-1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"History saved."}]}`),
			},
		}, false, nil
	}

	conv, err := RunTurn(context.Background(), provider.NewOpenAIWith(nil, stream), "hello history", State{}, Options{Model: provider.DefaultOpenAIModel, Effort: provider.DefaultEffort})
	if err != nil {
		t.Fatalf("send prompt stream: %v", err)
	}
	if conv.Conversation.ResponseID != "resp-history" {
		t.Fatalf("expected resp-history, got %q", conv.Conversation.ResponseID)
	}

	historyData, err := os.ReadFile(filepath.Join(testutil.StatePath(t, ""), "history.jsonl"))
	if err != nil {
		t.Fatalf("read history file: %v", err)
	}

	historyText := string(historyData)
	if !strings.Contains(historyText, `"type":"user"`) || !strings.Contains(historyText, `"content":"hello history"`) {
		t.Fatalf("expected user prompt in history, got %s", historyText)
	}
	if !strings.Contains(historyText, `"type":"assistant"`) || !strings.Contains(historyText, `"response_id":"resp-history"`) {
		t.Fatalf("expected assistant response in history, got %s", historyText)
	}
}
