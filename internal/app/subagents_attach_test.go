package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

// attachForTest opens the attach view of a with key capture on, runs during while it
// is open, and returns once it closes.
func attachForTest(t *testing.T, ctx context.Context, h *agentHost, cfg *config, a *subagent.Agent, during func()) {
	t.Helper()
	done := make(chan error, 1)
	captureTerminal(t, func() {
		go func() { done <- h.attach(ctx, cfg, a) }()
		testutil.WaitFor(t, "the attach view", func() bool { return ui.QueueHintForTest() != "" })
		during()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

// A line half typed for main when the attach view opens (Ctrl-G) is set aside: what is
// typed in the view goes to the agent alone, and the draft comes back for main.
func TestAttachSetsAsideTheDraftForMain(t *testing.T) {
	runner, cfg, h, a := attachTestSetup(t)
	ui.SetDraftForTest("draft for main")
	attachForTest(t, context.Background(), h, cfg, a, func() {
		if text := ui.DraftForTest(); text != "" {
			t.Errorf("the attach view's input holds main's draft: %q", text)
		}
		ui.QueueForTest("hello")
		testutil.WaitFor(t, "the message", func() bool { return len(runner.seen()) == 2 })
		ui.QueueForTest("/back")
	})
	if seen := runner.seen(); len(seen) != 2 || seen[1] != "hello" {
		t.Fatalf("the agent should get only what was typed in the view: %q", seen)
	}
	if text := ui.DraftForTest(); text != "draft for main" {
		t.Fatalf("the draft should come back for main: %q", text)
	}
}

// Ctrl-C out of the attach view sends nothing: lines queued for main wait in the
// prompt, as after any other Ctrl-C.
func TestCtrlCOutOfAttachKeepsMainsLinesInThePrompt(t *testing.T) {
	runner, cfg, h, a := attachTestSetup(t)
	ui.Enqueue("deploy it")
	ctx, cancel := context.WithCancel(context.Background())
	attachForTest(t, ctx, h, cfg, a, cancel)
	if len(runner.seen()) != 1 {
		t.Fatalf("a line meant for main went to the agent: %q", runner.seen())
	}
	if text, ok := ui.NextQueuedInput(); ok {
		t.Fatalf("Ctrl-C should not leave the line queued to send: %q", text)
	}
	if text := ui.DraftForTest(); text != "deploy it" {
		t.Fatalf("the line should wait in the input: %q", text)
	}
}

// Lines queued for main before the attach view opened stay main's.
func TestAttachLeavesLinesQueuedForMain(t *testing.T) {
	testutil.WithColor(t, true)
	ui.ResetQueueForTest(t)
	ui.CaptureKeysForTest(t, nil)
	runner := &echoRunner{}
	cfg, h := uiTestHost(t, runner.run)
	a := spawnTest(t, h, "helper", "first")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })

	ui.Enqueue("now fix the test")
	done := make(chan error, 1)
	captureTerminal(t, func() {
		go func() { done <- h.attach(context.Background(), cfg, a) }()
		testutil.WaitFor(t, "the attach view", func() bool { return len(ui.QueuedForTest()) == 0 })
		time.Sleep(20 * time.Millisecond)
		ui.QueueForTest("/back")
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	if seen := runner.seen(); len(seen) != 1 {
		t.Fatalf("a line meant for main went to the agent: %q", seen)
	}
	if text, ok := ui.NextQueuedInput(); !ok || text != "now fix the test" {
		t.Fatalf("the line should still go to main: %q %v", text, ok)
	}
}

func attachTestSetup(t *testing.T) (*echoRunner, *config, *agentHost, *subagent.Agent) {
	testutil.WithColor(t, true)
	ui.ResetQueueForTest(t)
	ui.CaptureKeysForTest(t, nil)
	runner := &echoRunner{}
	cfg, h := uiTestHost(t, runner.run)
	a := spawnTest(t, h, "helper", "first")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })
	return runner, cfg, h, a
}

func TestAttachRoutesWhatIsTyped(t *testing.T) {
	testutil.WithColor(t, false)
	runner := &echoRunner{block: make(chan struct{})}
	cfg, h := uiTestHost(t, runner.run)
	a := spawnTest(t, h, "helper", "first")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })
	b := spawnTest(t, h, "other", "first")
	testutil.WaitFor(t, "a2 idle", func() bool { return b.State() == subagent.Idle })
	ctx := context.Background()

	var action attachAction
	var target string
	out := captureTerminal(t, func() {
		// Text starts a new turn of an idle agent, shown as the user's message.
		action, _ = h.attachLine(ctx, cfg, a, "  hello there ")
		testutil.WaitFor(t, "the reply", func() bool { return a.State() == subagent.Idle && a.Report() == "reply to hello there" })
	})
	if action != attachStay || strings.Join(runner.seen(), "|") != "first|first|hello there" {
		t.Fatalf("text should go to the agent: %v %q", action, runner.seen())
	}
	events := a.Ring().Since(0)
	if len(events) < 2 || events[len(events)-2].Kind != subagent.EventUser || events[len(events)-2].Text != "hello there" {
		t.Fatalf("the message should be echoed before the reply: %+v", events)
	}
	if out != "" {
		t.Errorf("sending prints nothing more: %q", out)
	}

	out = captureTerminal(t, func() {
		for _, line := range []string{"/clear", "/model x", "!ls", "/theme"} {
			if action, _ := h.attachLine(ctx, cfg, a, line); action != attachStay {
				t.Errorf("%s: %v", line, action)
			}
		}
	})
	if strings.Count(out, "commands act on the main conversation; /back first") != 4 {
		t.Fatalf("main's commands are refused here:\n%s", out)
	}
	if len(runner.seen()) != 3 {
		t.Fatalf("refused commands must not reach the agent: %q", runner.seen())
	}

	out = captureTerminal(t, func() {
		action, _ = h.attachLine(ctx, cfg, a, "/help")
	})
	if action != attachStay || !strings.Contains(out, "/agents") {
		t.Fatalf("/help runs: %v\n%s", action, out)
	}
	out = captureTerminal(t, func() {
		action, _ = h.attachLine(ctx, cfg, a, "/agents")
	})
	if !strings.Contains(out, "Subagents:") || !strings.Contains(out, "a2") {
		t.Fatalf("/agents lists them:\n%s", out)
	}
	captureTerminal(t, func() { action, target = h.attachLine(ctx, cfg, a, "/agents a2") })
	if action != attachSwitch || target != "a2" {
		t.Fatalf("/agents a2 switches: %v %q", action, target)
	}
	if action, _ := h.attachLine(ctx, cfg, a, "/BACK"); action != attachBack {
		t.Fatalf("/back returns: %v", action)
	}

	// /stop interrupts a running turn; the agent keeps its conversation.
	captureTerminal(t, func() {
		h.attachLine(ctx, cfg, a, "slow one")
		testutil.WaitFor(t, "a1 running", func() bool { return a.State().Busy() })
		// A message to a running agent waits in its inbox; it shows when a turn takes it.
		h.attachLine(ctx, cfg, a, "and more")
		h.attachLine(ctx, cfg, a, "/stop")
		// The interrupted turn ends; the message in the inbox then starts the next.
		testutil.WaitFor(t, "the next turn", func() bool { return a.Report() == "reply to and more" && a.State() == subagent.Idle })
	})
	runner.mu.Lock()
	causes := runner.causes
	runner.mu.Unlock()
	if len(causes) != 1 || !errors.Is(causes[0], subagent.ErrUserInterrupt) {
		t.Fatalf("/stop should interrupt the turn: %v", causes)
	}
	// The message waited in the inbox, so it shows once, as the turn that took it
	// started.
	echoes := 0
	for _, e := range a.Ring().Since(0) {
		if e.Kind == subagent.EventUser && e.Text == "and more" {
			echoes++
		}
	}
	if echoes != 1 {
		t.Fatalf("a message should show once, got %d", echoes)
	}
}

func TestPlainAttachAsksForMessagesAndShowsTheReply(t *testing.T) {
	testutil.WithColor(t, false)
	runner := &echoRunner{}
	cfg, h := uiTestHost(t, runner.run)
	a := spawnTest(t, h, "helper", "first")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })
	cfg.input = ui.NewLineReader(strings.NewReader("ping\n/clear\n\n"))
	out := captureTerminal(t, func() {
		if err := commandAgents(context.Background(), cfg, []string{"a1"}); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "\x1b") {
		t.Fatalf("plain output has escapes: %q", out)
	}
	for _, want := range []string{"-- a1 - helper - explore --", "reply to first", "message for a1 (empty returns): ", "> ping", "reply to ping", "commands act on the main conversation"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in:\n%s", want, out)
		}
	}
}

// In plain mode nothing may run in the background, so Ctrl-C in the attach view
// interrupts the turn the user started there.
func TestPlainAttachCtrlCInterruptsTheTurn(t *testing.T) {
	testutil.WithColor(t, false)
	runner := &echoRunner{block: make(chan struct{})}
	cfg, h := uiTestHost(t, runner.run)
	a := spawnTest(t, h, "helper", "first")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })
	cfg.input = ui.NewLineReader(strings.NewReader("slow go\n"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	captureTerminal(t, func() {
		go func() { done <- commandAgents(ctx, cfg, []string{"a1"}) }()
		testutil.WaitFor(t, "the user's turn", func() bool { return len(runner.seen()) == 2 && a.State().Busy() })
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("the attach view did not return on Ctrl-C")
		}
	})
	if a.State().Busy() {
		t.Fatal("the attach view should return once the interrupted turn ended")
	}
	runner.mu.Lock()
	causes := append([]error(nil), runner.causes...)
	runner.mu.Unlock()
	if len(causes) != 1 || !errors.Is(causes[0], subagent.ErrUserInterrupt) {
		t.Fatalf("the turn should end on the user's interrupt: %v", causes)
	}
}

func TestReplayShowsTheLatestEventsUnderACount(t *testing.T) {
	testutil.WithColor(t, false)
	_, h := uiTestHost(t, (&echoRunner{}).run)
	a := spawnTest(t, h, "chatty", "go")
	testutil.WaitFor(t, "a1 idle", func() bool { return a.State() == subagent.Idle })
	for i := range 70 {
		a.Ring().Append(subagent.Event{Kind: subagent.EventNotice, Text: "event " + string(rune('a'+i%26))})
	}
	text, cursor := replayAgent(a, "what")
	if !strings.Contains(text, "... 11 earlier events (/agents log a1)") || strings.Count(text, "event ") != 60 {
		t.Fatalf("got:\n%s", text)
	}
	if events := a.Ring().Since(0); cursor != events[len(events)-1].Seq {
		t.Fatalf("cursor %d", cursor)
	}
}
