package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

func seamConfig(t *testing.T, p provider.Provider) *config {
	t.Helper()
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)
	return &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortMedium,
		providers:       map[string]provider.Provider{provider.Anthropic: p},
		approver:        &ui.Approver{},
	}
}

func TestHandleInputRunsPromptsAndCommands(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Text("Hello from the model.").Stop("end_turn", ""),
		testutil.NewSSE("msg_2").Text("Retried.").Stop("end_turn", ""),
	)
	cfg := seamConfig(t, fake.Provider(true))
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })

	out := testutil.CaptureStdout(t, func() {
		if err := handleInput(cfg, "say hello"); err != nil {
			t.Fatal(err)
		}
		if err := handleInput(cfg, "/retry"); err != nil {
			t.Fatal(err)
		}
		if err := handleInput(cfg, "/status"); err != nil {
			t.Fatal(err)
		}
	})
	for _, want := range []string{"Hello from the model.", "Retried.", "Model:", "Cost:", "Session:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(fake.Request(1).Raw, "say hello") {
		t.Error("expected /retry to send the last prompt again")
	}
	if err := handleInput(cfg, "/nosuchcommand"); err == nil {
		t.Error("expected an unknown command to fail")
	}
}

func TestSimpleCommands(t *testing.T) {
	cfg := seamConfig(t, nil)
	history.Record(history.Entry{Type: "user", Content: "x"})
	out := testutil.CaptureStdout(t, func() {
		for _, run := range []func() error{
			func() error { return commandHelp(context.Background(), cfg, nil) },
			func() error { return commandTools(context.Background(), cfg, nil) },
			func() error { return commandHistory(context.Background(), cfg, nil) },
			func() error { return commandApprove(context.Background(), cfg, []string{"on"}) },
			func() error { return commandApprove(context.Background(), cfg, nil) },
			func() error { return commandApprove(context.Background(), cfg, []string{"off"}) },
		} {
			if err := run(); err != nil {
				t.Fatal(err)
			}
		}
	})
	for _, want := range []string{"Conversation", "grep_files", string(filepath.Separator) + "history.jsonl", "without asking"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if cfg.approver.AutoApprove.Load() {
		t.Error("expected /approve off to turn auto-approve off")
	}
	if err := commandApprove(context.Background(), cfg, []string{"maybe"}); err == nil {
		t.Error("expected /approve with a bad value to fail")
	}
}

func TestFooterParts(t *testing.T) {
	cfg := seamConfig(t, nil)
	cfg.approver.AutoApprove.Store(true)
	parts := strings.Join(footerParts(cfg), " | ")
	if !strings.HasPrefix(parts, "anthropic:claude-opus-5-5 | effort medium") || !strings.Contains(parts, "auto-approve on") || !strings.HasSuffix(parts, "? for shortcuts") {
		t.Fatalf("footer %q", parts)
	}
	if strings.Contains(parts, "cached") {
		t.Fatalf("expected no cache hit rate before a conversation, got %q", parts)
	}
	cfg.conversation.conversation.Messages = []json.RawMessage{json.RawMessage(`{}`)}
	history.Record(history.Entry{Type: "assistant", ResponseID: "r1", PromptTokens: 200, CacheReadTokens: 150})
	if parts := strings.Join(footerParts(cfg), " | "); !strings.HasSuffix(parts, "auto-approve on | 75% cached | ? for shortcuts") {
		t.Fatalf("expected the cache hit rate after auto-approve, got %q", parts)
	}
	testutil.WithColor(t, true)
	if footer := style.StripANSI(ui.RenderFooter(footerParts(cfg), 40)); strings.Contains(footer, "…") || style.VisibleWidth(footer) >= 40 {
		t.Fatalf("expected parts dropped to fit, got %q", footer)
	}
}

func TestRunPromptAsksTheApproverBeforeRunBash(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "run_bash", `{"command":"touch ran.txt"}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""),
	)
	cfg := seamConfig(t, fake.Provider(true))
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })

	testutil.CaptureStdout(t, func() {
		if err := runPrompt(context.Background(), cfg, "make a file"); err != nil {
			t.Fatal(err)
		}
	})
	result := testutil.MessagesOf(t, fake.Request(1))[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if result["is_error"] != true || !strings.Contains(fmt.Sprint(result["content"]), "declined") {
		t.Fatalf("expected the non-interactive approver to decline, got %v", result)
	}
	if _, err := os.Stat("ran.txt"); !os.IsNotExist(err) {
		t.Fatalf("the declined command ran: %v", err)
	}
}

func TestModelAndEffortChangesRestateTheBannerRow(t *testing.T) {
	cfg := seamConfig(t, testutil.NewFakeAnthropic(t).Provider(true))
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })

	testutil.WithColor(t, true)
	out := style.StripANSI(testutil.CaptureStdout(t, func() {
		if err := commandEffort(context.Background(), cfg, []string{"high"}); err != nil {
			t.Fatal(err)
		}
	}))
	if !strings.Contains(out, "Effort set to high.") || !strings.Contains(out, "model  anthropic:claude-opus-5-5 · effort high") {
		t.Fatalf("expected the banner's row with the new effort:\n%s", out)
	}

	// /clear starts the new conversation under a banner with the current values.
	out = style.StripANSI(testutil.CaptureStdout(t, func() {
		if err := commandClear(context.Background(), cfg, nil); err != nil {
			t.Fatal(err)
		}
	}))
	if !strings.Contains(out, "✻ Welcome") || !strings.Contains(out, "effort high") {
		t.Fatalf("expected a fresh banner after /clear:\n%s", out)
	}

	// Plain output names the change once and draws no banner.
	testutil.WithColor(t, false)
	out = testutil.CaptureStdout(t, func() {
		if err := commandEffort(context.Background(), cfg, []string{"low"}); err != nil {
			t.Fatal(err)
		}
		if err := commandClear(context.Background(), cfg, nil); err != nil {
			t.Fatal(err)
		}
	})
	if strings.Contains(out, "model  ") || strings.Contains(out, "Welcome") || strings.ContainsAny(out, "\x1b\r") {
		t.Fatalf("plain output changed:\n%q", out)
	}
}
