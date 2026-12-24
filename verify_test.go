package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/testutil"
)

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

func TestVerifyRunsOnlyAfterAChange(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: []*provider.Response{
		{ID: "read", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "read_dir", Arguments: `{"path": "."}`}}},
		{ID: "preview", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c2", Name: "write_file", Arguments: `{"path": "a.txt", "content": "x", "preview": true}`}}},
		{ID: "done", Stop: provider.StopEndTurn, Text: "nothing changed"},
	}}
	captureActivity(t, func() {
		if _, err := sendPromptStream(context.Background(), fake, "look", conversationState{}, turnOptions{verify: verify.check}); err != nil {
			t.Fatal(err)
		}
	})
	if verify.runs != 0 {
		t.Fatalf("reads and previews change nothing, yet verify ran %d times", verify.runs)
	}
}

func TestVerifyFailureGoesBackToTheModel(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{failures: 1}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: append(testutil.WriteAndEnd("one"), testutil.WriteAndEnd("two")...)}
	captureActivity(t, func() {
		if _, err := sendPromptStream(context.Background(), fake, "write it", conversationState{}, turnOptions{verify: verify.check}); err != nil {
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
		_, err := sendPromptStream(context.Background(), fake, "write it", conversationState{}, turnOptions{verify: verify.check})
		if !errors.Is(err, errVerifyFailed) || !strings.Contains(err.Error(), "after 3 runs") {
			t.Fatalf("expected verification to give up, got %v", err)
		}
	})
	if verify.runs != maxVerifyRuns {
		t.Fatalf("expected %d runs, got %d", maxVerifyRuns, verify.runs)
	}
}

func TestVerifyStopsWhenTheModelGivesUp(t *testing.T) {
	chdirForTest(t, t.TempDir())
	verify := &fakeVerify{failures: 10}
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: append(testutil.WriteAndEnd("a"),
		&provider.Response{ID: "explain", Stop: provider.StopEndTurn, Text: "That failure is not mine to fix."})}
	captureActivity(t, func() {
		_, err := sendPromptStream(context.Background(), fake, "write it", conversationState{}, turnOptions{verify: verify.check})
		if !errors.Is(err, errVerifyFailed) || !strings.Contains(err.Error(), "without changing anything") {
			t.Fatalf("expected the turn to stop, got %v", err)
		}
	})
	if verify.runs != 1 {
		t.Fatalf("an unchanged workspace should not be checked again, got %d runs", verify.runs)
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
		if _, err := sendPromptStream(ctx, fake, "write it", conversationState{}, turnOptions{verify: interrupted}); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	})
}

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

// verifySettingsTest gives a test a config directory and a workspace, with no
// conversation and no verify command.
func verifySettingsTest(t *testing.T) (configDir, workDir string) {
	t.Helper()
	configDir = settingsTest(t)
	t.Setenv("GOAT_VERIFY", "")
	t.Setenv("GOAT_VERIFY_TIMEOUT", "")
	workDir = t.TempDir()
	chdirForTest(t, workDir)
	return configDir, workDir
}

func TestVerifyCommandSetsShowsAndRemoves(t *testing.T) {
	configDir, _ := verifySettingsTest(t)
	cfg := &config{}
	run := func(line string) (string, error) {
		var err error
		out := captureActivity(t, func() {
			cmd, args, lookupErr := lookupCommand(line)
			if lookupErr != nil || cmd == nil {
				t.Fatalf("%s: %v", line, lookupErr)
			}
			cfg.commandText = line
			err = cmd.callback(context.Background(), cfg, args)
		})
		return out, err
	}

	if out, _ := run("/verify"); !strings.Contains(out, "No verify command") {
		t.Fatalf("got %s", out)
	}
	if _, err := run("/verify run"); err == nil {
		t.Fatal("expected /verify run without a command to fail")
	}
	// The command is kept as typed, with its spacing and quotes.
	if out, err := run(`/verify   test -f ok.txt &&  grep -q "a  b" ok.txt`); err != nil || !strings.Contains(out, "Saved in") {
		t.Fatalf("got %s %v", out, err)
	}
	data, _ := os.ReadFile(filepath.Join(configDir, "config.json"))
	if !strings.Contains(string(data), `"test -f ok.txt &&  grep -q \"a  b\" ok.txt"`) {
		t.Fatalf("expected the command saved as typed:\n%s", data)
	}
	if _, err := settings.LoadConfig(); err != nil {
		t.Fatalf("the saved config.json does not load: %v", err)
	}
	if out, _ := run("/verify"); !strings.Contains(out, `grep -q "a  b"`) {
		t.Fatalf("got %s", out)
	}

	// /verify run shows the failure, then the pass.
	out, err := run("/verify run")
	if !errors.Is(err, errVerifyFailed) || !strings.Contains(out, "Verify(") {
		t.Fatalf("expected a failed run, got %v:\n%s", err, out)
	}
	os.WriteFile("ok.txt", []byte("a  b\n"), 0o644)
	if out, err := run("/verify run"); err != nil || !strings.Contains(out, "Passed") {
		t.Fatalf("expected a passing run, got %v:\n%s", err, out)
	}

	if out, err := run("/verify off"); err != nil || !strings.Contains(out, "Removed") {
		t.Fatalf("got %s %v", out, err)
	}
	if command, _ := settings.VerifyCommand(); command != "" {
		t.Fatalf("expected no command, got %q", command)
	}
	if out, _ := run("/verify off"); !strings.Contains(out, "has no verify command") {
		t.Fatalf("got %s", out)
	}
	data, _ = os.ReadFile(filepath.Join(configDir, "config.json"))
	if strings.Contains(string(data), "ok.txt") {
		t.Fatalf("expected the command removed from config.json:\n%s", data)
	}

	// The shell's GOAT_VERIFY applies everywhere; "off" turns verification off.
	t.Setenv("GOAT_VERIFY", "make check")
	if verifyGate() == nil {
		t.Error("GOAT_VERIFY should turn verification on")
	}
	t.Setenv("GOAT_VERIFY", "off")
	if verifyGate() != nil {
		t.Error("GOAT_VERIFY=off should turn verification off")
	}
}

func TestVerifyRunsTheRealCommandAfterAChange(t *testing.T) {
	_, workDir := verifySettingsTest(t)
	settings.SetVerifyCommand(workDir, `grep -q fixed out.txt`)
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })
	fake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: []*provider.Response{
		{ID: "w1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"path": "out.txt", "content": "broken"}`}}},
		{ID: "d1", Stop: provider.StopEndTurn, Text: "Done."},
		{ID: "w2", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c2", Name: "write_file", Arguments: `{"path": "out.txt", "content": "fixed"}`}}},
		{ID: "d2", Stop: provider.StopEndTurn, Text: "Fixed it."},
	}}
	cfg := seamConfig(t, fake)
	chdirForTest(t, workDir)
	out := captureActivity(t, func() {
		if err := runPrompt(context.Background(), cfg, "write out.txt"); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "Verify(grep -q fixed out.txt)") || !strings.Contains(out, "Passed") {
		t.Fatalf("expected the verify runs in the transcript:\n%s", out)
	}
	failure := fake.Requests[2].UserText
	if !strings.HasPrefix(failure, verifyFailedNote) || !strings.Contains(failure, "Command: grep -q fixed out.txt") || !strings.Contains(failure, "exit status 1") {
		t.Fatalf("expected the failure sent to the model, got %q", failure)
	}

	// Both runs are recorded, so /output shows them.
	entries, _ := history.Load()
	runs := history.RecentToolRuns(entries)
	if len(runs) != 4 || runs[0].Call.ToolName != verifyToolName || runs[0].Output.Status != "ok" || runs[2].Call.ToolName != verifyToolName || runs[2].Output.Status != "error" {
		t.Fatalf("expected the verify runs in history, got %+v", runs)
	}

	// Plan mode changes nothing, so it runs no check.
	cfg.planMode = true
	fake.Responses = testutil.WriteAndEnd("plan")
	captureActivity(t, func() { runPrompt(context.Background(), cfg, "plan it") })
	if after := history.RecentToolRuns(mustHistory(t)); after[0].Call.ToolName == verifyToolName {
		t.Fatalf("expected no verify run in plan mode, got %+v", after[0])
	}
}

// captureActivity is testutil.CaptureStdout that also captures tool calls and verify runs, which
// go to activityOut.
func captureActivity(t *testing.T, fn func()) string {
	t.Helper()
	return testutil.CaptureStdout(t, func() {
		saved := activityOut
		activityOut = os.Stdout
		defer func() { activityOut = saved }()
		fn()
	})
}

func mustHistory(t *testing.T) []history.Entry {
	t.Helper()
	entries, err := history.Load()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// recoveryTurn is a fake Claude whose requests fail with a context overflow at the
// given request numbers (counting from 1), after which goat compacts and retries.
func recoveryTurn(overflowAt []int, responses ...*provider.Response) *testutil.FakeProvider {
	moved := provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}
	for _, resp := range responses {
		resp.Conversation = moved
	}
	var errs []error
	for i := 1; i <= slices.Max(overflowAt); i++ {
		var err error
		if slices.Contains(overflowAt, i) {
			err = errors.New("400: This model's maximum context length is 128000 tokens")
		}
		errs = append(errs, err)
	}
	return &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", SendErrs: errs, Responses: responses}
}

// verifyLog makes the verify command append a line to verify.log, failing when fail
// is set, and returns how to count its runs.
func verifyLog(t *testing.T, fail bool) func() int {
	t.Helper()
	command := "echo ran >> verify.log"
	if fail {
		command += " && false"
	}
	t.Setenv("GOAT_VERIFY", command)
	return func() int {
		data, _ := os.ReadFile("verify.log")
		return strings.Count(string(data), "ran")
	}
}

func TestVerifyChecksChangesMadeBeforeARecovery(t *testing.T) {
	chdirForTest(t, t.TempDir())
	runs := verifyLog(t, false)
	// The model writes a file; sending the write's result overflows the context, and
	// the retry after compacting ends the turn without changing anything more.
	p := recoveryTurn([]int{2},
		&provider.Response{ID: "write", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"path": "out.txt", "content": "x"}`}}},
		&provider.Response{ID: "done", Stop: provider.StopEndTurn, Text: "done"})
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	captureActivity(t, func() {
		if err := runPrompt(context.Background(), cfg, "write it"); err != nil {
			t.Fatalf("expected the retry to succeed, got %v", err)
		}
	})
	if len(p.Requests) != 3 {
		t.Fatalf("expected the turn, the failed round and the retry, got %d requests", len(p.Requests))
	}
	if runs() != 1 {
		t.Fatalf("the file written before the retry should still be checked, got %d runs", runs())
	}
}

func TestVerifyFailureOutlastsARecovery(t *testing.T) {
	chdirForTest(t, t.TempDir())
	runs := verifyLog(t, true)
	// The check fails; sending the failure overflows the context, and the model ends the
	// retried turn without fixing anything.
	p := recoveryTurn([]int{3},
		&provider.Response{ID: "write", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "write_file", Arguments: `{"path": "out.txt", "content": "x"}`}}},
		&provider.Response{ID: "done", Stop: provider.StopEndTurn, Text: "done"},
		&provider.Response{ID: "shrug", Stop: provider.StopEndTurn, Text: "looks fine to me"})
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	var err error
	captureActivity(t, func() { err = runPrompt(context.Background(), cfg, "write it") })
	if !errors.Is(err, errVerifyFailed) || !strings.Contains(err.Error(), "without changing anything") {
		t.Fatalf("a failed check must not pass because the turn was retried, got %v", err)
	}
	if runs() != 1 {
		t.Fatalf("nothing changed after the failure, so it should not run again; got %d runs", runs())
	}
}
