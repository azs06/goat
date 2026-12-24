//go:build unix

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
)

// TestRunTUIChecksGoatsOwnScreen is the case run_tui was made for: goat starting
// itself in a terminal, typing commands and reading what its interface shows.
func TestRunTUIChecksGoatsOwnScreen(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	config := filepath.Join(workDir, "config")
	command := "GOAT_TEST_MAIN=1 ANTHROPIC_API_KEY=test XDG_CONFIG_HOME=" + textfmt.ShellQuote(config) + " " + textfmt.ShellQuote(os.Args[0]) + " -test.run='^TestMainProcess$'"
	arguments, _ := json.Marshal(map[string]any{
		"command": command,
		"cols":    90,
		"rows":    24,
		"steps": []map[string]any{
			{"wait_for": "Welcome to G.O.A.T"},
			{"keys": "/status<Enter>", "wait_for": "Workspace:", "snapshot": true},
			{"keys": "/exit<Enter>", "wait_for": "Goodbye"},
		},
	})
	var approved string
	out, err := tools.Execute(context.Background(), provider.ToolCall{Name: tools.RunTUI, Arguments: string(arguments)}, tools.Options{
		ApproveBash: func(_ context.Context, command, _ string) error {
			approved = command
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("run_tui output:\n%s", out)
	for _, want := range []string{"(90x24, exited with status 0)", "After step 2:", "Model:     anthropic:", "Workspace:", "Goodbye"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in the screen:\n%s", want, out)
		}
	}
	if !strings.Contains(approved, "# then types: /status<Enter>\n# then types: /exit<Enter>") {
		t.Errorf("the approval should show the keys, got %q", approved)
	}
	// The goat inside kept its history in its own scratch state directory.
	if _, err := os.Stat(testutil.StatePath(t, "history.jsonl")); err == nil {
		t.Error("the goat in the terminal wrote to this goat's state directory")
	}
}
