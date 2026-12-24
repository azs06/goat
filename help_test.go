package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

func TestRenderHelpTable(t *testing.T) {
	testutil.WithColor(t, false)
	plain := renderHelpTable()
	testutil.AssertPlain(t, "help", plain)
	for _, want := range []string{"Conversation\n  /clear ", "Start a new conversation", "(also /new, /reset)", "Workspace\n  /plan [on|off]"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain help lacks %q:\n%s", want, plain)
		}
	}

	// Colored help wraps long descriptions under their column, but says the same.
	testutil.WithColor(t, true)
	colored := style.StripANSI(renderHelpTable())
	if strings.Join(strings.Fields(colored), " ") != strings.Join(strings.Fields(plain), " ") {
		t.Errorf("colored help differs from plain once unstyled:\n%s", colored)
	}
	for _, line := range strings.Split(colored, "\n") {
		if style.VisibleWidth(line) >= ui.TerminalWidth() {
			t.Errorf("line too wide: %q", line)
		}
	}
}

func TestRenderToolList(t *testing.T) {
	testutil.WithColor(t, false)
	plain := renderToolList()
	testutil.AssertPlain(t, "tool list", plain)
	for _, spec := range slices.Concat(tools.Specs, tools.AgentSpecs) {
		if !strings.Contains(plain, spec.Name) {
			t.Errorf("plain tool list lacks %s", spec.Name)
		}
	}
	for _, want := range []string{"Read-only", "plan mode allows these", "File changes", "Shell", "blocked in plan mode",
		"read_file (path)\n    Read a file from a relative path in the workspace.\n", "grep_files (path, query)", "run_bash (command)",
		"Subagents", "plan mode applies to every call they make", "spawn_agent (description, prompt)\n    Start a goat subagent on a task and get back its report.\n"} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain tool list lacks %q:\n%s", want, plain)
		}
	}

	if strings.Contains(plain, "Set preview=true") {
		t.Errorf("expected only each description's first sentence:\n%s", plain)
	}

	// Colored, the summaries wrap but every word survives.
	testutil.WithColor(t, true)
	colored := style.StripANSI(renderToolList())
	flat := strings.Join(strings.Fields(colored), " ")
	for _, spec := range slices.Concat(tools.Specs, tools.AgentSpecs) {
		if !strings.Contains(flat, strings.Join(strings.Fields(textfmt.FirstSentence(spec.Description)), " ")) {
			t.Errorf("colored tool list lost %s's summary:\n%s", spec.Name, colored)
		}
	}
	for _, line := range strings.Split(colored, "\n") {
		if style.VisibleWidth(line) >= ui.TerminalWidth() {
			t.Errorf("line too wide: %q", line)
		}
	}
}

func TestToolListShowsRunCode(t *testing.T) {
	testutil.WithColor(t, false)
	if list := renderToolList(); !strings.Contains(list, "Code mode") || !strings.Contains(list, "run_code (code)") {
		t.Errorf("/tools should list run_code under Code mode:\n%s", list)
	}
}
