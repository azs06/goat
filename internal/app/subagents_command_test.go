package app

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

func TestAgentsFooterPartCountsWithoutGit(t *testing.T) {
	testutil.WithColor(t, true)
	runningAgents.Store(nil)
	if part := agentsFooterPart(); part != "" {
		t.Fatalf("without a host: %q", part)
	}
	_, h := uiTestHost(t, blockingRunner(false))
	if part := agentsFooterPart(); part != "" {
		t.Fatalf("with no agents: %q", part)
	}
	spawnTest(t, h, "one", "p")
	testutil.WaitFor(t, "a1 running", func() bool { r, _, _ := h.m.Counts(); return r == 1 })
	if part := agentsFooterPart(); part != "1 agent running (/agents)" {
		t.Fatalf("got %q", part)
	}

	_, h2 := uiTestHost(t, blockingRunner(true))
	spawnTest(t, h2, "two", "p")
	spawnTest(t, h2, "three", "p")
	testutil.WaitFor(t, "both waiting", func() bool { _, w, _ := h2.m.Counts(); return w == 2 })
	if part := agentsFooterPart(); part != "2 agents running · 2 needs approval (/agents)" {
		t.Fatalf("got %q", part)
	}

	// After the model and the modes, replacing one already there.
	parts := withAgentsPart([]string{"model", "effort high", "plan mode", "code mode", "1 command running (/ps)", "old badge (/agents)", "main ↑"}, "NEW (/agents)")
	if strings.Join(parts, "|") != "model|effort high|plan mode|code mode|NEW (/agents)|1 command running (/ps)|main ↑" {
		t.Fatalf("got %q", parts)
	}
	if parts := withAgentsPart([]string{"model", "x (/agents)"}, ""); strings.Join(parts, "|") != "model" {
		t.Fatalf("got %q", parts)
	}
}

func TestTurnFrameShowsTheLiveAgentsBadge(t *testing.T) {
	ui.ResetQueueForTest(t)
	testutil.WithColor(t, true)
	_, h := uiTestHost(t, blockingRunner(false))
	ui.SetTurnFooter([]string{"anthropic:claude-opus-5-5", "effort high"})
	frame := func() string { return ui.TurnFrameForTest(120, 20) }
	if strings.Contains(frame(), "/agents") {
		t.Fatalf("no badge without agents:\n%s", frame())
	}
	// The snapshot the turn took stays; the badge comes from the manager at each redraw.
	spawnTest(t, h, "one", "p")
	testutil.WaitFor(t, "a1 running", func() bool { r, _, _ := h.m.Counts(); return r == 1 })
	if !strings.Contains(frame(), "effort high · 1 agent running (/agents)") {
		t.Fatalf("expected the badge in the frame:\n%s", frame())
	}
}

func TestAgentPickerRows(t *testing.T) {
	testutil.WithColor(t, true)
	now := time.Now()
	long := strings.Repeat("r", 100)
	infos := []subagent.Info{
		{ID: "a1", Label: "done one", Mode: "explore", State: subagent.Idle, ReportHead: long, Started: now.Add(-90 * time.Second), Updated: now.Add(-30 * time.Second)},
		{ID: "a2", Label: "fix flaky test", Mode: "general", State: subagent.Running, Activity: "Read", Started: now.Add(-12 * time.Second)},
		{ID: "a3", Label: "asks", Mode: "general", State: subagent.WaitingApproval, Started: now.Add(-5 * time.Second)},
		{ID: "a4", Label: "broke", Mode: "explore", State: subagent.Failed, Err: "boom", Started: now, Updated: now},
		{ID: "a5", Label: "halted\x1b[2J", Mode: "explore", State: subagent.Stopped, Started: now, Updated: now},
	}
	options, ids := agentPickerOptions(infos, now)
	if strings.Join(ids, ",") != ",a2,a3,a1,a4,a5" {
		t.Fatalf("rows in order %q", ids)
	}
	want := []struct{ label, hint, group string }{
		{"main", "the main conversation", ""},
		{"a2  fix flaky test", "▶ running · 12s · Read", "Running"},
		{"a3  asks", "◌ needs approval · 5s · working", "Needs approval"},
		{"a1  done one", "· idle · 1m 0s · " + textfmt.Truncate(long, 60), "Finished"},
		{"a4  broke", "✗ failed · 0s · boom", "Finished"},
		{"a5  halted\\x1b[2J", "■ stopped · 0s", "Finished"},
	}
	for i, w := range want {
		o := options[i]
		if o.Label != w.label || o.Group != w.group || style.StripANSI(o.Hint) != w.hint {
			t.Errorf("row %d: got %q / %q / %q, want %q / %q / %q", i, o.Label, o.Hint, o.Group, w.label, w.hint, w.group)
		}
	}
	if !options[0].Current {
		t.Error("main should be the current row")
	}
}

func TestAgentsTableIsPlainText(t *testing.T) {
	testutil.WithColor(t, false)
	now := time.Now()
	table := renderAgentsTable([]subagent.Info{
		{ID: "a1", Label: "look around", Mode: "explore", State: subagent.Running, Activity: "Read", Started: now.Add(-3 * time.Second)},
		{ID: "a2", Label: "gone", Mode: "general", State: subagent.Idle, ReportHead: "all good", Evicted: true, Started: now, Updated: now},
	}, now)
	if strings.Contains(table, "\x1b") {
		t.Fatalf("plain output has escapes: %q", table)
	}
	for _, want := range []string{"Subagents:", "a1  > running", "3s", "explore", "look around", "Read", "a2  - idle, dismissed", "all good"} {
		if !strings.Contains(table, want) {
			t.Errorf("expected %q in:\n%s", want, table)
		}
	}
	if renderAgentsTable(nil, now) != "No subagents yet; the model starts them with spawn_agent." {
		t.Error("an empty table should say so")
	}
	if label := ui.RenderApprovalLabel("a2", "fix\x1b[2J it"); label != "o a2 - fix\\x1b[2J it wants to run:" {
		t.Fatalf("plain approval label: %q", label)
	}
}

// echoRunner answers each turn with "reply to <prompt>" as an event and a report,
// recording the prompts.
type echoRunner struct {
	mu      sync.Mutex
	prompts []string
	causes  []error
	block   chan struct{}
}

func (r *echoRunner) run(ctx context.Context, a *subagent.Agent, prompt string) (string, error) {
	r.mu.Lock()
	r.prompts = append(r.prompts, prompt)
	block := r.block
	r.mu.Unlock()
	if block != nil && strings.Contains(prompt, "slow") {
		select {
		case <-block:
		case <-ctx.Done():
			r.mu.Lock()
			r.causes = append(r.causes, context.Cause(ctx))
			r.mu.Unlock()
			return "", context.Cause(ctx)
		}
	}
	reply := "reply to " + prompt
	a.Ring().Append(subagent.Event{Kind: subagent.EventText, Text: reply})
	return reply, nil
}

func (r *echoRunner) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.prompts...)
}

func TestStopAndDismissFromTheUser(t *testing.T) {
	testutil.WithColor(t, false)
	var returned atomic.Int32
	cfg, h := uiTestHost(t, countingBlockingRunner(false, &returned))
	spawnTest(t, h, "one", "p")
	spawnTest(t, h, "two", "p")
	testutil.WaitFor(t, "two running", func() bool { r, _, _ := h.m.Counts(); return r == 2 })
	out := captureTerminal(t, func() {
		if err := commandAgents(context.Background(), cfg, []string{"dismiss", "a1"}); err == nil || !strings.Contains(err.Error(), "running") {
			t.Errorf("a running agent cannot be dismissed: %v", err)
		}
		if err := commandAgents(context.Background(), cfg, []string{"stop", "all"}); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "Stopped a1, a2.") {
		t.Fatalf("got %q", out)
	}
	testutil.WaitFor(t, "the turns to return", func() bool { return returned.Load() == 2 })
	// The runners returned, but their goroutines let go of the agents just after; until
	// then an agent cannot be dismissed.
	testutil.WaitFor(t, "the turn goroutines to end", func() bool { return h.m.Active() == 0 })
	out = captureTerminal(t, func() {
		if err := commandAgents(context.Background(), cfg, []string{"dismiss", "finished"}); err != nil {
			t.Error(err)
		}
		if err := commandAgents(context.Background(), cfg, nil); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "Dismissed a1, a2") || !strings.Contains(out, "a1  # stopped, dismissed") {
		t.Fatalf("got %q", out)
	}
	if err := commandAgents(context.Background(), cfg, []string{"a9"}); err == nil || !strings.Contains(err.Error(), "no such agent") {
		t.Fatalf("unknown id: %v", err)
	}
}

func TestAgentsLogReadsHistoryEvenAfterDismissal(t *testing.T) {
	testutil.WithColor(t, false)
	chdirForTest(t, t.TempDir())
	runner := &echoRunner{}
	cfg, h := uiTestHost(t, runner.run)
	a := spawnTest(t, h, "reader", "go")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })
	for _, e := range []history.Entry{
		{Type: "user", Content: "[[x]] read a.txt", ConversationID: a.ConvID},
		{Type: "tool_call", ToolName: "read_file", Arguments: `{"path":"a.txt"}`, ConversationID: a.ConvID},
		{Type: "tool_output", ToolName: "read_file", Content: "A\x1b[2J", Status: "ok", ConversationID: a.ConvID},
		{Type: "assistant", Content: "a.txt says A", ConversationID: a.ConvID},
		{Type: "assistant", Content: "main's own reply", ConversationID: "c-main"},
	} {
		history.Record(e)
	}
	h.m.TakeNotices("")
	if err := h.m.Dismiss("a1"); err != nil {
		t.Fatal(err)
	}
	out := captureTerminal(t, func() {
		if err := commandAgents(context.Background(), cfg, []string{"log", "a1"}); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{"a1 - reader - explore", "> [[x]] read a.txt", "Read(a.txt)", "a.txt says A"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in the log:\n%s", want, out)
		}
	}
	if strings.Contains(out, "main's own reply") || strings.Contains(out, "\x1b[2J") {
		t.Fatalf("the log shows only the agent's entries, escaped:\n%s", out)
	}
	// Picking a dismissed agent shows its log too.
	out = captureTerminal(t, func() {
		if err := commandAgents(context.Background(), cfg, []string{"a1"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "a.txt says A") {
		t.Fatalf("got %q", out)
	}
}
