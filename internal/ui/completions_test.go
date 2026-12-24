package ui

import (
	"os"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestPathCompletion(t *testing.T) {
	workDir := t.TempDir()
	testutil.Chdir(t, workDir)
	for _, dir := range []string{"internal/provider", "internal/style", ".goat"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"main.go", "main_test.go", "readme.md", ".hidden"} {
		os.WriteFile(file, nil, 0o644)
	}

	e := &promptEditor{}
	typeKeys(t, e, "l", "o", "o", "k", " ", "a", "t", " ", "r", "\t")
	if string(e.buf) != "look at readme.md" {
		t.Fatalf("single match: %q", string(e.buf))
	}

	e = &promptEditor{}
	typeKeys(t, e, "m", "\t")
	if string(e.buf) != "main" {
		t.Fatalf("expected the shared start completed, got %q", string(e.buf))
	}
	typeKeys(t, e, "\t")
	items := e.completions()
	if len(items) != 2 || items[0].Display != "main.go" || items[1].Display != "main_test.go" {
		t.Fatalf("expected a menu of both files, got %+v", items)
	}
	if done, _ := typeKeys(t, e, "\x1b[B", "\r"); done || string(e.buf) != "main_test.go" {
		t.Fatalf("Enter in the path menu should take the path, got %q done=%v", string(e.buf), done)
	}

	e = &promptEditor{}
	typeKeys(t, e, "@", "i", "n", "\t", "p", "\t")
	if string(e.buf) != "@internal/provider/" {
		t.Fatalf("@ mention and directories: %q", string(e.buf))
	}

	if matches, _ := pathCompletions([]rune("."), 1); strings.Contains(strings.Join(matches, " "), ".goat") || len(matches) != 1 {
		t.Fatalf("expected hidden files but never .goat, got %v", matches)
	}
	if matches, _ := pathCompletions([]rune("../"), 3); matches != nil {
		t.Fatalf("expected nothing outside the workspace, got %v", matches)
	}
}

func TestPromptEditorCompletesArguments(t *testing.T) {
	testutil.Set(t, &ArgumentCompletions, func(command, partial string) []Completion {
		var levels []Completion
		for _, level := range []string{"low", "medium", "high"} {
			if command == "effort" && strings.HasPrefix(level, partial) {
				levels = append(levels, Completion{Display: level, Text: "/effort " + level, Argument: true})
			}
		}
		return levels
	})
	// Enter on a highlighted value runs the command with it; with nothing typed after
	// the space it runs the bare command, which opens the picker.
	e := &promptEditor{}
	if done, _ := typeKeys(t, e, "/", "e", "f", "f", "o", "r", "t", " ", "h", "\x1b[B", "\r"); !done || string(e.buf) != "/effort high" {
		t.Fatalf("got %q", string(e.buf))
	}
	e = &promptEditor{}
	if done, _ := typeKeys(t, e, "/", "e", "f", "f", "o", "r", "t", " ", "\r"); !done || string(e.buf) != "/effort" {
		t.Fatalf("got %q", string(e.buf))
	}
	e = &promptEditor{}
	if _, _ = typeKeys(t, e, "/", "e", "f", "f", "o", "r", "t", " ", "l", "\t"); string(e.buf) != "/effort low" {
		t.Fatalf("Tab gave %q", string(e.buf))
	}
}
