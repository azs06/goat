package main

import (
	"context"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/gitinfo"
	"github.com/azs06/goat/internal/testutil"
)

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
	if gitinfo.ContextText() != "" {
		t.Skip("the temporary directory is inside a git repository")
	}
	if err := commandDiff(context.Background(), &config{}, nil); err == nil {
		t.Fatal("expected an error outside git")
	}
}
