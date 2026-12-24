package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
	"github.com/azs06/goat/internal/workspace"
)

func TestUndoSkipGivesUpOnAnOperation(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	if err := workspace.WriteFile("a.txt", "1"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := workspace.WriteFile("b.txt", "2"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := commandUndo(context.Background(), &config{}, []string{"skip"}); err != nil {
		t.Fatalf("undo skip: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "b.txt")); err != nil {
		t.Fatalf("expected skip to leave b.txt alone, got %v", err)
	}
	if _, err := workspace.UndoLastChange(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workDir, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected a.txt to be undone after the skip, got %v", err)
	}
	if err := commandUndo(context.Background(), &config{}, []string{"bogus"}); err == nil {
		t.Fatal("expected an unknown undo option to fail")
	}
}

func TestLookupCommandOnlyMatchesWholeLineOrSlashPrefix(t *testing.T) {
	cases := []struct {
		input       string
		wantCommand bool
		wantArgs    []string
		wantErr     bool
	}{
		{input: "undo", wantCommand: true},
		{input: "  Help  ", wantCommand: true},
		{input: "/undo", wantCommand: true},
		{input: "/model extra words", wantCommand: true, wantArgs: []string{"extra", "words"}},
		{input: "undo the refactor in foo.go", wantCommand: false},
		{input: "reset the counter in main.go to 0", wantCommand: false},
		{input: "exit codes are wrong, fix them", wantCommand: false},
		{input: "help me write a test", wantCommand: false},
		{input: "/etc/hosts looks wrong", wantCommand: false},
		{input: "/nosuchcommand", wantErr: true},
		{input: "/tmp is full, clean it up", wantCommand: false},
		{input: "clear", wantCommand: false},
		{input: "/clear", wantCommand: true},
		{input: "/new", wantCommand: true},
		{input: "reset", wantCommand: true},
		{input: "model", wantCommand: false},
		{input: "/model claude-opus-5-5", wantCommand: true, wantArgs: []string{"claude-opus-5-5"}},
		{input: "status", wantCommand: true},
		{input: "status of the build", wantCommand: false},
		{input: "effort was wasted", wantCommand: false},
		{input: "/approve", wantCommand: true},
		{input: "approve", wantCommand: false},
		{input: "/quit", wantCommand: true},
		{input: "quit", wantCommand: true},
		{input: "", wantCommand: false},
	}

	for _, tc := range cases {
		cmd, args, err := lookupCommand(tc.input)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: expected an error", tc.input)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", tc.input, err)
			continue
		}
		if (cmd != nil) != tc.wantCommand {
			t.Errorf("%q: command match = %v, want %v", tc.input, cmd != nil, tc.wantCommand)
		}
		if strings.Join(args, " ") != strings.Join(tc.wantArgs, " ") {
			t.Errorf("%q: args = %q, want %q", tc.input, args, tc.wantArgs)
		}
	}
}

func TestCommandExitReturnsExitRequest(t *testing.T) {
	if err := commandExit(context.Background(), &config{}, nil); !errors.Is(err, errExitRequested) {
		t.Fatalf("expected errExitRequested, got %v", err)
	}
}

func completionNames(items []ui.Completion) []string {
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = strings.TrimPrefix(item.Display, "/")
	}
	return names
}

func TestCommandCompletions(t *testing.T) {
	if got := ui.Completions("/"); len(got) != len(commands) {
		t.Fatalf("\"/\" lists %d commands, want all %d", len(got), len(commands))
	}
	cases := map[string]string{
		"/mo":        "model",
		"/re":        "resume retry reset",
		"/q":         "quit",
		"/Ex":        "exit export",
		"/zzz":       "",
		"hello":      "",
		"/model gpt": "",
		"/help me":   "",
	}
	for text, want := range cases {
		if got := strings.Join(completionNames(ui.Completions(text)), " "); got != want {
			t.Errorf("commandCompletions(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestArgumentCompletions(t *testing.T) {
	testutil.SetCredentials(t, false, true)
	cfg := &config{model: provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, reasoningEffort: provider.EffortHigh, providers: map[string]provider.Provider{}}
	previous := ui.ArgumentCompletions
	ui.ArgumentCompletions = commandArgumentCompletions(cfg)
	t.Cleanup(func() { ui.ArgumentCompletions = previous })

	if got := strings.Join(completionNames(ui.Completions("/effort ")), " "); got != "none minimal low medium high xhigh max" {
		t.Fatalf("effort levels: %q", got)
	}
	if got := strings.Join(completionNames(ui.Completions("/effort m")), " "); got != "minimal medium max" {
		t.Fatalf("filtered levels: %q", got)
	}
	if got := ui.Completions("/model claude-s"); len(got) != 1 || got[0].Display != "claude-sonnet-5-5" {
		t.Fatalf("model completions: %+v", got)
	}
}

func TestModelCompletionsKeepAnEntrysPrefixWhereNeeded(t *testing.T) {
	testutil.RegisterEntries(t, `{"ollama": {"api": "openai", "base_url": "http://localhost:11434/v1", "models": ["gpt-oss:20b", "qwen3-coder"]},
		"lmstudio": {"api": "openai", "base_url": "http://localhost:1234/v1", "models": ["qwen3-coder", "phi-5"]}}`)
	var got []string
	for _, item := range commandArgumentCompletions(&config{})("model", "") {
		got = append(got, item.Text)
	}
	want := []string{"/model gpt-oss:20b", "/model ollama:qwen3-coder", "/model lmstudio:qwen3-coder", "/model phi-5"}
	for _, text := range want {
		if !slices.Contains(got, text) {
			t.Errorf("expected %q in %q", text, got)
		}
	}
	for _, item := range commandArgumentCompletions(&config{})("model", "qwen") {
		if !strings.HasSuffix(item.Text, ":qwen3-coder") {
			t.Errorf("typing the bare name should still find %q", item.Text)
		}
	}
}

func TestSimpleCommands(t *testing.T) {
	cfg := newTestConfig(t, nil)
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
