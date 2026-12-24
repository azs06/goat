package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/tools"
)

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

func TestSystemPromptListsEveryTool(t *testing.T) {
	for _, name := range tools.Names() {
		if !strings.Contains(systemPrompt, "- "+name+":") {
			t.Errorf("system prompt does not list %s", name)
		}
	}
}
