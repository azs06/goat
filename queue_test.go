package main

import (
	"context"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestQueuedTextSteersTheNextToolRound(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").ToolUse("toolu_1", "read_dir", `{"path":"."}`).Stop("tool_use", ""),
		testutil.NewSSE("msg_2").Text("Done.").Stop("end_turn", ""),
	)
	steering := []string{"also check the tests"}
	takeSteering := func() string {
		if len(steering) == 0 {
			return ""
		}
		text := steering[0]
		steering = steering[1:]
		return text
	}

	if _, err := sendPromptStream(context.Background(), fake.Provider(true), "list files", conversationState{}, turnOptions{model: "claude-opus-5-5", effort: provider.EffortMedium, takeSteering: takeSteering}); err != nil {
		t.Fatalf("sendPromptStream: %v", err)
	}

	second := testutil.MessagesOf(t, fake.Request(1))
	if got := strings.Join(testutil.ContentTypes(second[2]), ","); got != "tool_result,text" {
		t.Fatalf("expected the tool result followed by the queued text, got %s", got)
	}
	if text := second[2].(map[string]any)["content"].([]any)[1].(map[string]any)["text"]; text != "also check the tests" {
		t.Fatalf("expected the queued text, got %v", text)
	}

	entries, _ := history.Load()
	found := false
	for _, entry := range entries {
		found = found || entry.Type == "user" && entry.Content == "also check the tests"
	}
	if !found {
		t.Error("expected the queued message in the history")
	}
}
