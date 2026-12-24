package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

// blockStream makes routedAnthropic hold the request open until the client gives up.
const blockStream = "BLOCK"

// routedAnthropic is a Messages API for several conversations at once: each request
// is answered from the script of the key its first message contains, so agents running
// side by side each get their own replies whatever order they ask in.
type routedAnthropic struct {
	t       *testing.T
	server  *httptest.Server
	mu      sync.Mutex
	scripts map[string][]string
	seen    map[string][]testutil.Request
	// started counts the requests that reached a blockStream.
	started atomic.Int32
	// barrier, when set, holds the first request of each of its keys until all of them
	// have arrived.
	barrier *requestBarrier
	// hold, when set, holds the first request of each of its keys until its channel is
	// closed.
	hold map[string]chan struct{}
}

func (f *routedAnthropic) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
		http.NotFound(w, r)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		f.t.Errorf("request body is not JSON: %v", err)
	}
	first := ""
	if messages, ok := body["messages"].([]any); ok && len(messages) > 0 {
		encoded, _ := json.Marshal(messages[0])
		first = string(encoded)
	}

	f.mu.Lock()
	key := ""
	for k := range f.scripts {
		if strings.Contains(first, k) {
			key = k
		}
	}
	f.seen[key] = append(f.seen[key], testutil.Request{Header: r.Header.Clone(), Body: body, Raw: string(raw)})
	if key == "" || len(f.scripts[key]) == 0 {
		f.mu.Unlock()
		f.t.Errorf("unexpected request for %q: %.200s", key, first)
		http.Error(w, "no scripted response", http.StatusInternalServerError)
		return
	}
	stream := f.scripts[key][0]
	if stream != blockStream {
		f.scripts[key] = f.scripts[key][1:]
	}
	var barrier chan struct{}
	// A hold can span several steps of a terminal test; a barrier only the time the
	// requests take to arrive.
	limit := 10 * time.Second
	if b := f.barrier; b != nil && b.keys[key] && len(f.seen[key]) == 1 {
		b.arrived++
		if b.arrived == len(b.keys) {
			close(b.all)
		}
		barrier = b.all
	}
	if hold := f.hold[key]; hold != nil && len(f.seen[key]) == 1 {
		barrier = hold
		limit = time.Minute
	}
	f.mu.Unlock()

	if barrier != nil {
		select {
		case <-barrier:
		case <-time.After(limit):
			f.t.Errorf("the request for %s waited for the others in vain: they did not run at the same time", key)
		case <-r.Context().Done():
			return
		}
	}

	if stream == blockStream {
		f.started.Add(1)
		<-r.Context().Done()
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	io.WriteString(w, stream)
}

// requests are the requests the conversation with key made.
func (f *routedAnthropic) requests(key string) []testutil.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen[key])
}

func (f *routedAnthropic) provider() provider.Provider {
	return provider.NewAnthropicWith(true, option.WithBaseURL(f.server.URL), option.WithAPIKey("test-key"), option.WithMaxRetries(0))
}

func newRoutedAnthropic(t *testing.T, scripts map[string][]string) *routedAnthropic {
	f := &routedAnthropic{t: t, scripts: scripts, seen: map[string][]testutil.Request{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

// requestBarrier holds requests until n have arrived, failing the test when they do not
// within a few seconds: requests that only come one after another never all arrive.
type requestBarrier struct {
	keys    map[string]bool
	arrived int
	all     chan struct{}
}

func newRequestBarrier(keys ...string) *requestBarrier {
	b := &requestBarrier{keys: map[string]bool{}, all: make(chan struct{})}
	for _, k := range keys {
		b.keys[k] = true
	}
	return b
}

// agentTestConfig is a config whose model talks to fake, with a subagent host made
// with limits. interactive makes the host ask main about commands, and lets agents
// run in the background with color on.
func agentTestConfig(t *testing.T, fake *routedAnthropic, limits subagent.Config, interactive bool) (*config, *agentHost) {
	t.Helper()
	cfg := newTestConfig(t, fake.provider())
	cfg.interactive = interactive
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })
	previous := history.ActiveConversationID
	history.ActiveConversationID = "c-main-test"
	t.Cleanup(func() { history.ActiveConversationID = previous })
	h := newAgentHost(cfg, limits, interactive)
	cfg.agents = h
	t.Cleanup(func() { h.m.StopAll(3 * time.Second) })
	return cfg, h
}

// toolResultsOf returns the tool_result blocks of a request's last message.
func toolResultsOf(t *testing.T, req testutil.Request) []map[string]any {
	t.Helper()
	messages := testutil.MessagesOf(t, req)
	content, _ := messages[len(messages)-1].(map[string]any)["content"].([]any)
	var results []map[string]any
	for _, block := range content {
		if b, ok := block.(map[string]any); ok && b["type"] == "tool_result" {
			results = append(results, b)
		}
	}
	return results
}

// uiTestHost is a host whose agents run run instead of real turns, with cfg's agents
// set to it and the footer reading it.
func uiTestHost(t *testing.T, run subagent.Runner) (*config, *agentHost) {
	t.Helper()
	cfg := &config{approver: &ui.Approver{}}
	h := &agentHost{cfg: cfg, pending: map[string]childSettings{}}
	h.m = subagent.NewManager(subagent.Config{}, run)
	cfg.agents = h
	previous := runningAgents.Swap(h)
	t.Cleanup(func() {
		h.m.StopAll(3 * time.Second)
		runningAgents.Store(previous)
	})
	return cfg, h
}

// blockingRunner holds each turn until it is cancelled; asking makes it wait for
// approval first.
func blockingRunner(asking bool) subagent.Runner {
	return countingBlockingRunner(asking, nil)
}

// countingBlockingRunner is blockingRunner counting the turns that returned.
func countingBlockingRunner(asking bool, returned *atomic.Int32) subagent.Runner {
	return func(ctx context.Context, a *subagent.Agent, prompt string) (string, error) {
		if returned != nil {
			defer returned.Add(1)
		}
		if asking {
			a.SetState(subagent.WaitingApproval)
		}
		<-ctx.Done()
		return "", context.Cause(ctx)
	}
}

func spawnTest(t *testing.T, h *agentHost, label, prompt string) *subagent.Agent {
	t.Helper()
	a, err := h.m.Spawn(subagent.SpawnOptions{Label: label, Mode: "explore", ParentConv: "c-main", ConvID: "c-" + label, Background: true, Prompt: prompt})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// scriptedLines is terminal input for approvals. It answers one line per read and
// fails the test if two reads ever overlap.
type scriptedLines struct {
	t       *testing.T
	mu      sync.Mutex
	lines   []string
	reads   atomic.Int32
	reading atomic.Int32
}

func (s *scriptedLines) Read(p []byte) (int, error) {
	if s.reading.Add(1) > 1 {
		s.t.Error("two reads of the terminal at once")
	}
	defer s.reading.Add(-1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) == 0 {
		return 0, io.EOF
	}
	s.reads.Add(1)
	n := copy(p, s.lines[0])
	s.lines = s.lines[1:]
	return n, nil
}
