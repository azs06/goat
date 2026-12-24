package main

import (
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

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
