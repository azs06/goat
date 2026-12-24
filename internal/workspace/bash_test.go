package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunBashCommandUsesRelativeWorkdir(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	subdir := filepath.Join(root, "nested")
	if err := os.Mkdir(subdir, 0755); err != nil {
		t.Fatalf("create subdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subdir, "marker.txt"), nil, 0644); err != nil {
		t.Fatal(err)
	}

	// ls rather than pwd: Git Bash on Windows prints its own spelling of the path.
	output, err := RunBash(context.Background(), "ls", "nested")
	if err != nil {
		t.Fatalf("run bash command: %v", err)
	}

	if !strings.Contains(output, "marker.txt") {
		t.Fatalf("expected the command to run in the resolved workdir, got %q", output)
	}
}

func TestRunBashCommandRejectsEscapingWorkspace(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	_, err := RunBash(context.Background(), "pwd", "../outside")
	if err == nil {
		t.Fatal("expected escaping workdir to fail")
	}

	if !strings.Contains(err.Error(), "path escapes the workspace") {
		t.Fatalf("expected workspace escape error, got %v", err)
	}
}

func TestRunBashCommandIncludesFailureOutput(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	_, err := RunBash(context.Background(), "echo failure >&2; exit 7", ".")
	if err == nil {
		t.Fatal("expected bash command to fail")
	}

	if !strings.Contains(err.Error(), "exit status 7") {
		t.Fatalf("expected exit status in error, got %v", err)
	}

	if !strings.Contains(err.Error(), "failure") {
		t.Fatalf("expected stderr in error, got %v", err)
	}
}
