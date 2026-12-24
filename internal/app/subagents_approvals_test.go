package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

// /approve off reaches the subagents, even after goat was started with --yes; it also
// ends the "always" answered to any of them.
func TestApproveOffAsksAgainForSubagents(t *testing.T) {
	testutil.WithColor(t, false)
	cfg := &config{approver: &ui.Approver{}}
	// As --yes or GOAT_AUTO_APPROVE_BASH sets it.
	cfg.approver.AutoApprove.Store(true)
	cfg.approver.SessionAutoApprove.Store(true)
	h := newAgentHost(cfg, subagent.Config{}, false)
	cfg.agents = h
	t.Cleanup(func() { h.m.StopAll(3 * time.Second) })
	a, err := h.m.Spawn(subagent.SpawnOptions{Label: "general", Mode: "general", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	approve := h.childApprover(a)
	if err := approve(context.Background(), "rm -rf build", "."); err != nil {
		t.Fatalf("with auto-approval on the command runs: %v", err)
	}

	captureTerminal(t, func() {
		if err := commandApprove(context.Background(), cfg, []string{"off"}); err != nil {
			t.Fatal(err)
		}
	})
	if err := approve(context.Background(), "rm -rf build", "."); !errors.Is(err, ui.ErrDeclined) {
		t.Fatalf("after /approve off the subagent's command must be asked about: %v", err)
	}

	// "always" answered to the agent ends with /approve off too.
	a.AutoApprove.Store(true)
	captureTerminal(t, func() { _ = commandApprove(context.Background(), cfg, []string{"off"}) })
	if a.AutoApprove.Load() {
		t.Fatal("/approve off should end the agent's always")
	}

	captureTerminal(t, func() { _ = commandApprove(context.Background(), cfg, []string{"on"}) })
	if err := approve(context.Background(), "rm -rf build", "."); err != nil {
		t.Fatalf("/approve on reaches the subagent: %v", err)
	}
}

// An approval waits while the user is typing a message in the attach view: the rest of
// the line would become its answer. Once the line is emptied it is asked.
func TestAttachApprovalWaitsWhileTextIsTyped(t *testing.T) {
	_, cfg, h, a := attachTestSetup(t)
	lines := &scriptedLines{t: t, lines: []string{"y\n"}}
	cfg.input = ui.NewLineReader(lines)
	// Asking resumes the capture, which then reads the script's end.
	ui.CaptureKeysForTest(t, cfg.input)
	answered := make(chan error, 1)
	attachForTest(t, context.Background(), h, cfg, a, func() {
		ui.TypeForTest("now al")
		go func() {
			answered <- h.m.Broker.Request(context.Background(), &subagent.ApprovalRequest{AgentID: a.ID, Label: a.Label, Command: "make test"})
		}()
		time.Sleep(300 * time.Millisecond)
		if lines.reads.Load() != 0 || h.m.Broker.Len() != 1 {
			t.Errorf("the approval was asked while text was typed")
		}
		ui.TypeForTest(strings.Repeat("\x7f", len("now al")))
		select {
		case err := <-answered:
			if err != nil {
				t.Errorf("the approval should be answered once the line is empty: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the approval was not asked once the line was emptied")
		}
		ui.QueueForTest("/back")
	})
}

// An agent's approval is not asked while the user has text typed at the prompt, even
// when another agent finishing made the prompt give way: what the user goes on typing
// would become the answer.
func TestIdleApprovalWaitsWhileTextIsTyped(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[bg]]": {
			testutil.NewSSE("g1").ToolUse("tg1", "run_bash", `{"command":"echo bg > bg.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("g2").Text("bg done").Stop("end_turn", ""),
		},
	})
	cfg, h := agentTestConfig(t, fake, subagent.Config{}, true)
	cfg.input = ui.NewLineReader(&scriptedLines{t: t, lines: []string{"y\n"}})
	if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: "background job", Prompt: "[[bg]] write it", Mode: tools.AgentModeGeneral, Background: true}); err != nil {
		t.Fatal(err)
	}
	a, _ := h.m.Get("a1")
	testutil.WaitFor(t, "the approval request", func() bool { return a.State() == subagent.WaitingApproval })
	cfg.input.Partial = "half a sentence"
	captureTerminal(t, func() { serveIdleApprovals(cfg) })
	if a.State() != subagent.WaitingApproval || cfg.input.Partial != "half a sentence" {
		t.Fatalf("the approval was asked over typed text: %v %q", a.State(), cfg.input.Partial)
	}
}

func TestSubagentApprovalsAreAskedOnMainForEachAgent(t *testing.T) {
	testutil.WithColor(t, false)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[alpha]]": {
			testutil.NewSSE("a1").ToolUse("ta1", "run_bash", `{"command":"echo one > one.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("a2").ToolUse("ta2", "run_bash", `{"command":"echo two > two.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("a3").Text("alpha done").Stop("end_turn", ""),
		},
		"[[beta]]": {
			testutil.NewSSE("b1").ToolUse("tb1", "run_bash", `{"command":"echo three > three.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("b2").ToolUse("tb2", "run_bash", `{"command":"echo four > four.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("b3").Text("beta done").Stop("end_turn", ""),
		},
	})
	cfg, h := agentTestConfig(t, fake, subagent.Config{}, true)
	input := &scriptedLines{t: t, lines: []string{"always\n", "y\n", "n\n"}}
	cfg.input = ui.NewLineReader(input)
	cfg.approver = &ui.Approver{Input: cfg.input, Interactive: true}

	// spawn runs a foreground agent: the spawn itself answers its approvals.
	spawn := func(label, prompt string) string {
		var report string
		out := captureTerminal(t, func() {
			var err error
			report, err = h.Spawn(context.Background(), tools.SpawnRequest{Description: label, Prompt: prompt, Mode: tools.AgentModeGeneral})
			if err != nil {
				t.Error(err)
			}
		})
		if !strings.Contains(out, label+" wants to run:") {
			t.Errorf("expected the approval to name %s:\n%s", label, out)
		}
		return report
	}

	report := spawn("alpha work", "[[alpha]] write two files")
	if !strings.Contains(report, "alpha done") {
		t.Errorf("unexpected report %q", report)
	}
	for _, name := range []string{"one.txt", "two.txt"} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// "always" covered alpha's second command, and only alpha.
	if got := input.reads.Load(); got != 1 {
		t.Fatalf("expected one answer read for alpha, got %d", got)
	}
	alpha, _ := h.m.Get("a1")
	if !alpha.AutoApprove.Load() || cfg.approver.AutoApprove.Load() {
		t.Fatalf("expected always to apply to a1 only (a1 %v, main %v)", alpha.AutoApprove.Load(), cfg.approver.AutoApprove.Load())
	}

	spawn("beta work", "[[beta]] write two more")
	if _, err := os.Stat("three.txt"); err != nil {
		t.Errorf("the approved command did not run: %v", err)
	}
	if _, err := os.Stat("four.txt"); !os.IsNotExist(err) {
		t.Errorf("the declined command ran: %v", err)
	}
	if got := input.reads.Load(); got != 3 {
		t.Errorf("expected three answers read in all, got %d", got)
	}
	declined := toolResultsOf(t, fake.requests("[[beta]]")[2])
	if len(declined) != 1 || !strings.Contains(fmt.Sprint(declined[0]["content"]), "declined") {
		t.Errorf("expected beta's second command declined, got %v", declined)
	}
	beta, _ := h.m.Get("a2")
	if beta.AutoApprove.Load() {
		t.Error("beta inherited alpha's always")
	}
}

func TestSubagentApprovalWaitsForMainBetweenTurns(t *testing.T) {
	testutil.WithColor(t, true)
	fake := newRoutedAnthropic(t, map[string][]string{
		"[[bg]]": {
			testutil.NewSSE("g1").ToolUse("tg1", "run_bash", `{"command":"echo bg > bg.txt"}`).Stop("tool_use", ""),
			testutil.NewSSE("g2").Text("bg done").Stop("end_turn", ""),
		},
	})
	cfg, h := agentTestConfig(t, fake, subagent.Config{}, true)
	cfg.input = ui.NewLineReader(&scriptedLines{t: t, lines: []string{"y\n"}})
	if _, err := h.Spawn(context.Background(), tools.SpawnRequest{Description: "background job", Prompt: "[[bg]] write it", Mode: tools.AgentModeGeneral, Background: true}); err != nil {
		t.Fatal(err)
	}
	a, _ := h.m.Get("a1")
	testutil.WaitFor(t, "the approval request", func() bool { return a.State() == subagent.WaitingApproval })
	if running, waiting, _ := h.m.Counts(); running != 1 || waiting != 1 {
		t.Fatalf("expected one agent waiting for approval, got %d/%d", running, waiting)
	}
	// /clear and the others are refused meanwhile.
	for _, command := range []func(context.Context, *config, []string) error{commandClear, commandTheme, commandLogin} {
		if err := command(context.Background(), cfg, nil); err == nil || !strings.Contains(err.Error(), "stop agents first") {
			t.Errorf("expected a refusal, got %v", err)
		}
	}
	// The wait tool serves it.
	var waited string
	testutil.CaptureStdout(t, func() {
		var err error
		waited, err = h.Wait(context.Background(), []string{"a1"}, true, 5*time.Second)
		if err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(waited, "bg done") {
		t.Fatalf("expected the report, got %q", waited)
	}
	if _, err := os.Stat("bg.txt"); err != nil {
		t.Error(err)
	}
}

func TestEditPromptWaitsForAnEmptyLineBeforeAnApproval(t *testing.T) {
	testutil.WithColor(t, true)
	ui.EditWithoutTerminalForTest(t)
	_, h := uiTestHost(t, blockingRunner(false))
	typed, keys := io.Pipe()
	defer keys.Close()
	input := ui.NewLineReader(typed)
	// A request waits in the broker for the whole test.
	reqCtx, stop := context.WithCancel(context.Background())
	defer stop()
	go h.m.Broker.Request(reqCtx, &subagent.ApprovalRequest{AgentID: "a1", Command: "ls"})
	testutil.WaitFor(t, "the request", func() bool { return h.m.Broker.Len() > 0 })

	// With nothing typed the prompt gives way at once.
	var err error
	testutil.CaptureStdout(t, func() {
		_, _, err = ui.EditPrompt(context.Background(), input, nil, "", 80, nil, h.promptEvents(func() string { return "F" }))
	})
	if !errors.Is(err, ui.ErrEvent) {
		t.Fatalf("got %v", err)
	}
	// With text typed it waits until the line is empty again.
	input.Partial = "keep"
	result := make(chan error, 1)
	go func() {
		var err error
		testutil.CaptureStdout(t, func() {
			_, _, err = ui.EditPrompt(context.Background(), input, nil, "", 80, nil, h.promptEvents(func() string { return "F" }))
		})
		result <- err
	}()
	io.WriteString(keys, "!")
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-result:
		t.Fatalf("gave way with text typed: %v", err)
	default:
	}
	io.WriteString(keys, "\x15") // Ctrl-U empties the line
	if err := <-result; !errors.Is(err, ui.ErrEvent) || input.Partial != "" {
		t.Fatalf("got %v, partial %q", err, input.Partial)
	}
}
