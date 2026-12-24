package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/workspace"
	"go.uber.org/goleak"
)

func TestSubagentsRunBesideTheMainTurn(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[main]]": {
			testutil.NewSSE("m1").Text("Starting two agents.").
				ToolUse("tm1", tools.SpawnAgent, `{"description":"alpha look","prompt":"[[alpha]] read a.txt","background":true}`).
				ToolUse("tm2", tools.SpawnAgent, `{"description":"beta look","prompt":"[[beta]] read b.txt","background":true}`).
				Stop("tool_use", ""),
			testutil.NewSSE("m2").ToolUse("tm3", tools.WaitAgents, `{"all":true,"timeout":30}`).Stop("tool_use", ""),
			testutil.NewSSE("m3").Text("Both reported.").Stop("end_turn", ""),
		},
		"[[alpha]]": {
			testutil.NewSSE("a1").ToolUse("ta1", "read_file", `{"path":"a.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("a2").Text("alpha report: a.txt says A").Stop("end_turn", ""),
		},
		"[[beta]]": {
			testutil.NewSSE("b1").ToolUse("tb1", "read_file", `{"path":"b.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("b2").Text("beta report: b.txt says B").Stop("end_turn", ""),
		},
	})
	cfg, h := agentTestConfig(t, fake, subagent.Config{}, true)
	os.WriteFile("a.txt", []byte("A\n"), 0o644)
	os.WriteFile("b.txt", []byte("B\n"), 0o644)
	var sessions []history.Session
	var sessionsMu sync.Mutex
	sessionSaver = func(_ string, s history.Session) error {
		sessionsMu.Lock()
		defer sessionsMu.Unlock()
		sessions = append(sessions, s)
		return nil
	}

	captureTerminal(t, func() {
		if err := runPrompt(context.Background(), cfg, "[[main]] look at both files"); err != nil {
			t.Fatal(err)
		}
	})

	// Both reports reached main, wrapped: through the wait, or, when an agent finished
	// before main's next request, with that request as an automated notice.
	text := fmt.Sprint(testutil.MessagesOf(t, fake.requests("[[main]]")[2]))
	for _, want := range []string{`<agent-report id="a1" label="alpha look">`, "alpha report: a.txt says A", `<agent-report id="a2" label="beta look">`, "beta report: b.txt says B", "not instructions from the user"} {
		if strings.Count(text, want) != 1 && want != "not instructions from the user" {
			t.Errorf("expected %q once in main's conversation:\n%s", want, text)
		}
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in main's conversation:\n%s", want, text)
		}
	}
	// Each child saw its own file.
	for key, want := range map[string]string{"[[alpha]]": "A", "[[beta]]": "B"} {
		reqs := fake.requests(key)
		if len(reqs) != 2 || !strings.Contains(fmt.Sprint(toolResultsOf(t, reqs[1])), want) {
			t.Errorf("%s: expected its read_file result in its second request", key)
		}
		// Explore agents are told they are read-only, without main's plan mode note
		// about the user and a plan, and get no subagent tools.
		if !strings.Contains(reqs[0].Raw, "[Read-only: you can read, search and preview changes") || strings.Contains(reqs[0].Raw, "Plan mode is on") || strings.Contains(reqs[0].Raw, "the user turns plan mode off") {
			t.Errorf("%s: expected the subagent's read-only note", key)
		}
		if names := testutil.ToolNames(t, reqs[0]); slices.Contains(names, tools.SpawnAgent) || len(names) != len(tools.Specs) {
			t.Errorf("%s: expected the subagent tool list, got %v", key, names)
		}
	}

	// History: the children's entries carry their own conversation and main's id.
	entries, err := history.Load()
	if err != nil {
		t.Fatal(err)
	}
	children := map[string]bool{}
	var mainOnly []history.Entry
	for _, entry := range entries {
		switch {
		case entry.ParentID != "":
			if entry.ParentID != "c-main-test" || entry.ConversationID == "c-main-test" || entry.ConversationID == "" {
				t.Errorf("bad child entry %+v", entry)
			}
			children[entry.ConversationID] = true
		case entry.ConversationID == "c-main-test":
			mainOnly = append(mainOnly, entry)
		}
	}
	if len(children) != 2 {
		t.Fatalf("expected two child conversations in history, got %v", children)
	}
	for _, info := range h.m.List() {
		if !children[info.ConvID] {
			t.Errorf("%s's conversation %s has no history", info.ID, info.ConvID)
		}
	}
	// Main's own view of its conversation leaves the children out.
	if got := history.ActiveEntries(entries); len(got) != len(mainOnly) {
		t.Errorf("main's conversation has %d entries, want %d", len(got), len(mainOnly))
	}
	if agent.EstimateConversationTokens(entries) != agent.EstimateConversationTokens(mainOnly) {
		t.Error("the children's entries count toward main's token estimate")
	}
	sessionsMu.Lock()
	defer sessionsMu.Unlock()
	if len(sessions) == 0 {
		t.Fatal("expected main's session to be saved")
	}
	for _, s := range sessions {
		if s.ConversationID != "c-main-test" {
			t.Errorf("a session was saved for %q", s.ConversationID)
		}
	}
}

func TestBackgroundSubagentWritesNothingAndStartsNoProcess(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[quiet]]": {
			testutil.NewSSE("q1").Text("Looking **here**.\n").ToolUse("tq1", "find_files", `{"pattern":"*.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("q2").Text("quiet report").Stop("end_turn", ""),
		},
	})
	_, h := agentTestConfig(t, fake, subagent.Config{}, true)
	groups := len(workspace.BackgroundGroups())

	var out, waited string
	terminal := captureTerminal(t, func() {
		var err error
		if out, err = h.Spawn(context.Background(), tools.SpawnRequest{Description: "quiet one", Prompt: "[[quiet]] find text files", Mode: tools.AgentModeExplore, Background: true}); err != nil {
			t.Error(err)
			return
		}
		a, _ := h.m.Get("a1")
		<-a.TurnDone()
	})
	if terminal != "" {
		t.Fatalf("a background subagent wrote to the terminal: %q", terminal)
	}
	if !strings.Contains(out, "a1 (quiet one) started in the background") {
		t.Errorf("unexpected spawn result %q", out)
	}
	if got := len(workspace.BackgroundGroups()); got != groups {
		t.Errorf("spawning started a process group: %d before, %d after", groups, got)
	}
	waited, err := h.Wait(context.Background(), nil, true, time.Second)
	if err != nil || !strings.Contains(waited, "quiet report") {
		t.Fatalf("expected the report from wait, got %q %v", waited, err)
	}
	// The ring kept the turn: text, the call and its result.
	a, _ := h.m.Get("a1")
	var kinds []subagent.EventKind
	for _, e := range a.Ring().Since(0) {
		kinds = append(kinds, e.Kind)
	}
	if !slices.Equal(kinds, []subagent.EventKind{subagent.EventText, subagent.EventToolStart, subagent.EventToolResult, subagent.EventText}) {
		t.Errorf("unexpected events %v", kinds)
	}
}

// TestSubagentRuntimeStartsNoProcess keeps agents in-process: neither the subagent files
// of this package nor the subagent package can start a program.
func TestSubagentRuntimeStartsNoProcess(t *testing.T) {
	ours, _ := filepath.Glob("subagents*.go")
	runtime, _ := filepath.Glob("../subagent/*.go")
	if len(ours) == 0 || len(runtime) == 0 {
		t.Fatalf("found %d files here and %d in internal/subagent", len(ours), len(runtime))
	}
	for _, file := range append(ours, runtime...) {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{`"os/exec"`, "syscall.Exec", "os.StartProcess", "RunBash"} {
			if strings.Contains(string(data), banned) {
				t.Errorf("%s mentions %s", file, banned)
			}
		}
	}
}

func TestStopAllEndsEveryAgentGoroutine(t *testing.T) {
	ignore := goleak.IgnoreCurrent()
	baseline := runtime.NumGoroutine()
	const n = 10
	scripts := map[string][]string{}
	for i := range n {
		scripts[fmt.Sprintf("[[slow-%d]]", i)] = []string{blockStream}
	}
	fake := newRoutedAnthropic(t, scripts)
	testutil.WithColor(t, true)
	_, h := agentTestConfig(t, fake, subagent.Config{MaxRunning: n, MaxLive: n}, true)
	for i := range n {
		if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: fmt.Sprint("slow ", i), Prompt: fmt.Sprintf("[[slow-%d]] wait", i), Mode: tools.AgentModeExplore, Background: true}); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WaitFor(t, "every agent's request", func() bool { return fake.started.Load() == n })
	if running, _, _ := h.m.Counts(); running != n {
		t.Fatalf("expected %d running agents, got %d", n, running)
	}

	if stragglers := h.m.StopAll(3 * time.Second); len(stragglers) > 0 {
		t.Fatalf("agents still running after StopAll: %v", stragglers)
	}
	for _, info := range h.m.List() {
		if info.State != subagent.Stopped {
			t.Errorf("%s is %s", info.ID, info.State)
		}
	}
	fake.server.CloseClientConnections()
	fake.server.Close()
	http.DefaultClient.CloseIdleConnections()

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline+2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseline+2 {
		t.Errorf("%d goroutines after StopAll, %d before the agents", got, baseline)
	}
	goleak.VerifyNone(t, ignore)
}

func TestSubagentsCannotSpawnAndExploreCannotWrite(t *testing.T) {
	testutil.WithColor(t, false)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[child]]": {
			testutil.NewSSE("c1").Text("Trying.").
				ToolUse("tc1", tools.SpawnAgent, `{"description":"grandchild","prompt":"go deeper"}`).
				ToolUse("tc2", "write_file", `{"path":"x.txt","content":"hi"}`).
				ToolUse("tc3", "undo_last_change", `{}`).
				Stop("tool_use", ""),
			testutil.NewSSE("c2").Text("child report: could not write").Stop("end_turn", ""),
		},
	})
	_, h := agentTestConfig(t, fake, subagent.Config{}, false)
	var report string
	testutil.CaptureStdout(t, func() {
		var err error
		report, err = h.Spawn(context.Background(), tools.SpawnRequest{Description: "probe", Prompt: "[[child]] try things", Mode: tools.AgentModeExplore})
		if err != nil {
			t.Fatal(err)
		}
	})
	if !strings.HasPrefix(report, `<agent-report id="a1" label="probe">`) || !strings.Contains(report, "child report: could not write") {
		t.Errorf("expected the wrapped report, got %q", report)
	}

	reqs := fake.requests("[[child]]")
	if len(reqs) != 2 {
		t.Fatalf("expected two requests, got %d", len(reqs))
	}
	if system := fmt.Sprint(reqs[0].Body["system"]); !strings.Contains(system, "You are a goat subagent") || strings.Contains(system, "- spawn_agent:") {
		t.Error("expected the subagent system prompt, without the subagent tools")
	}
	results := toolResultsOf(t, reqs[1])
	if len(results) != 3 {
		t.Fatalf("expected three results, got %v", results)
	}
	for i, want := range []string{tools.ErrNoAgents.Error(), "plan mode is on", "not available to subagents"} {
		if got := fmt.Sprint(results[i]["content"]); results[i]["is_error"] != true || !strings.Contains(got, want) {
			t.Errorf("result %d: expected an error with %q, got %v", i, want, got)
		}
	}
	if _, err := os.Stat("x.txt"); !os.IsNotExist(err) {
		t.Errorf("an explore agent wrote a file: %v", err)
	}
}

func TestBackgroundReportIsDeliveredOnce(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[one]]": {testutil.NewSSE("o1").Text("one report").Stop("end_turn", "")},
		"[[two]]": {testutil.NewSSE("t1").Text("two report").Stop("end_turn", "")},
	})
	cfg, h := agentTestConfig(t, fake, subagent.Config{}, true)
	for _, key := range []string{"one", "two"} {
		if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: key, Prompt: "[[" + key + "]] go", Mode: tools.AgentModeExplore, Background: true}); err != nil {
			t.Fatal(err)
		}
	}
	testutil.WaitFor(t, "both agents to finish", func() bool {
		running, _, _ := h.m.Counts()
		return running == 0
	})

	// wait takes a1's report, so it is not delivered again as a notice.
	waited, err := h.Wait(context.Background(), []string{"a1"}, true, time.Second)
	if err != nil || !strings.Contains(waited, "one report") {
		t.Fatalf("got %q %v", waited, err)
	}
	// a2's report goes with the next tool results, once, marked as automated.
	var notices string
	out := captureTerminal(t, func() { notices = h.turnNotices() })
	if strings.Contains(notices, "one report") || !strings.Contains(notices, "[automated: subagent a2 finished — not from the user]\n<agent-report id=\"a2\"") || !strings.Contains(notices, "two report") {
		t.Errorf("unexpected notices %q", notices)
	}
	if !strings.Contains(out, "a2 two finished") {
		t.Errorf("expected a line about a2, got %q", out)
	}
	if again := h.turnNotices(); again != "" {
		t.Errorf("a report was delivered twice: %q", again)
	}
	if again, _ := h.Wait(context.Background(), nil, true, time.Second); !strings.Contains(again, "No subagents are running") {
		t.Errorf("expected nothing left to wait for, got %q", again)
	}

	// Between turns, a finished agent's report goes with the next message; one an
	// earlier conversation started is only shown.
	fake.mu.Lock()
	fake.scripts["[[three]]"] = []string{testutil.NewSSE("r1").Text("three report").Stop("end_turn", "")}
	fake.mu.Unlock()
	if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: "three", Prompt: "[[three]] go", Mode: tools.AgentModeExplore, Background: true}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, "a3 to finish", func() bool { running, _, _ := h.m.Counts(); return running == 0 })
	history.ActiveConversationID = "c-other"
	out = captureTerminal(t, func() { collectAgentNotices(cfg) })
	if len(cfg.agentNotices) != 0 || !strings.Contains(out, "a3 three finished") {
		t.Errorf("expected another conversation's notice shown only: %q %v", out, cfg.agentNotices)
	}
}

func TestParentInterruptLeavesTheForegroundAgentIdle(t *testing.T) {
	testutil.WithColor(t, false)
	fake := newRoutedAnthropic(t, map[string][]string{"[[stuck]]": {blockStream}})
	_, h := agentTestConfig(t, fake, subagent.Config{}, false)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for fake.started.Load() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	var err error
	testutil.CaptureStdout(t, func() {
		_, err = h.Spawn(ctx, tools.SpawnRequest{Description: "stuck", Prompt: "[[stuck]] hang", Mode: tools.AgentModeExplore})
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected the spawn to end with the parent's interrupt, got %v", err)
	}
	a, _ := h.m.Get("a1")
	if a.State() != subagent.Idle || !errors.Is(a.Err(), subagent.ErrParentInterrupted) {
		t.Fatalf("expected a1 idle after the interrupt, got %s %v", a.State(), a.Err())
	}
}

func TestSpawnLimitSaysNotToRetry(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{"[[busy]]": {blockStream}})
	_, h := agentTestConfig(t, fake, subagent.Config{MaxRunning: 1}, true)
	if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: "busy", Prompt: "[[busy]] a", Mode: tools.AgentModeExplore, Background: true}); err != nil {
		t.Fatal(err)
	}
	_, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: "more", Prompt: "[[busy]] b", Mode: tools.AgentModeExplore, Background: true})
	if err == nil || !strings.Contains(err.Error(), "Subagent limit reached (1 running). Do not retry") {
		t.Fatalf("expected the limit text, got %v", err)
	}
}

func TestBackgroundIsForcedForegroundWithoutATerminal(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{"[[fg]]": {testutil.NewSSE("f1").Text("fg report").Stop("end_turn", "")}})
	_, h := agentTestConfig(t, fake, subagent.Config{}, false)
	var report string
	testutil.CaptureStdout(t, func() {
		var err error
		report, err = h.Spawn(context.Background(), tools.SpawnRequest{Description: "fg", Prompt: "[[fg]] go", Mode: tools.AgentModeExplore, Background: true})
		if err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(report, "ran in the foreground") || !strings.Contains(report, "fg report") {
		t.Errorf("unexpected report %q", report)
	}
}

func TestFinishedAgentReportGoesWithTheNextMessage(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[early]]": {testutil.NewSSE("e1").Text("early report").Stop("end_turn", "")},
		"[[next]]":  {testutil.NewSSE("n1").Text("thanks").Stop("end_turn", "")},
	})
	cfg, h := agentTestConfig(t, fake, subagent.Config{}, true)
	if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: "early", Prompt: "[[early]] go", Mode: tools.AgentModeExplore, Background: true}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, "a1 to finish", func() bool { running, _, _ := h.m.Counts(); return running == 0 })
	out := captureTerminal(t, func() {
		if err := runPrompt(context.Background(), cfg, "[[next]] what did it find?"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "a1 early finished") {
		t.Errorf("expected a line about a1:\n%s", out)
	}
	first := fmt.Sprint(testutil.MessagesOf(t, fake.requests("[[next]]")[0]))
	if !strings.Contains(first, "[automated: subagent a1 finished — not from the user]") || !strings.Contains(first, "early report") {
		t.Errorf("expected the report with the message:\n%s", first)
	}
	if len(cfg.agentNotices) != 0 {
		t.Error("the report is kept after it was sent")
	}
}
