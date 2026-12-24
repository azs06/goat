package main

import (
	"context"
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
