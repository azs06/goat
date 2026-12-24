package agent

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestEachPromptNamesTheModelInUse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t,
		testutil.NewSSE("msg_1").Text("goat").Stop("end_turn", ""),
		testutil.NewSSE("msg_2").Text("goat").Stop("end_turn", ""),
	)
	p := fake.Provider(true)
	conv, err := RunTurn(context.Background(), p, "who are you?", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortLow})
	if err != nil {
		t.Fatal(err)
	}
	// After a /model switch the next prompt names the new model.
	if _, err := RunTurn(context.Background(), p, "and now?", conv, Options{Model: "claude-sonnet-5-5", Effort: provider.EffortLow, PlanMode: true}); err != nil {
		t.Fatal(err)
	}

	first := testutil.MessagesOf(t, fake.Request(0))[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if first != "[goat is using the model claude-opus-5-5 via anthropic.]\n\nwho are you?" {
		t.Errorf("first prompt %q", first)
	}
	second := testutil.MessagesOf(t, fake.Request(1))
	last := second[len(second)-1].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.HasPrefix(last, "[Plan mode is on") || !strings.HasSuffix(last, "[goat is using the model claude-sonnet-5-5 via anthropic.]\n\nand now?") {
		t.Errorf("second prompt %q", last)
	}

	// The history keeps what the user typed.
	entries, _ := history.Load()
	for _, entry := range entries {
		if entry.Type == "user" && strings.Contains(entry.Content, "goat is using") {
			t.Errorf("the note leaked into the history: %q", entry.Content)
		}
	}
	if modelNote("", "anthropic") != "" {
		t.Error("expected no note without a model")
	}
}

func TestModelNoteComesBeforeShellOutput(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	if _, err := RunTurn(context.Background(), fake.Provider(true), "what failed?", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortLow, ContextNote: "[shell output]\n\n"}); err != nil {
		t.Fatal(err)
	}
	text := testutil.MessagesOf(t, fake.Request(0))[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if text != "[goat is using the model claude-opus-5-5 via anthropic.]\n\n[shell output]\n\nwhat failed?" {
		t.Errorf("prompt %q", text)
	}
}

func TestPlanModeNoteSurvivesProjectInstructions(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	os.WriteFile("AGENTS.md", []byte("Use tabs."), 0o644)
	previous := ProjectInstructions
	ProjectInstructions = InstructionsText
	t.Cleanup(func() { ProjectInstructions = previous })

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("plan").Stop("end_turn", ""))
	if _, err := RunTurn(context.Background(), fake.Provider(true), "refactor it", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortLow, PlanMode: true}); err != nil {
		t.Fatal(err)
	}
	text := testutil.MessagesOf(t, fake.Request(0))[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "Use tabs.") || !strings.Contains(text, "[Plan mode is on") || !strings.HasSuffix(text, "refactor it") {
		t.Fatalf("expected the instructions and the plan note, got %q", text)
	}
}

func TestPlanModeTellsTheModel(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("plan").Stop("end_turn", ""))
	if _, err := RunTurn(context.Background(), fake.Provider(true), "refactor it", State{}, Options{Model: "claude-opus-5-5", Effort: provider.EffortLow, PlanMode: true}); err != nil {
		t.Fatal(err)
	}
	text := testutil.MessagesOf(t, fake.Request(0))[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.HasPrefix(text, "[Plan mode is on") || !strings.HasSuffix(text, "refactor it") {
		t.Fatalf("got %q", text)
	}
}
