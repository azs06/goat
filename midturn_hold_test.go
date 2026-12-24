package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
)

// These tests cover what the user does in the mid-turn attach view to an agent whose
// turn ended while main still follows it: main must get that turn's report whatever
// the user does before /back.

// finishKid lets the held kid finish its spawn turn and waits until it is idle with
// report.
func finishKid(t *testing.T, a *subagent.Agent, hold chan struct{}, report string) {
	t.Helper()
	close(hold)
	testutil.WaitFor(t, "the kid's report", func() bool { return a.State() == subagent.Idle && a.Report() == report })
}

// spawnResult is main's tool result for its call callID, from its request n.
func spawnResult(t *testing.T, fake *routedAnthropic, n int) string {
	t.Helper()
	reqs := fake.requests("[[main]]")
	if len(reqs) <= n {
		t.Fatalf("main made %d requests", len(reqs))
	}
	return fmt.Sprint(toolResultsOf(t, reqs[n]))
}

func TestMidTurnDismissKeepsTheFollowedAgentsReport(t *testing.T) {
	cfg, h, fake, holds := midTurnSetup(t, kidScripts(
		testutil.NewSSE("k1").Text("kid secret report").Stop("end_turn", ""),
	), "[[kid]]")

	var err error
	out := captureTerminal(t, func() {
		result, keys, a := attachMidTurn(t, context.Background(), cfg, h, fake)
		finishKid(t, a, holds["[[kid]]"], "kid secret report")
		// The view takes lines in order, so the dismiss has run before /back.
		io.WriteString(keys, "/agents dismiss a1\r/back\r")
		err = <-result
		stopKeyCapture()
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(style.StripANSI(out), "a1 is running, or has messages or a report not yet delivered") {
		t.Errorf("the dismiss should be refused:\n%s", style.StripANSI(out))
	}
	if results := spawnResult(t, fake, 1); !strings.Contains(results, "kid secret report") || strings.Contains(results, "without a report") {
		t.Errorf("main should get the kid's report: %s", results)
	}
	if _, err := h.m.Get("a1"); err != nil {
		t.Fatalf("the followed agent was dismissed before main took its report: %v", err)
	}
	// Once main has the report, the agent can go.
	if err := h.m.Dismiss("a1"); err != nil {
		t.Errorf("the agent should be dismissable once main has its report: %v", err)
	}
}

func TestMidTurnDismissFinishedKeepsAGroupMembersReport(t *testing.T) {
	cfg, h, fake, holds := midTurnSetup(t, map[string][]string{
		"[[main]]": {
			testutil.NewSSE("m1").
				ToolUse("tm1", tools.SpawnAgent, `{"description":"one","prompt":"[[c1]] look"}`).
				ToolUse("tm2", tools.SpawnAgent, `{"description":"two","prompt":"[[c2]] look"}`).
				Stop("tool_use", ""),
			testutil.NewSSE("m2").Text("Main done.").Stop("end_turn", ""),
		},
		"[[c1]]": {testutil.NewSSE("c1").Text("report one").Stop("end_turn", "")},
		"[[c2]]": {testutil.NewSSE("c2").Text("report two").Stop("end_turn", "")},
	}, "[[c1]]", "[[c2]]")

	var err error
	out := captureTerminal(t, func() {
		input, keys := keyPipe(t)
		cfg.input = input
		startKeyCapture(context.Background(), input)
		t.Cleanup(stopKeyCapture)
		result := runPromptAsync(context.Background(), cfg, "[[main]] ask both")
		testutil.WaitFor(t, "both requests", func() bool {
			return len(fake.requests("[[c1]]")) == 1 && len(fake.requests("[[c2]]")) == 1
		})
		a2 := agentByID(t, h, "a2")
		// Main pauses in the attach view to a1 while a2 finishes.
		turnQueue.mu.Lock()
		turnQueue.items = append(turnQueue.items, "/agents a1")
		turnQueue.mu.Unlock()
		nudgeLineQueued()
		testutil.WaitFor(t, "the attach view", func() bool { return h.m.Attached() == "a1" })
		close(holds["[[c2]]"])
		testutil.WaitFor(t, "a2's report", func() bool { return a2.State() == subagent.Idle && a2.Report() == "report two" })
		io.WriteString(keys, "/agents dismiss finished\r/back\r")
		testutil.WaitFor(t, "the attach view to close", func() bool { return h.m.Attached() == "" })
		close(holds["[[c1]]"])
		err = <-result
		stopKeyCapture()
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(style.StripANSI(out), "No finished subagent to dismiss.") {
		t.Errorf("nothing should be dismissed:\n%s", style.StripANSI(out))
	}
	results := spawnResult(t, fake, 1)
	if !strings.Contains(results, "report one") || !strings.Contains(results, "report two") || strings.Contains(results, "without a report") {
		t.Errorf("main should get both reports: %s", results)
	}
	if _, err := h.m.Get("a2"); err != nil {
		t.Fatalf("a2 was dismissed before main took its report: %v", err)
	}
	if ids := h.m.DismissFinished(); len(ids) != 2 {
		t.Errorf("both agents should be dismissable once main has their reports: %v", ids)
	}
}

// A message to a followed agent whose turn has ended starts the user's turn at once;
// main still gets the report of the turn it followed.
func TestMidTurnMessageToAFinishedFollowedAgentKeepsMainsReport(t *testing.T) {
	cfg, h, fake, holds := midTurnSetup(t, kidScripts(
		testutil.NewSSE("k1").Text("kid report").Stop("end_turn", ""),
		testutil.NewSSE("k2").Text("chit chat answer").Stop("end_turn", ""),
	), "[[kid]]")

	var err error
	var a *subagent.Agent
	out := captureTerminal(t, func() {
		var result <-chan error
		var keys *io.PipeWriter
		result, keys, a = attachMidTurn(t, context.Background(), cfg, h, fake)
		finishKid(t, a, holds["[[kid]]"], "kid report")
		io.WriteString(keys, "what did you mean?\r")
		testutil.WaitFor(t, "the user's turn", func() bool { return a.State() == subagent.Idle && a.Report() == "chit chat answer" })
		if n := len(fake.requests("[[main]]")); n != 1 {
			t.Errorf("main's turn should wait while the user is attached: %d requests", n)
		}
		io.WriteString(keys, "/back\r")
		err = <-result
		stopKeyCapture()
	})
	if err != nil {
		t.Fatal(err)
	}
	plain := style.StripANSI(out)
	if strings.Count(plain, "chit chat answer") != 1 {
		t.Errorf("the reply shows once, in the attach view, not in main's follow:\n%s", plain)
	}
	results := spawnResult(t, fake, 1)
	if !strings.Contains(results, "kid report") || strings.Contains(results, "chit chat answer") {
		t.Errorf("main should get the spawn's report, not the user's chat: %s", results)
	}
	if kid := fake.requests("[[kid]]"); len(kid) != 2 || !strings.Contains(kid[1].Raw, "what did you mean?") {
		t.Errorf("the message should reach the kid")
	}
	if n := h.m.NoticeCount(); n != 0 {
		t.Errorf("the user's turn is not reported to the model: %d notices", n)
	}
}

func TestMidTurnStopOfAFinishedFollowedAgentKeepsItsReport(t *testing.T) {
	cfg, h, fake, holds := midTurnSetup(t, kidScripts(
		testutil.NewSSE("k1").Text("kid report").Stop("end_turn", ""),
	), "[[kid]]")

	var err error
	captureTerminal(t, func() {
		result, keys, a := attachMidTurn(t, context.Background(), cfg, h, fake)
		finishKid(t, a, holds["[[kid]]"], "kid report")
		io.WriteString(keys, "/agents stop a1\r")
		testutil.WaitFor(t, "the stop", func() bool { return a.State() == subagent.Stopped })
		io.WriteString(keys, "/back\r")
		err = <-result
		stopKeyCapture()
	})
	if err != nil {
		t.Fatal(err)
	}
	if results := spawnResult(t, fake, 1); !strings.Contains(results, "kid report") || strings.Contains(results, "stopped") {
		t.Errorf("main should get the finished turn's report: %s", results)
	}
}

// Turns the user starts on finished members of a group hold slots the group's waiting
// member needs: it waits for one to free instead of failing with the limit error.
func TestGroupMemberWaitsForSlotsTheUsersTurnsHold(t *testing.T) {
	cfg, h, fake, holds := midTurnSetupWith(t, subagent.Config{MaxRunning: 2}, map[string][]string{
		"[[main]]": {
			testutil.NewSSE("m1").
				ToolUse("tm1", tools.SpawnAgent, `{"description":"one","prompt":"[[c1]] look"}`).
				ToolUse("tm2", tools.SpawnAgent, `{"description":"two","prompt":"[[c2]] look"}`).
				ToolUse("tm3", tools.SpawnAgent, `{"description":"three","prompt":"[[c3]] look"}`).
				Stop("tool_use", ""),
			testutil.NewSSE("m2").Text("Main done.").Stop("end_turn", ""),
		},
		"[[c1]]": {testutil.NewSSE("c1").Text("report one").Stop("end_turn", ""), blockStream},
		"[[c2]]": {testutil.NewSSE("c2").Text("report two").Stop("end_turn", ""), blockStream},
		"[[c3]]": {testutil.NewSSE("c3").Text("report three").Stop("end_turn", "")},
	}, "[[c1]]", "[[c2]]")
	if got := h.m.Config().MaxRunning; got != 2 {
		t.Fatalf("running limit %d", got)
	}

	var err error
	captureTerminal(t, func() {
		input, keys := keyPipe(t)
		cfg.input = input
		startKeyCapture(context.Background(), input)
		t.Cleanup(stopKeyCapture)
		result := runPromptAsync(context.Background(), cfg, "[[main]] ask three")
		testutil.WaitFor(t, "two requests", func() bool {
			return len(fake.requests("[[c1]]")) == 1 && len(fake.requests("[[c2]]")) == 1
		})
		turnQueue.mu.Lock()
		turnQueue.items = append(turnQueue.items, "/agents a1")
		turnQueue.mu.Unlock()
		nudgeLineQueued()
		testutil.WaitFor(t, "the attach view", func() bool { return h.m.Attached() == "a1" })
		a1, a2 := agentByID(t, h, "a1"), agentByID(t, h, "a2")
		finishKid(t, a1, holds["[[c1]]"], "report one")
		finishKid(t, a2, holds["[[c2]]"], "report two")
		io.WriteString(keys, "hi one\r")
		testutil.WaitFor(t, "a1's chat", func() bool { return fake.started.Load() == 1 })
		io.WriteString(keys, "/agents a2\r")
		testutil.WaitFor(t, "the switch", func() bool { return h.m.Attached() == "a2" })
		io.WriteString(keys, "hi two\r")
		testutil.WaitFor(t, "both chats", func() bool { return fake.started.Load() == 2 })
		io.WriteString(keys, "/back\r")
		testutil.WaitFor(t, "the attach view to close", func() bool { return h.m.Attached() == "" })
		// Main waits for a slot; it does not end its turn with the limit error.
		time.Sleep(300 * time.Millisecond)
		if n := len(fake.requests("[[main]]")); n != 1 {
			t.Errorf("main went on without the third agent: %d requests", n)
		}
		io.WriteString(keys, "/agents stop a1\r")
		err = <-result
		stopKeyCapture()
	})
	if err != nil {
		t.Fatal(err)
	}
	if results := spawnResult(t, fake, 1); !strings.Contains(results, "report three") {
		t.Errorf("the third agent should run once a slot freed: %s", results)
	}
}
