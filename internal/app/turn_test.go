package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestRunPromptSavesTheSessionAfterEveryToolRound(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	var saves []history.Session
	previousSaver := sessionSaver
	sessionSaver = func(path string, session history.Session) error {
		if path == history.SessionPath {
			saves = append(saves, session)
		}
		return nil
	}
	t.Cleanup(func() { sessionSaver = previousSaver })

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Responses: []*provider.Response{
		{ID: "r1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "read_dir", Arguments: `{"path":"."}`}}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":1}`)}}},
		{ID: "r2", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":2}`)}}},
	}}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)

	if err := runPrompt(context.Background(), cfg, "list"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if len(saves) != 2 || len(saves[0].PendingToolResults) != 1 || string(saves[1].Conversation.Messages[0]) != `{"n":2}` {
		t.Fatalf("expected a checkpoint after the tool round and a final save, got %+v", saves)
	}
	if cfg.lastPrompt != "list" {
		t.Fatalf("expected the prompt to be remembered for /retry, got %q", cfg.lastPrompt)
	}
}

func TestRunPromptAsksTheApproverBeforeRunBash(t *testing.T) {
	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "run_bash", `{"command":"touch ran.txt"}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("ok").Stop("end_turn", ""),
	)
	cfg := newTestConfig(t, fake.Provider(true))
	sessionSaver = func(string, history.Session) error { return nil }
	t.Cleanup(func() { sessionSaver = history.WriteSession })

	testutil.CaptureStdout(t, func() {
		if err := runPrompt(context.Background(), cfg, "make a file"); err != nil {
			t.Fatal(err)
		}
	})
	result := testutil.MessagesOf(t, fake.Request(1))[2].(map[string]any)["content"].([]any)[0].(map[string]any)
	if result["is_error"] != true || !strings.Contains(fmt.Sprint(result["content"]), "declined") {
		t.Fatalf("expected the non-interactive approver to decline, got %v", result)
	}
	if _, err := os.Stat("ran.txt"); !os.IsNotExist(err) {
		t.Fatalf("the declined command ran: %v", err)
	}
}
