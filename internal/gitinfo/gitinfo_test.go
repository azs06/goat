package gitinfo

import (
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestMain(m *testing.M) { testutil.Main(m) }

func TestGitStateAndContext(t *testing.T) {
	testutil.GitRepo(t)
	state, ok := Read()
	if !ok || state.Branch != "trunk" || len(state.Changed) != 2 {
		t.Fatalf("got %+v %v", state, ok)
	}
	if got := state.FooterText(); !strings.Contains(got, "trunk") || !strings.Contains(got, "2 changed") {
		t.Fatalf("footer %q", got)
	}
	context := ContextText()
	if !strings.Contains(context, "branch trunk") || !strings.Contains(context, " M a.go") || !strings.Contains(context, "?? new.txt") {
		t.Fatalf("context %q", context)
	}

	testutil.Chdir(t, t.TempDir())
	if _, ok := Read(); ok {
		t.Skip("the temporary directory is inside a git repository")
	}
	if ContextText() != "" {
		t.Fatal("expected no git context outside git")
	}
}
