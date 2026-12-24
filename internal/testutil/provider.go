package testutil

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/azs06/goat/internal/provider"
	"github.com/openai/openai-go/v3/responses"
)

// FakeProvider is a scripted Provider for tests that do not care about the wire format.
type FakeProvider struct {
	ProviderName string
	Responses    []*provider.Response
	// SendErrs, when set, are returned by the first Send calls in order; a nil one lets
	// that call take the next response.
	SendErrs    []error
	Requests    []provider.Request
	CompleteErr error
	// CompleteFailures makes the first Complete calls fail with a retryable error.
	CompleteFailures int
	CompleteCalls    int
	Summary          string
	Seeded           []string
	Listed           []string
}

func (f *FakeProvider) Name() string { return f.ProviderName }

func (f *FakeProvider) Send(ctx context.Context, req provider.Request, onText func(string)) (*provider.Response, bool, error) {
	f.Requests = append(f.Requests, req)
	if len(f.SendErrs) > 0 {
		err := f.SendErrs[0]
		f.SendErrs = f.SendErrs[1:]
		if err != nil {
			return nil, false, err
		}
	}
	if len(f.Responses) == 0 {
		return nil, false, errors.New("no scripted response")
	}
	resp := f.Responses[0]
	f.Responses = f.Responses[1:]
	return resp, false, nil
}

func (f *FakeProvider) Complete(ctx context.Context, model, system, prompt string) (string, error) {
	f.CompleteCalls++
	if f.CompleteErr != nil {
		return "", f.CompleteErr
	}
	if f.CompleteCalls <= f.CompleteFailures {
		return "", errFakeBusy
	}
	return f.Summary, nil
}

func (f *FakeProvider) Seed(ctx context.Context, model, summary string) (provider.Conversation, error) {
	f.Seeded = append(f.Seeded, model)
	return provider.Conversation{Provider: f.ProviderName, ResponseID: "seeded-" + model, Messages: []json.RawMessage{json.RawMessage(`{"seed":true}`)}}, nil
}

func (f *FakeProvider) RetryDelay(err error, attempt int) (time.Duration, bool) {
	return 0, errors.Is(err, errFakeBusy)
}

func (f *FakeProvider) ListModels(ctx context.Context) ([]string, error) { return f.Listed, nil }

var errFakeBusy = errors.New("busy")

// WriteAndEnd is a turn that writes out.txt, then ends. Several in a row are a model
// that writes again after its changes failed a check.
func WriteAndEnd(id string) []*provider.Response {
	return []*provider.Response{
		{ID: id + "-tools", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: id + "-call", Name: "write_file", Arguments: `{"path": "out.txt", "content": "` + id + `"}`}}},
		{ID: id + "-done", Stop: provider.StopEndTurn, Text: "done " + id},
	}
}

// OutputItem decodes an output item of OpenAI's Responses API.
func OutputItem(t *testing.T, raw string) responses.ResponseOutputItemUnion {
	t.Helper()

	var item responses.ResponseOutputItemUnion
	if err := json.Unmarshal([]byte(raw), &item); err != nil {
		t.Fatalf("unmarshal response output item: %v", err)
	}

	return item
}

// SetCredentials gives the test a key for the named providers and none for the others,
// with no model or effort chosen.
func SetCredentials(t *testing.T, openAI, anthropic bool) {
	t.Helper()
	for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "DEEPSEEK_API_KEY", "GOAT_MODEL", "OPENAI_MODEL", "GOAT_EFFORT", "OPENAI_REASONING_EFFORT"} {
		t.Setenv(name, "")
	}
	if openAI {
		t.Setenv("OPENAI_API_KEY", "sk-test")
	}
	if anthropic {
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	}
}

// RegisterEntries registers entries in this process for one test.
func RegisterEntries(t *testing.T, json string) {
	t.Helper()
	list, err := provider.ParseEntries([]byte(json))
	if err != nil {
		t.Fatal(err)
	}
	provider.ResetEntries()
	provider.RegisterEntries(list)
	t.Cleanup(provider.ResetEntries)
}
