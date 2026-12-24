package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

func TestShellEscapeRunsAndGoesWithTheNextMessage(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Text("Seen it.").Stop("end_turn", ""),
		testutil.NewSSE("msg_2").Text("Again.").Stop("end_turn", ""),
	)
	cfg := seamConfig(t, fake.Provider(true))
	testutil.WithColor(t, false)
	cfg.interactive = true
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })

	out := testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "!echo shell-said-hi; false"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "shell-said-hi") || !strings.Contains(out, "exit status 1") {
		t.Fatalf("expected the output and the exit status:\n%s", out)
	}
	if fake.RequestCount() != 0 {
		t.Fatal("a ! command must not call the model")
	}
	if part := pendingShellFooterPart(cfg); part != "1 shell result for the next message" {
		t.Fatalf("footer part %q", part)
	}

	if err := handleInput(cfg, "why did it fail?"); err != nil {
		t.Fatal(err)
	}
	first := fake.Request(0).Raw
	if !strings.Contains(first, "shell-said-hi") || !strings.Contains(first, "ran these shell commands") || !strings.Contains(first, "why did it fail?") {
		t.Fatalf("expected the shell output before the prompt: %s", first)
	}
	if err := handleInput(cfg, "and now?"); err != nil {
		t.Fatal(err)
	}
	// The second request replays the first message, note included, but adds no new one.
	if n := strings.Count(fake.Request(1).Raw, "ran these shell commands"); n != 1 || len(cfg.pendingShell) != 0 {
		t.Fatalf("the shell output goes with one message only; found %d notes", n)
	}

	// /output shows the run like a tool call.
	entries, _ := history.Load()
	runs := history.RecentToolRuns(entries)
	if len(runs) == 0 || runs[0].Call.Status != "user" || !strings.Contains(runs[0].Output.Content, "shell-said-hi") {
		t.Fatalf("expected the run in history, got %+v", runs)
	}
}

func TestShellEscapeNeedsATerminalOrAutoApproval(t *testing.T) {
	cfg := seamConfig(t, testutil.NewFakeAnthropic(t).Provider(true))
	if err := handleInput(cfg, "!echo nope"); err == nil || !strings.Contains(err.Error(), "-y") {
		t.Fatalf("expected piped ! to be refused, got %v", err)
	}
	if err := handleInput(cfg, "!"); err == nil {
		t.Fatal("expected an empty command to be refused")
	}
	cfg.approver.autoApprove.Store(true)
	out := testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "!echo allowed"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "allowed") || strings.ContainsAny(out, "\x1b\r") {
		t.Fatalf("got %q", out)
	}
}

func TestOneShotPromptIsNeverAShellCommand(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	cfg := seamConfig(t, fake.Provider(true))
	cfg.oneShot = true
	cfg.approver.autoApprove.Store(true)
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })
	testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "!echo from-a-file"); err != nil {
			t.Fatal(err)
		}
	})
	if fake.RequestCount() != 1 || !strings.Contains(fake.Request(0).Raw, "!echo from-a-file") {
		t.Fatal("expected a -p prompt starting with ! to go to the model")
	}
}

func TestShellEscapeStopsOnCtrlC(t *testing.T) {
	cfg := seamConfig(t, testutil.NewFakeAnthropic(t).Provider(true))
	testutil.WithColor(t, false)
	cfg.interactive = true
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	var err error
	out := testutil.CaptureStdout(t, func() { err = runShellEscape(ctx, cfg, "sleep 30") })
	if !errors.Is(err, context.Canceled) || !strings.Contains(out, "Interrupted") || time.Since(started) > 10*time.Second {
		t.Fatalf("got %v after %s:\n%s", err, time.Since(started), out)
	}
	if len(cfg.pendingShell) != 1 || !strings.Contains(cfg.pendingShell[0], "Stopped by the user") {
		t.Fatalf("got %q", cfg.pendingShell)
	}
}

func TestPromptEditorShowsTheShellHint(t *testing.T) {
	testutil.WithColor(t, true)
	e := &promptEditor{}
	typeKeys(t, e, "!", "l", "s")
	plain := style.StripANSI(e.render("FOOTER", 60))
	if strings.Contains(plain, "FOOTER") || !strings.Contains(plain, "workspace shell") {
		t.Fatalf("expected the shell hint in place of the footer: %q", plain)
	}
	if w := style.VisibleWidth(renderShellHint(30)); w > 29 {
		t.Fatalf("hint is %d wide", w)
	}
}

func TestShellOutputIsNotSentTwiceAfterAStoppedReply(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Text("Cut off").Stop("max_tokens", ""),
		testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""),
	)
	cfg := seamConfig(t, fake.Provider(true))
	testutil.WithColor(t, false)
	cfg.interactive = true
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })
	testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "!echo marker-77"); err != nil {
			t.Fatal(err)
		}
		handleInput(cfg, "first")
		if err := handleInput(cfg, "second"); err != nil {
			t.Fatal(err)
		}
	})
	if n := strings.Count(fake.Request(1).Raw, "ran these shell commands"); n != 1 {
		t.Fatalf("expected the note once, in the replayed first message; found %d", n)
	}
}

func TestShellEscapeRunsOnlyItsFirstLine(t *testing.T) {
	resetQueueForTest(t)
	cfg := seamConfig(t, testutil.NewFakeAnthropic(t).Provider(true))
	testutil.WithColor(t, false)
	cfg.interactive = true
	// A queue put back after Ctrl-C: a shell command, then a message for the model.
	out := testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "!echo first-line\ntouch was_run\n/status"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "first-line") {
		t.Fatalf("got %q", out)
	}
	if _, err := os.Stat("was_run"); err == nil {
		t.Fatal("the line after the command must not run in the shell")
	}
	if text, ok := nextQueuedInput(); !ok || text != "touch was_run" {
		t.Fatalf("expected the message queued for the model, got %q %v", text, ok)
	}
	if text, ok := nextQueuedInput(); !ok || text != "/status" {
		t.Fatalf("expected the command queued on its own, got %q %v", text, ok)
	}
}

func TestTurnFooterKeepsWaitingShellOutputUntilAPromptSendsIt(t *testing.T) {
	cfg := seamConfig(t, testutil.NewFakeAnthropic(t).Provider(true))
	cfg.pendingShell = []string{"output"}
	pending := pendingShellFooterPart(cfg)
	if !slices.Contains(turnFooterParts(cfg, false), pending) || slices.Contains(turnFooterParts(cfg, true), pending) {
		t.Fatalf("got %q and %q", turnFooterParts(cfg, false), turnFooterParts(cfg, true))
	}
	if slices.Contains(turnFooterParts(cfg, false), shortcutsFooterPart) {
		t.Fatal("the shortcuts hint does not belong under a turn")
	}
}
