package testutil

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/azs06/goat/internal/provider"
)

// FakeAnthropic is a local Messages API that replays scripted SSE streams and records
// every request, so tests exercise the real SDK end to end.
type FakeAnthropic struct {
	t        *testing.T
	Server   *httptest.Server
	mu       sync.Mutex
	streams  []string
	requests []Request
	// ModelInfo answers GET /v1/models/{id}; nil makes it return 404.
	ModelInfo map[string]any
	// Reject, when set, answers the next message request with this status and body.
	Reject func(body map[string]any) (int, string, bool)
	// DeepSeekModels answers DeepSeek's GET /models when set.
	DeepSeekModels string
	// DropAfter, when set, makes the next stream close the connection after this text.
	DropAfter string
}

func (f *FakeAnthropic) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/models" && f.DeepSeekModels != "" {
		f.mu.Lock()
		f.requests = append(f.requests, Request{Header: r.Header.Clone(), Raw: "GET /models"})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, f.DeepSeekModels)
		return
	}
	// DeepSeek serves the Anthropic API under /anthropic.
	r.URL.Path = strings.TrimPrefix(r.URL.Path, "/anthropic")
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/models/") {
		if f.ModelInfo == nil {
			http.Error(w, `{"type":"error","error":{"type":"not_found_error","message":"no"}}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(f.ModelInfo)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
		http.NotFound(w, r)
		return
	}

	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		f.t.Errorf("request body is not JSON: %v", err)
	}

	f.mu.Lock()
	f.requests = append(f.requests, Request{Header: r.Header.Clone(), Body: body, Raw: string(raw)})
	if f.Reject != nil {
		if status, message, ok := f.Reject(body); ok {
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			io.WriteString(w, message)
			return
		}
	}
	if len(f.streams) == 0 {
		f.mu.Unlock()
		f.t.Errorf("unexpected request %d", len(f.requests))
		http.Error(w, "no scripted response", http.StatusInternalServerError)
		return
	}
	stream := f.streams[0]
	f.streams = f.streams[1:]
	drop := f.DropAfter
	f.DropAfter = ""
	f.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	if drop != "" {
		io.WriteString(w, drop)
		w.(http.Flusher).Flush()
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			conn.Close()
		}
		return
	}
	io.WriteString(w, stream)
}

// Request is the i-th request, counting from 0.
func (f *FakeAnthropic) Request(i int) Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.requests) {
		f.t.Fatalf("expected at least %d request(s), got %d", i+1, len(f.requests))
	}
	return f.requests[i]
}

// RequestCount is how many requests came in.
func (f *FakeAnthropic) RequestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

// Provider returns an adapter talking to the fake server. official makes it behave as
// it does against the real API (fallbacks and automatic caching on).
func (f *FakeAnthropic) Provider(official bool) provider.Provider {
	return provider.NewAnthropicWith(official, option.WithBaseURL(f.Server.URL), option.WithAPIKey("test-key"), option.WithMaxRetries(0))
}

// NewFakeAnthropic starts a FakeAnthropic that answers message requests with streams, in
// order, and closes it with the test.
func NewFakeAnthropic(t *testing.T, streams ...string) *FakeAnthropic {
	fake := &FakeAnthropic{t: t, streams: streams}
	fake.Server = httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(fake.Server.Close)
	return fake
}

// Request is a request FakeAnthropic got.
type Request struct {
	Header http.Header
	Body   map[string]any
	Raw    string
}

// SSE builds an Anthropic event stream.
type SSE struct {
	events []string
	Index  int
}

// Event adds a raw event.
func (s *SSE) Event(name, data string) *SSE {
	s.events = append(s.events, fmt.Sprintf("event: %s\ndata: %s\n\n", name, data))
	return s
}

// Thinking adds a thinking block that has only its signature.
func (s *SSE) Thinking(signature string) *SSE {
	s.Event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"thinking","thinking":"","signature":""}}`, s.Index))
	s.Event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"signature_delta","signature":%q}}`, s.Index, signature))
	s.Event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, s.Index))
	s.Index++
	return s
}

// Text adds a text block that arrives in parts.
func (s *SSE) Text(parts ...string) *SSE {
	s.Event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"text","text":""}}`, s.Index))
	for _, part := range parts {
		s.Event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"text_delta","text":%q}}`, s.Index, part))
	}
	s.Event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, s.Index))
	s.Index++
	return s
}

// ToolUse adds a tool call whose JSON arguments arrive in parts.
func (s *SSE) ToolUse(id, name string, inputParts ...string) *SSE {
	s.Event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"tool_use","id":%q,"name":%q,"input":{}}}`, s.Index, id, name))
	for _, part := range inputParts {
		s.Event("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":%d,"delta":{"type":"input_json_delta","partial_json":%q}}`, s.Index, part))
	}
	s.Event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, s.Index))
	s.Index++
	return s
}

// Fallback adds the block that says another model took over.
func (s *SSE) Fallback(from, to string) *SSE {
	s.Event("content_block_start", fmt.Sprintf(`{"type":"content_block_start","index":%d,"content_block":{"type":"fallback","from":{"model":%q},"to":{"model":%q}}}`, s.Index, from, to))
	s.Event("content_block_stop", fmt.Sprintf(`{"type":"content_block_stop","index":%d}`, s.Index))
	s.Index++
	return s
}

// Stop ends the response for reason and returns the stream. extra is more JSON for the
// message_delta event, starting with a comma.
func (s *SSE) Stop(reason string, extra string) string {
	delta := fmt.Sprintf(`{"stop_reason":%q,"stop_sequence":null%s}`, reason, extra)
	s.Event("message_delta", fmt.Sprintf(`{"type":"message_delta","delta":%s,"usage":{"output_tokens":50}}`, delta))
	s.Event("message_stop", `{"type":"message_stop"}`)
	return strings.Join(s.events, "")
}

// Unfinished returns the stream without message_delta or message_stop.
func (s *SSE) Unfinished() string {
	return strings.Join(s.events, "")
}

// NewSSE starts the stream of the response with the given ID.
func NewSSE(id string) *SSE {
	s := &SSE{}
	s.Event("message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":%q,"type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":10,"output_tokens":1}}}`, id))
	return s
}

// MessagesOf returns the messages of a request.
func MessagesOf(t *testing.T, req Request) []any {
	t.Helper()
	messages, ok := req.Body["messages"].([]any)
	if !ok {
		t.Fatalf("request has no messages: %s", req.Raw)
	}
	return messages
}

// ContentTypes returns the types of a message's content blocks, in order.
func ContentTypes(message any) []string {
	var types []string
	for _, block := range message.(map[string]any)["content"].([]any) {
		types = append(types, block.(map[string]any)["type"].(string))
	}
	return types
}

// LastUserBlocks returns the content blocks of a request's last message.
func LastUserBlocks(t *testing.T, req Request) []map[string]any {
	t.Helper()
	messages := MessagesOf(t, req)
	var blocks []map[string]any
	for _, block := range messages[len(messages)-1].(map[string]any)["content"].([]any) {
		blocks = append(blocks, block.(map[string]any))
	}
	return blocks
}

// ToolNames returns the names of the tools a request offers.
func ToolNames(t *testing.T, req Request) []string {
	t.Helper()
	var names []string
	for _, tool := range req.Body["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	return names
}

// DeepSeekModels is a reply for FakeAnthropic.DeepSeekModels, as DeepSeek lists them.
const DeepSeekModels = `{"object":"list","data":[{"id":"deepseek-v4-pro","object":"model","owned_by":"deepseek","max_output_tokens":32000},{"id":"deepseek-flash","object":"model","owned_by":"deepseek"}]}`

// NewDeepSeek returns a DeepSeek adapter talking to the fake server.
func NewDeepSeek(fake *FakeAnthropic) provider.Provider {
	return provider.NewDeepSeekFor(fake.Server.URL+"/anthropic", "ds-key")
}
