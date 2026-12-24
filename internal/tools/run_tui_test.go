//go:build unix

package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
)

func TestRunTUIIsBlockedInPlanModeAndAsksFirst(t *testing.T) {
	t.Chdir(t.TempDir())
	call := provider.ToolCall{Name: RunTUI, Arguments: `{"command":"echo hi"}`}
	if _, err := Execute(context.Background(), call, Options{PlanMode: true}); err != ErrPlanMode {
		t.Fatalf("expected plan mode to refuse run_tui, got %v", err)
	}
	errDeclined := errors.New("declined")
	declined := Options{ApproveBash: func(context.Context, string, string) error { return errDeclined }}
	if _, err := Execute(context.Background(), call, declined); err != errDeclined {
		t.Fatalf("expected the decline, got %v", err)
	}
	// A bad step is refused before the user is asked.
	asked := false
	ask := Options{ApproveBash: func(context.Context, string, string) error { asked = true; return nil }}
	bad := provider.ToolCall{Name: RunTUI, Arguments: `{"command":"cat","steps":[{"keys":"<Entr>"}]}`}
	if _, err := Execute(context.Background(), bad, ask); err == nil || asked {
		t.Fatalf("expected the unknown key to be refused unasked, got %v (asked %v)", err, asked)
	}
	typo := provider.ToolCall{Name: RunTUI, Arguments: `{"command":"cat","steps":[{"text":"hi"}]}`}
	if _, err := Execute(context.Background(), typo, ask); err == nil || !strings.Contains(err.Error(), `unknown field "text"`) || asked {
		t.Fatalf("expected a misspelled step field to be refused, got %v", err)
	}
}
