package main

import (
	"context"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestGitStateAndContext(t *testing.T) {
	testutil.GitRepo(t)
	state, ok := readGitState()
	if !ok || state.branch != "trunk" || len(state.changed) != 2 {
		t.Fatalf("got %+v %v", state, ok)
	}
	if got := state.footerText(); !strings.Contains(got, "trunk") || !strings.Contains(got, "2 changed") {
		t.Fatalf("footer %q", got)
	}
	context := gitContextText()
	if !strings.Contains(context, "branch trunk") || !strings.Contains(context, " M a.go") || !strings.Contains(context, "?? new.txt") {
		t.Fatalf("context %q", context)
	}
}

func TestDiffCommand(t *testing.T) {
	testutil.GitRepo(t)
	out := testutil.CaptureStdout(t, func() {
		if err := commandDiff(context.Background(), &config{}, nil); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "+var X = 1") || !strings.Contains(out, "2 changed files") {
		t.Fatalf("unexpected diff output:\n%s", out)
	}
}

func TestDiffOutsideGit(t *testing.T) {
	chdirForTest(t, t.TempDir())
	if _, ok := readGitState(); ok {
		t.Skip("the temporary directory is inside a git repository")
	}
	if err := commandDiff(context.Background(), &config{}, nil); err == nil {
		t.Fatal("expected an error outside git")
	}
	if gitContextText() != "" {
		t.Fatal("expected no git context outside git")
	}
}
