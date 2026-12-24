package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/tools"
)

func TestChangesWorkspace(t *testing.T) {
	for _, test := range []struct {
		call provider.ToolCall
		want bool
	}{
		{provider.ToolCall{Name: "read_file", Arguments: `{"path": "a"}`}, false},
		{provider.ToolCall{Name: "grep_files", Arguments: `{}`}, false},
		{provider.ToolCall{Name: "edit_file", Arguments: `{"path": "a", "preview": true}`}, false},
		{provider.ToolCall{Name: "edit_file", Arguments: `{"path": "a"}`}, true},
		{provider.ToolCall{Name: "run_bash", Arguments: `{"command": "ls"}`}, true},
		{provider.ToolCall{Name: "run_code", Arguments: `{"code": "1"}`}, true},
		{provider.ToolCall{Name: "run_bash", Arguments: `{"command": "rm a", "preview": true}`}, true},
		{provider.ToolCall{Name: "run_code", Arguments: `{"code": "1", "preview": true}`}, true},
		{provider.ToolCall{Name: "run_tui", Arguments: `{"command": "vim a", "preview": true}`}, true},
		{provider.ToolCall{Name: "write_file", Arguments: `not json`}, true},
	} {
		if got := changesWorkspace(test.call, nil); got != test.want {
			t.Errorf("%s %s: got %v", test.call.Name, test.call.Arguments, got)
		}
	}
}

func TestChangesWorkspaceForSubagentTools(t *testing.T) {
	modes := map[string]string{"a1": tools.AgentModeExplore, "a2": tools.AgentModeGeneral}
	modeOf := func(id string) (string, bool) { mode, ok := modes[id]; return mode, ok }
	for _, test := range []struct {
		name, args string
		want       bool
	}{
		{tools.SpawnAgent, `{"prompt":"x"}`, false},
		{tools.SpawnAgent, `{"prompt":"x","mode":"explore"}`, false},
		{tools.SpawnAgent, `{"prompt":"x","mode":"general"}`, true},
		{tools.SendMessage, `{"agent":"a1","message":"x"}`, false},
		{tools.SendMessage, `{"agent":"a2","message":"x"}`, true},
		{tools.SendMessage, `{"agent":"a9","message":"x"}`, false},
		{tools.StopAgent, `{"agent":"a2"}`, false},
		{tools.AgentStatus, `{}`, false},
		{tools.WaitAgents, `{}`, false},
	} {
		if got := changesWorkspace(provider.ToolCall{Name: test.name, Arguments: test.args}, modeOf); got != test.want {
			t.Errorf("%s %s: got %v, want %v", test.name, test.args, got, test.want)
		}
	}
}

func TestVerifyFailureGoesBackToTheModel(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{failures: 1}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: append(testutil.WriteAndEnd("one"), testutil.WriteAndEnd("two")...)}
	captureActivity(t, func() {
		if _, err := RunTurn(context.Background(), fake, "write it", State{}, Options{Verify: verify.check}); err != nil {
			t.Fatal(err)
		}
	})
	if verify.runs != 2 || len(fake.Requests) != 4 {
		t.Fatalf("expected a failed and a passing run over 4 requests, got %d runs, %d requests", verify.runs, len(fake.Requests))
	}
	// The failure goes as the next user message, after the model's finished reply.
	failed := fake.Requests[2]
	if failed.UserText != "verify failed: run 1" || len(failed.ToolResults) != 0 {
		t.Fatalf("expected the failure as a user message, got %q with %d results", failed.UserText, len(failed.ToolResults))
	}
}

func TestVerifyGivesUpAfterTheLastRun(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{failures: 10}
	var responses []*provider.Response
	for _, id := range []string{"a", "b", "c", "d"} {
		responses = append(responses, testutil.WriteAndEnd(id)...)
	}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: responses}
	captureActivity(t, func() {
		_, err := RunTurn(context.Background(), fake, "write it", State{}, Options{Verify: verify.check})
		if !errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "after 3 runs") {
			t.Fatalf("expected verification to give up, got %v", err)
		}
	})
	if verify.runs != MaxVerifyRuns {
		t.Fatalf("expected %d runs, got %d", MaxVerifyRuns, verify.runs)
	}
}

func TestVerifyInterruptionEndsTheTurn(t *testing.T) {
	chdirForTest(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	interrupted := func(context.Context) (string, error) {
		cancel()
		return "", context.Canceled
	}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: testutil.WriteAndEnd("a")}
	captureActivity(t, func() {
		if _, err := RunTurn(ctx, fake, "write it", State{}, Options{Verify: interrupted}); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestVerifyRunsOnlyAfterAChange(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: []*provider.Response{
		{ID: "read", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read_dir", Arguments: `{"path": "."}`}}},
		{ID: "preview", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c2", Name: "write_file", Arguments: `{"path": "a.txt", "content": "x", "preview": true}`}}},
		{ID: "done", Stop: provider.StopEndTurn, Text: "nothing changed"},
	}}
	captureActivity(t, func() {
		if _, err := RunTurn(context.Background(), fake, "look", State{}, Options{Verify: verify.check}); err != nil {
			t.Fatal(err)
		}
	})
	if verify.runs != 0 {
		t.Fatalf("reads and previews change nothing, yet verify ran %d times", verify.runs)
	}
}

func TestVerifyStopsWhenTheModelGivesUp(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{failures: 10}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: append(testutil.WriteAndEnd("a"),
		&provider.Response{ID: "explain", Stop: provider.StopEndTurn, Text: "That failure is not mine to fix."})}
	captureActivity(t, func() {
		_, err := RunTurn(context.Background(), fake, "write it", State{}, Options{Verify: verify.check})
		if !errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "without changing anything") {
			t.Fatalf("expected the turn to stop, got %v", err)
		}
	})
	if verify.runs != 1 {
		t.Fatalf("an unchanged workspace should not be checked again, got %d runs", verify.runs)
	}
}

// fakeVerify records its runs and fails the first failures of them.
type fakeVerify struct {
	runs     int
	failures int
}

func (f *fakeVerify) check(ctx context.Context) (string, error) {
	f.runs++
	if f.runs <= f.failures {
		return "verify failed: run " + string(rune('0'+f.runs)), nil
	}
	return "", nil
}
