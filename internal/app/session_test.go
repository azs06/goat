package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestSessionRoundTripAndCorruptFile(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	cfg := &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortXhigh,
		conversation: agent.State{
			Conversation:       provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"}]}`)}},
			PendingToolResults: []provider.ToolResult{{CallID: "toolu_1", Output: "out", IsError: true}},
		},
	}
	saveSession(cfg)

	info, err := os.Stat(filepath.Join(testutil.StatePath(t, ""), "session.json"))
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("expected a private session file, got %v (%v)", info.Mode().Perm(), err)
	}
	saved, err := history.LoadSession(history.SessionPath)
	if err != nil || saved == nil {
		t.Fatalf("load: %v", err)
	}
	if saved.Model != "anthropic:claude-opus-5-5" || saved.Effort != "xhigh" || len(saved.Conversation.Messages) != 1 || saved.PendingToolResults[0].CallID != "toolu_1" || saved.PromptFingerprint != agent.PromptFingerprint(false) {
		t.Fatalf("unexpected session %+v", saved)
	}

	os.WriteFile(filepath.Join(testutil.StatePath(t, ""), "session.json"), []byte("{broken"), 0600)
	if saved, err := history.LoadSession(history.SessionPath); err != nil || saved != nil {
		t.Fatalf("expected a corrupt session to be set aside, got %+v (%v)", saved, err)
	}
	if matches, _ := filepath.Glob(filepath.Join(testutil.StatePath(t, ""), "session.json.corrupt-*")); len(matches) != 1 {
		t.Fatalf("expected the corrupt file to be kept aside, found %d", len(matches))
	}
}

func TestLoadConfigRestoresMatchingSessionAndSetsAsideOthers(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)

	session := history.Session{Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}, PromptFingerprint: agent.PromptFingerprint(false)}
	if err := history.WriteSession(history.SessionPath, session); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg := loadConfig(cliOptions{continueSession: true})
	if cfg.model.Provider != provider.Anthropic || len(cfg.conversation.Conversation.Messages) != 1 || cfg.staleConversation {
		t.Fatalf("expected the saved conversation, got %v %+v stale=%v", cfg.model, cfg.conversation, cfg.staleConversation)
	}

	session.PromptFingerprint = agent.PromptFingerprint(true)
	history.WriteSession(history.SessionPath, session)
	if cfg := loadConfig(cliOptions{continueSession: true}); cfg.staleConversation {
		t.Fatal("a conversation built in code mode is not stale")
	}

	session.PromptFingerprint = "older-goat"
	history.WriteSession(history.SessionPath, session)
	if cfg := loadConfig(cliOptions{continueSession: true}); !cfg.staleConversation {
		t.Fatal("expected a conversation from a different prompt to be marked stale")
	}

	t.Setenv("GOAT_MODEL", "gpt-6-luna")
	cfg = loadConfig(cliOptions{continueSession: true})
	if cfg.model.Provider != provider.OpenAI || !cfg.conversation.Conversation.IsEmpty() {
		t.Fatalf("expected a fresh OpenAI conversation, got %v %+v", cfg.model, cfg.conversation)
	}
	if previous, _ := history.LoadSession(history.PreviousSessionPath); previous == nil || previous.Model != "anthropic:claude-opus-5-5" {
		t.Fatalf("expected the Anthropic conversation to be kept for /resume, got %+v", previous)
	}
}

func TestLoadConfigFallsBackWhenSavedProviderHasNoKey(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	history.WriteSession(history.SessionPath, history.Session{Model: "anthropic:claude-opus-5-5"})
	if cfg := loadConfig(cliOptions{}); cfg.model != (provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}) {
		t.Fatalf("expected the OpenAI default, got %v", cfg.model)
	}
}

func TestResumedConversationFindsItsOwnHistory(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI, Summary: "s"})
	startConversation(cfg, agent.State{})
	history.Record(history.Entry{Type: "user", Content: "conversation A work"})
	history.Record(history.Entry{Type: "assistant", Content: "A reply", ResponseID: "resp-a", ContextTokens: 140000})
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-a"}}

	if err := commandClear(context.Background(), cfg, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	history.Record(history.Entry{Type: "user", Content: "conversation B work"})

	if err := commandResume(context.Background(), cfg, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	entries, _ := history.Load()
	if estimate := agent.EstimateConversationTokens(entries); estimate < 140000 {
		t.Fatalf("expected the resumed conversation's size to be known, got %d", estimate)
	}
	source := agent.CompactionSource(entries)
	if !strings.Contains(source, "conversation A work") || strings.Contains(source, "conversation B work") {
		t.Fatalf("expected only conversation A in its summary source, got %q", source)
	}
}

func TestStartupSwapsInThePreviousConversationForTheProvider(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)

	anthropicSession := history.Session{ConversationID: "cA", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"a":1}`)}}}
	openAISession := history.Session{ConversationID: "cB", Model: "openai:gpt-6-luna", Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-b"}}
	history.WriteSession(history.PreviousSessionPath, anthropicSession)
	history.WriteSession(history.SessionPath, openAISession)

	t.Setenv("GOAT_MODEL", "claude-opus-5-5")
	cfg := loadConfig(cliOptions{continueSession: true})
	if len(cfg.conversation.Conversation.Messages) != 1 || history.ActiveConversationID != "cA" {
		t.Fatalf("expected the earlier Anthropic conversation to be restored, got %+v (%s)", cfg.conversation, history.ActiveConversationID)
	}
	previous, _ := history.LoadSession(history.PreviousSessionPath)
	if previous == nil || previous.Conversation.ResponseID != "resp-b" {
		t.Fatalf("expected the OpenAI conversation to be kept for /resume, got %+v", previous)
	}
}

func TestStartupMismatchStartsASeparateConversation(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)

	history.ActiveConversationID = "cA"
	history.Record(history.Entry{Type: "user", Content: "SECRET-A anthropic work"})
	history.Record(history.Entry{Type: "assistant", Content: "A reply", ContextTokens: 120000})
	history.ActiveConversationID = ""
	history.WriteSession(history.SessionPath, history.Session{ConversationID: "cA", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})

	t.Setenv("GOAT_MODEL", "gpt-6-luna")
	loadConfig(cliOptions{continueSession: true})
	history.Record(history.Entry{Type: "user", Content: "B prompt"})
	entries, _ := history.Load()
	if source := agent.CompactionSource(entries); strings.Contains(source, "SECRET-A") {
		t.Fatalf("expected the new conversation not to include A, got %q", source)
	}
	if estimate := agent.EstimateConversationTokens(entries); estimate > 1000 {
		t.Fatalf("expected the new conversation to start small, got %d", estimate)
	}
}

func TestOpenAIConversationsAreNeverStale(t *testing.T) {
	saved := &history.Session{PromptFingerprint: "older", Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}}
	if conversationIsStale(saved) {
		t.Fatal("expected an OpenAI conversation to survive a prompt change")
	}
	saved.Conversation = provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}
	if !conversationIsStale(saved) {
		t.Fatal("expected a transcript from an older prompt to be stale")
	}
}

func TestConversationWithoutIDKeepsItsHistoryAcrossClearAndResume(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	// A conversation from before entries had IDs.
	history.Record(history.Entry{Type: "user", Content: "LEGACY-A work"})
	history.Record(history.Entry{Type: "assistant", Content: "A reply", ResponseID: "resp-a", ContextTokens: 140000})
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI})
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-a"}}

	if err := commandClear(context.Background(), cfg, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	history.Record(history.Entry{Type: "user", Content: "NEW-B work"})
	if err := commandResume(context.Background(), cfg, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}

	entries, _ := history.Load()
	source := agent.CompactionSource(entries)
	if !strings.Contains(source, "LEGACY-A work") || strings.Contains(source, "NEW-B work") {
		t.Fatalf("expected only the legacy conversation, got %q", source)
	}
	if estimate := agent.EstimateConversationTokens(entries); estimate < 140000 {
		t.Fatalf("expected the legacy conversation's size, got %d", estimate)
	}
}

func TestFreshStartGetsAConversationID(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	loadConfig(cliOptions{})
	if history.ActiveConversationID == "" {
		t.Fatal("expected a new conversation to get an ID")
	}
}

func TestSavingKeepsAStaleConversationStale(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	history.WriteSession(history.SessionPath, history.Session{ConversationID: "c1", Model: "anthropic:claude-opus-5-5", PromptFingerprint: "older", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	cfg := loadConfig(cliOptions{continueSession: true})
	if !cfg.staleConversation {
		t.Fatal("expected the conversation to be stale")
	}
	if err := commandEffort(context.Background(), cfg, []string{"high"}); err != nil {
		t.Fatalf("effort: %v", err)
	}
	if cfg := loadConfig(cliOptions{continueSession: true}); !cfg.staleConversation {
		t.Fatal("expected the conversation to stay stale after a save")
	}
}

func TestAdoptingAnEmptyConversationUsesTheCurrentPrompt(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	cfg := &config{model: provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}}
	adoptSavedConversation(cfg, &history.Session{ConversationID: "c1", PromptFingerprint: "older-goat"})
	cfg.conversation.Conversation = provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}
	saved := sessionFromConfig(cfg)
	if conversationIsStale(&saved) {
		t.Fatal("expected a conversation built after the upgrade not to be stale")
	}
}

func TestLegacyResumeUsesTheResponsesOwnHistory(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	history.Record(history.Entry{Type: "user", Content: "LEGACY"})
	history.Record(history.Entry{Type: "assistant", Content: "legacy answer", ResponseID: "resp-old", ContextTokens: 500})
	history.ActiveConversationID = "c1"
	history.Record(history.Entry{Type: "reset"})
	history.Record(history.Entry{Type: "user", Content: "NEW"})
	history.Record(history.Entry{Type: "assistant", Content: "new answer", ResponseID: "resp-new", ContextTokens: 120000, Provider: provider.OpenAI})
	history.ActiveConversationID = ""

	cfg := loadConfig(cliOptions{continueSession: true})
	if cfg.conversation.Conversation.ResponseID != "resp-new" || history.ActiveConversationID != "c1" {
		t.Fatalf("expected to continue resp-new in its own scope, got %q in %q", cfg.conversation.Conversation.ResponseID, history.ActiveConversationID)
	}
	entries, _ := history.Load()
	if estimate := agent.EstimateConversationTokens(entries); estimate < 120000 {
		t.Fatalf("expected the continued conversation's size, got %d", estimate)
	}
}

func TestResumeSaysWhenItRestoresAnotherEffort(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI})
	cfg.reasoningEffort = provider.EffortLow
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-a"}}
	if err := commandClear(context.Background(), cfg, nil); err != nil {
		t.Fatal(err)
	}
	cfg.reasoningEffort = provider.EffortHigh

	out := testutil.CaptureStdout(t, func() {
		if err := commandResume(context.Background(), cfg, nil); err != nil {
			t.Fatal(err)
		}
	})
	if cfg.reasoningEffort != provider.EffortLow || !strings.Contains(out, "at effort low") {
		t.Fatalf("effort %s, output:\n%s", cfg.reasoningEffort, out)
	}
}

func TestStartBeginsANewConversationAndKeepsTheSavedOneForResume(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	saved := history.Session{ConversationID: "cOld", Model: "anthropic:claude-opus-5-5", Effort: "high", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"old":true}`)}}, PromptFingerprint: agent.PromptFingerprint(false)}
	history.WriteSession(history.SessionPath, saved)

	cfg := loadConfig(cliOptions{})
	if cfg.model.Provider != provider.Anthropic || cfg.reasoningEffort != provider.EffortHigh {
		t.Fatalf("expected the saved model and effort to carry over, got %v %s", cfg.model, cfg.reasoningEffort)
	}
	if !cfg.conversation.Conversation.IsEmpty() || history.ActiveConversationID == "cOld" || !cfg.keptPrevious {
		t.Fatalf("expected a new conversation, got %+v (%s)", cfg.conversation, history.ActiveConversationID)
	}
	if current, _ := history.LoadSession(history.SessionPath); current == nil || !current.Conversation.IsEmpty() {
		t.Fatalf("expected the session file to hold the new conversation, got %+v", current)
	}
	if previous, _ := history.LoadSession(history.PreviousSessionPath); previous == nil || previous.ConversationID != "cOld" {
		t.Fatalf("expected the saved conversation to be kept for /resume, got %+v", previous)
	}

	if err := commandResume(context.Background(), cfg, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if len(cfg.conversation.Conversation.Messages) != 1 || history.ActiveConversationID != "cOld" {
		t.Fatalf("expected /resume to bring the saved conversation back, got %+v (%s)", cfg.conversation, history.ActiveConversationID)
	}
}

func TestStartingTwiceKeepsTheConversationBeforeAnEmptyOne(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	history.WriteSession(history.SessionPath, history.Session{ConversationID: "cOld", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	loadConfig(cliOptions{})
	// A start that sent nothing leaves an empty conversation behind; the next start must
	// not let it push out the one /resume brings back.
	if cfg := loadConfig(cliOptions{}); cfg.keptPrevious {
		t.Fatal("expected an empty conversation not to be kept")
	}
	if previous, _ := history.LoadSession(history.PreviousSessionPath); previous == nil || previous.ConversationID != "cOld" {
		t.Fatalf("expected the earlier conversation to stay for /resume, got %+v", previous)
	}
}

func TestOneShotStartWritesNoSessionFiles(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)

	history.WriteSession(history.SessionPath, history.Session{Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	var writes []string
	previous := sessionSaver
	sessionSaver = func(path string, _ history.Session) error { writes = append(writes, path); return nil }
	t.Cleanup(func() { sessionSaver = previous })

	// Even with another provider's model, which -c would swap conversations for.
	t.Setenv("GOAT_MODEL", "gpt-6-luna")
	if cfg := loadConfig(cliOptions{print: true}); !cfg.conversation.Conversation.IsEmpty() {
		t.Fatalf("expected no conversation, got %+v", cfg.conversation)
	}
	if len(writes) != 0 {
		t.Fatalf("expected a -p start to leave the session files alone, wrote %v", writes)
	}
}

func TestContinueAfterAnEmptyStartPicksUpTheLastConversation(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	history.WriteSession(history.SessionPath, history.Session{ConversationID: "cOld", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	loadConfig(cliOptions{})
	cfg := loadConfig(cliOptions{continueSession: true})
	if len(cfg.conversation.Conversation.Messages) != 1 || history.ActiveConversationID != "cOld" {
		t.Fatalf("expected -c to continue the last conversation with something in it, got %+v (%s)", cfg.conversation, history.ActiveConversationID)
	}
}

func TestStartLeavesTheSessionAloneWhenItCannotKeepIt(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	history.WriteSession(history.SessionPath, history.Session{ConversationID: "cOld", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	var writes []string
	previous := sessionSaver
	sessionSaver = func(path string, _ history.Session) error {
		writes = append(writes, path)
		if path == history.PreviousSessionPath {
			return errors.New("disk trouble")
		}
		return nil
	}
	t.Cleanup(func() { sessionSaver = previous })

	cfg := loadConfig(cliOptions{})
	saveSession(cfg)
	if !cfg.conversation.Conversation.IsEmpty() || slices.Contains(writes, history.SessionPath) {
		t.Fatalf("expected a new conversation that leaves session.json alone, got writes %v", writes)
	}
}

func TestResumeIsRefusedInARunThatIsNotSaved(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	history.WriteSession(history.PreviousSessionPath, history.Session{ConversationID: "cLatest", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	cfg := loadConfig(cliOptions{print: true})
	cfg.ephemeral = true
	if err := commandResume(context.Background(), cfg, nil); err == nil {
		t.Fatal("expected /resume to be refused")
	}
	if previous, _ := history.LoadSession(history.PreviousSessionPath); previous == nil || previous.ConversationID != "cLatest" {
		t.Fatalf("expected session.prev.json to be left alone, got %+v", previous)
	}
}
