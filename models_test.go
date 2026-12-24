package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
	"github.com/openai/openai-go/v3/responses"
)

func newModelTestConfig(t *testing.T, current provider.Model, providers ...*testutil.FakeProvider) *config {
	t.Helper()
	cfg := &config{model: current, reasoningEffort: provider.EffortMedium, providers: map[string]provider.Provider{}}
	for _, p := range providers {
		cfg.providers[p.ProviderName] = p
	}
	return cfg
}

func TestSwitchModelRequiresTheProvidersAPIKey(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI})
	err := commandModel(context.Background(), cfg, []string{"claude-opus-5-5"})
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("expected the missing key to be named, got %v", err)
	}
	if cfg.model.Provider != provider.OpenAI {
		t.Fatalf("expected the model to stay unchanged, got %v", cfg.model)
	}
}

func TestSwitchModelWithinAProviderKeepsTheConversation(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI})
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}, pendingToolResults: []provider.ToolResult{{CallID: "c1"}}}

	if err := commandModel(context.Background(), cfg, []string{"openai:gpt-other"}); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if cfg.model != (provider.Model{Provider: provider.OpenAI, ID: "gpt-other"}) || cfg.conversation.conversation.ResponseID != "resp-1" || len(cfg.conversation.pendingToolResults) != 1 {
		t.Fatalf("expected the conversation to carry on, got %v %+v", cfg.model, cfg.conversation)
	}

	saved, err := history.LoadSession(history.SessionPath)
	if err != nil || saved == nil || saved.Model != "openai:gpt-other" {
		t.Fatalf("expected the choice to be saved, got %+v (%v)", saved, err)
	}
}

func TestSwitchModelAcrossProvidersCarriesASummary(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)
	history.Record(history.Entry{Type: "user", Content: "Refactor the parser."})

	anthropicFake := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "Goal: refactor the parser."}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI}, anthropicFake)
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}}

	if err := commandModel(context.Background(), cfg, []string{"claude-opus-5-5"}); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if cfg.model != (provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}) || cfg.conversation.conversation.Provider != provider.Anthropic {
		t.Fatalf("expected the seeded Anthropic conversation, got %v %+v", cfg.model, cfg.conversation)
	}
	if len(anthropicFake.Seeded) != 1 || anthropicFake.Seeded[0] != "claude-opus-5-5" {
		t.Fatalf("expected the new model to be seeded, got %v", anthropicFake.Seeded)
	}

	previous, err := history.LoadSession(history.PreviousSessionPath)
	if err != nil || previous == nil || previous.Model != "openai:"+provider.DefaultOpenAIModel || previous.Conversation.ResponseID != "resp-1" {
		t.Fatalf("expected the OpenAI conversation to be kept for /resume, got %+v (%v)", previous, err)
	}

	if err := commandResume(context.Background(), cfg, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if cfg.model.Provider != provider.OpenAI || cfg.conversation.conversation.ResponseID != "resp-1" {
		t.Fatalf("expected /resume to bring the OpenAI conversation back, got %v %+v", cfg.model, cfg.conversation)
	}
}

func TestFailedProviderSwitchChangesNothing(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)
	history.Record(history.Entry{Type: "user", Content: "Refactor the parser."})

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI}, &testutil.FakeProvider{ProviderName: provider.Anthropic, CompleteErr: errors.New("overloaded")})
	start := conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}}
	cfg.conversation = start

	if err := commandModel(context.Background(), cfg, []string{"claude-opus-5-5"}); err == nil {
		t.Fatal("expected the switch to fail")
	}
	if cfg.model.Provider != provider.OpenAI || cfg.conversation.conversation.ResponseID != "resp-1" {
		t.Fatalf("expected nothing to change, got %v %+v", cfg.model, cfg.conversation)
	}
}

func TestSwitchModelByNumberFromTheListing(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: provider.DefaultAnthropicModel}, &testutil.FakeProvider{ProviderName: provider.Anthropic})
	if err := commandModel(context.Background(), cfg, nil); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(cfg.lastModelChoices) < 2 {
		t.Fatalf("expected several choices, got %v", cfg.lastModelChoices)
	}
	want := cfg.lastModelChoices[1]
	if err := commandModel(context.Background(), cfg, []string{"2"}); err != nil {
		t.Fatalf("pick: %v", err)
	}
	if cfg.model != want {
		t.Fatalf("expected %v, got %v", want, cfg.model)
	}
	if err := commandModel(context.Background(), cfg, []string{"99"}); err == nil {
		t.Fatal("expected an out-of-range number to fail")
	}
}

func TestModelListIncludesLiveModels(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: provider.DefaultAnthropicModel}, &testutil.FakeProvider{ProviderName: provider.Anthropic, Listed: []string{"claude-opus-5-5-20261001", "claude-opus-4-8"}})
	if err := commandModel(context.Background(), cfg, []string{"list"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	listed := map[string]bool{}
	for _, choice := range cfg.lastModelChoices {
		listed[choice.ID] = true
	}
	if !listed["claude-opus-5-5-20261001"] || listed["claude-opus-4-8"] {
		t.Fatalf("expected the live 5.5 model and not the older one, got %v", cfg.lastModelChoices)
	}
}

func TestSessionRoundTripAndCorruptFile(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	cfg := &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortXhigh,
		conversation: conversationState{
			conversation:       provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"text","text":"hi"}]}`)}},
			pendingToolResults: []provider.ToolResult{{CallID: "toolu_1", Output: "out", IsError: true}},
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
	if saved.Model != "anthropic:claude-opus-5-5" || saved.Effort != "xhigh" || len(saved.Conversation.Messages) != 1 || saved.PendingToolResults[0].CallID != "toolu_1" || saved.PromptFingerprint != promptFingerprint(false) {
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

func TestStartupPrecedence(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)

	saved := &history.Session{Model: "anthropic:claude-sonnet-5-5", Effort: "high"}
	if model, _ := startupModel(saved, ""); model != (provider.Model{Provider: provider.Anthropic, ID: "claude-sonnet-5-5"}) {
		t.Fatalf("expected the saved model, got %v", model)
	}
	t.Setenv("OPENAI_MODEL", "gpt-legacy")
	if model, _ := startupModel(saved, ""); model.ID != "claude-sonnet-5-5" {
		t.Fatalf("expected the saved model to beat OPENAI_MODEL, got %v", model)
	}
	if model, _ := startupModel(nil, ""); model != (provider.Model{Provider: provider.OpenAI, ID: "gpt-legacy"}) {
		t.Fatalf("expected OPENAI_MODEL without a session, got %v", model)
	}
	t.Setenv("GOAT_MODEL", "claude-haiku-5-5")
	if model, _ := startupModel(saved, ""); model != (provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}) {
		t.Fatalf("expected GOAT_MODEL to win, got %v", model)
	}

	t.Setenv("OPENAI_REASONING_EFFORT", "low")
	if effort := startupEffort(saved, ""); effort != provider.EffortHigh {
		t.Fatalf("expected the saved effort to beat OPENAI_REASONING_EFFORT, got %v", effort)
	}
	t.Setenv("GOAT_EFFORT", "max")
	if effort := startupEffort(saved, ""); effort != provider.EffortMax {
		t.Fatalf("expected GOAT_EFFORT to win, got %v", effort)
	}

	testutil.SetCredentials(t, false, true)
	if model := provider.DefaultModel(); model != (provider.Model{Provider: provider.Anthropic, ID: provider.DefaultAnthropicModel}) {
		t.Fatalf("expected the Anthropic default with only an Anthropic key, got %v", model)
	}
}

func TestLoadConfigRestoresMatchingSessionAndSetsAsideOthers(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)

	session := history.Session{Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}, PromptFingerprint: promptFingerprint(false)}
	if err := history.WriteSession(history.SessionPath, session); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg := loadConfig(cliOptions{continueSession: true})
	if cfg.model.Provider != provider.Anthropic || len(cfg.conversation.conversation.Messages) != 1 || cfg.staleConversation {
		t.Fatalf("expected the saved conversation, got %v %+v stale=%v", cfg.model, cfg.conversation, cfg.staleConversation)
	}

	session.PromptFingerprint = promptFingerprint(true)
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
	if cfg.model.Provider != provider.OpenAI || !cfg.conversation.conversation.IsEmpty() {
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

func TestStaleConversationIsCompactedBeforeUse(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	history.Record(history.Entry{Type: "user", Content: "earlier work"})

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "Summary."}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"old":true}`)}}}
	cfg.staleConversation = true

	compacted, err := maybeAutoCompactConversation(context.Background(), cfg, "", "")
	if err != nil || !compacted {
		t.Fatalf("expected compaction, got %v %v", compacted, err)
	}
	if cfg.staleConversation || string(cfg.conversation.conversation.Messages[0]) != `{"seed":true}` {
		t.Fatalf("expected a fresh seeded conversation, got %+v", cfg.conversation)
	}
}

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

func TestOpenAIRefusalThroughTheLoopKeepsPendingResults(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	stream := func(ctx context.Context, params responses.ResponseNewParams, onText func(string)) (*responses.Response, bool, error) {
		var resp responses.Response
		json.Unmarshal([]byte(`{"id":"r-refused","status":"completed","output":[{"type":"message","id":"m","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"No."}]}]}`), &resp)
		return &resp, false, nil
	}

	start := conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-prev"}, pendingToolResults: []provider.ToolResult{{CallID: "call-1", Output: "x"}}}
	conv, err := sendPromptStream(context.Background(), provider.NewOpenAIWith(nil, stream), "hello", start, turnOptions{model: provider.DefaultOpenAIModel, effort: provider.EffortMedium})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("expected a refusal error, got %v", err)
	}
	if conv.conversation.ResponseID != "resp-prev" || len(conv.pendingToolResults) != 1 {
		t.Fatalf("expected the state to be unchanged, got %+v", conv)
	}
}

func TestResumedConversationFindsItsOwnHistory(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI, Summary: "s"})
	startConversation(cfg, conversationState{})
	history.Record(history.Entry{Type: "user", Content: "conversation A work"})
	history.Record(history.Entry{Type: "assistant", Content: "A reply", ResponseID: "resp-a", ContextTokens: 140000})
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-a"}}

	if err := commandClear(context.Background(), cfg, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	history.Record(history.Entry{Type: "user", Content: "conversation B work"})

	if err := commandResume(context.Background(), cfg, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}
	entries, _ := history.Load()
	if estimate := estimateConversationTokens(entries); estimate < 140000 {
		t.Fatalf("expected the resumed conversation's size to be known, got %d", estimate)
	}
	source := buildCompactionSource(entries)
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
	if len(cfg.conversation.conversation.Messages) != 1 || history.ActiveConversationID != "cA" {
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
	if source := buildCompactionSource(entries); strings.Contains(source, "SECRET-A") {
		t.Fatalf("expected the new conversation not to include A, got %q", source)
	}
	if estimate := estimateConversationTokens(entries); estimate > 1000 {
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

func TestStartupSkipsModelsWithoutCredentials(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	testutil.SetCredentials(t, false, true)
	t.Setenv("GOAT_MODEL", "gpt-6-luna")
	saved := &history.Session{Model: "anthropic:claude-sonnet-5-5"}
	if model, _ := startupModel(saved, ""); model != (provider.Model{Provider: provider.Anthropic, ID: "claude-sonnet-5-5"}) {
		t.Fatalf("expected the saved Anthropic model, got %v", model)
	}

	testutil.SetCredentials(t, true, false)
	t.Setenv("OPENAI_MODEL", "gpt-5.1")
	if model, _ := startupModel(&history.Session{Model: "anthropic:claude-opus-5-5"}, ""); model != (provider.Model{Provider: provider.OpenAI, ID: "gpt-5.1"}) {
		t.Fatalf("expected OPENAI_MODEL after skipping the saved Anthropic model, got %v", model)
	}
}

func TestModelPickerRejectsUnknownWords(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI})
	if err := commandModel(context.Background(), cfg, []string{"cancel"}); err == nil {
		t.Fatal("expected an unknown word to be rejected")
	}
	if cfg.model.ID != provider.DefaultOpenAIModel {
		t.Fatalf("expected the model to stay, got %v", cfg.model)
	}
	if saved, _ := history.LoadSession(history.SessionPath); saved != nil {
		t.Fatalf("expected nothing to be saved, got %+v", saved)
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
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-a"}}

	if err := commandClear(context.Background(), cfg, nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	history.Record(history.Entry{Type: "user", Content: "NEW-B work"})
	if err := commandResume(context.Background(), cfg, nil); err != nil {
		t.Fatalf("resume: %v", err)
	}

	entries, _ := history.Load()
	source := buildCompactionSource(entries)
	if !strings.Contains(source, "LEGACY-A work") || strings.Contains(source, "NEW-B work") {
		t.Fatalf("expected only the legacy conversation, got %q", source)
	}
	if estimate := estimateConversationTokens(entries); estimate < 140000 {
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

func TestCompactionSummaryIsCountedOnce(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: provider.OpenAI, Summary: "UNIQUESUMMARY", CompleteFailures: 1}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, p)
	startConversation(cfg, conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}})
	history.Record(history.Entry{Type: "user", Content: "work"})

	previousSleeper := streamRetrySleeper
	streamRetrySleeper = func(ctx context.Context, delay time.Duration) error { return nil }
	t.Cleanup(func() { streamRetrySleeper = previousSleeper })

	if err := commandCompact(context.Background(), cfg, nil); err != nil {
		t.Fatalf("expected compaction to retry a transient failure, got %v", err)
	}
	if p.CompleteCalls != 2 {
		t.Fatalf("expected one retry, got %d call(s)", p.CompleteCalls)
	}
	entries, _ := history.Load()
	if count := strings.Count(buildCompactionSource(entries), "UNIQUESUMMARY"); count != 1 {
		t.Fatalf("expected the summary once in the new conversation, got %d", count)
	}
}

func TestAdoptingAnEmptyConversationUsesTheCurrentPrompt(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	cfg := &config{model: provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}}
	adoptSavedConversation(cfg, &history.Session{ConversationID: "c1", PromptFingerprint: "older-goat"})
	cfg.conversation.conversation = provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}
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
	if cfg.conversation.conversation.ResponseID != "resp-new" || history.ActiveConversationID != "c1" {
		t.Fatalf("expected to continue resp-new in its own scope, got %q in %q", cfg.conversation.conversation.ResponseID, history.ActiveConversationID)
	}
	entries, _ := history.Load()
	if estimate := estimateConversationTokens(entries); estimate < 120000 {
		t.Fatalf("expected the continued conversation's size, got %d", estimate)
	}
}

func TestResumeSaysWhenItRestoresAnotherEffort(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, false)
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI})
	cfg.reasoningEffort = provider.EffortLow
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-a"}}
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

	saved := history.Session{ConversationID: "cOld", Model: "anthropic:claude-opus-5-5", Effort: "high", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"old":true}`)}}, PromptFingerprint: promptFingerprint(false)}
	history.WriteSession(history.SessionPath, saved)

	cfg := loadConfig(cliOptions{})
	if cfg.model.Provider != provider.Anthropic || cfg.reasoningEffort != provider.EffortHigh {
		t.Fatalf("expected the saved model and effort to carry over, got %v %s", cfg.model, cfg.reasoningEffort)
	}
	if !cfg.conversation.conversation.IsEmpty() || history.ActiveConversationID == "cOld" || !cfg.keptPrevious {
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
	if len(cfg.conversation.conversation.Messages) != 1 || history.ActiveConversationID != "cOld" {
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
	if cfg := loadConfig(cliOptions{print: true}); !cfg.conversation.conversation.IsEmpty() {
		t.Fatalf("expected no conversation, got %+v", cfg.conversation)
	}
	if len(writes) != 0 {
		t.Fatalf("expected a -p start to leave the session files alone, wrote %v", writes)
	}
}

func TestAutoCompactThresholdDefaultsAndOverride(t *testing.T) {
	for _, tc := range []struct {
		model    provider.Model
		override int64
		want     int64
		why      string
	}{
		{provider.Model{Provider: provider.OpenAI, ID: "gpt-6-luna"}, 0, defaultAutoCompactTokens, "cost limit"},
		{provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, 0, defaultClaudeAutoCompactTokens, "cost limit"},
		{provider.Model{Provider: provider.DeepSeek, ID: "deepseek-v4-pro"}, 0, defaultDeepSeekAutoCompactTokens, "cost limit"},
		// Claude Haiku 5.5 costs five times as much past 100K prompt tokens.
		{provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}, 0, 90000, "price step"},
		// A chosen size wins over the price step, but not over the window.
		{provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}, 150000, 150000, "configured"},
		{provider.Model{Provider: provider.OpenAI, ID: "gpt-6-luna"}, 2_000_000, 922_000 - maxContextReserve, "context window"},
		// A model goat knows nothing about is assumed to have a 128K window.
		{provider.Model{Provider: "ollama", ID: "qwen3:8b"}, 200000, provider.DefaultContextWindow * 3 / 4, "context window"},
	} {
		cfg := &config{model: tc.model, autoCompactTokens: tc.override}
		got, why := autoCompactThreshold(cfg)
		if got != tc.want || !strings.Contains(why, tc.why) {
			t.Errorf("%s with override %d: got %d (%s), want %d (%s)", tc.model, tc.override, got, why, tc.want, tc.why)
		}
	}
}

func TestLongTurnIsCompactedBetweenToolRounds(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "MIDSUMMARY", Responses: []*provider.Response{
		{ID: "r1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "read_dir", Arguments: `{"path":"."}`}}, Usage: provider.Usage{InputTokens: defaultClaudeAutoCompactTokens + 1}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":1}`)}}},
		{ID: "r2", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":2}`)}}},
	}}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.planMode = true

	if err := runPrompt(context.Background(), cfg, "look around"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 1 || len(p.Requests) != 2 {
		t.Fatalf("expected one compaction between the two requests, got %d summaries and %d requests", p.CompleteCalls, len(p.Requests))
	}
	next := p.Requests[1]
	if len(next.Conversation.Messages) != 1 || string(next.Conversation.Messages[0]) != `{"seed":true}` || len(next.ToolResults) != 0 {
		t.Fatalf("expected the second round to continue from the summary without the old tool results, got %+v", next)
	}
	if !strings.HasPrefix(next.UserText, planModeNote+modelNote("claude-opus-5-5", provider.Anthropic)) || !strings.Contains(next.UserText, continueAfterCompactionNote) || !strings.Contains(next.UserText, "Result of read_dir (ok):") {
		t.Fatalf("expected the model to get the tool results and be told to carry on, in plan mode, got %q", next.UserText)
	}
	if string(cfg.conversation.conversation.Messages[0]) != `{"n":2}` {
		t.Fatalf("expected the turn to end on the compacted conversation, got %+v", cfg.conversation)
	}
	if previous, _ := history.LoadSession(history.PreviousSessionPath); previous != nil {
		t.Fatalf("expected auto-compaction to leave session.prev.json to the conversation /resume brings back, got %+v", previous)
	}
}

// toolRounds scripts n tool rounds that each report usage tokens, then a final answer.
func toolRounds(n int, usage int64) []*provider.Response {
	var responses []*provider.Response
	for i := 1; i <= n; i++ {
		responses = append(responses, &provider.Response{ID: fmt.Sprintf("r%d", i), Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: fmt.Sprintf("t%d", i), Name: "read_dir", Arguments: `{"path":"."}`}}, Usage: provider.Usage{InputTokens: usage}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	}
	return append(responses, &provider.Response{ID: "end", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
}

func TestMidTurnCompactionStopsWhenItCannotHelp(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	// Every round stays over the threshold, even right after compacting.
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: toolRounds(4, defaultClaudeAutoCompactTokens+1)}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	if err := runPrompt(context.Background(), cfg, "work"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 1 {
		t.Fatalf("expected one compaction for the turn, got %d", p.CompleteCalls)
	}

	// A failed summary is not retried every round either.
	p = &testutil.FakeProvider{ProviderName: provider.Anthropic, CompleteErr: errors.New("summary refused"), Responses: toolRounds(4, defaultClaudeAutoCompactTokens+1)}
	cfg = newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	if err := runPrompt(context.Background(), cfg, "work"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 1 {
		t.Fatalf("expected one failed compaction attempt for the turn, got %d", p.CompleteCalls)
	}
}

func TestContinueAfterAnEmptyStartPicksUpTheLastConversation(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)

	history.WriteSession(history.SessionPath, history.Session{ConversationID: "cOld", Model: "anthropic:claude-opus-5-5", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}})
	loadConfig(cliOptions{})
	cfg := loadConfig(cliOptions{continueSession: true})
	if len(cfg.conversation.conversation.Messages) != 1 || history.ActiveConversationID != "cOld" {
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
	if !cfg.conversation.conversation.IsEmpty() || slices.Contains(writes, history.SessionPath) {
		t.Fatalf("expected a new conversation that leaves session.json alone, got writes %v", writes)
	}
}

func TestShortTurnIsNotCompactedBetweenToolRounds(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: []*provider.Response{
		{ID: "r1", Stop: provider.StopToolUse, ToolCalls: []provider.ToolCall{{ID: "t1", Name: "read_dir", Arguments: `{"path":"."}`}}, Usage: provider.Usage{InputTokens: 1000}, Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":1}`)}}},
		{ID: "r2", Stop: provider.StopEndTurn, Text: "done", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"n":2}`)}}},
	}}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)

	if err := runPrompt(context.Background(), cfg, "look around"); err != nil {
		t.Fatalf("runPrompt: %v", err)
	}
	if p.CompleteCalls != 0 || len(p.Requests[1].ToolResults) != 1 || p.Requests[1].UserText != "" {
		t.Fatalf("expected the tool results to go straight back, got %d summaries and %+v", p.CompleteCalls, p.Requests[1])
	}
}

func TestOverflowingPromptIsCompactedAndSentAgain(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	history.Record(history.Entry{Type: "user", Content: "earlier work"})

	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s",
		SendErrs:  []error{errors.New("400 invalid_request_error: prompt is too long: 1000500 tokens > 1000000 maximum")},
		Responses: []*provider.Response{{ID: "r1", Stop: provider.StopEndTurn, Text: "ok", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}},
	}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{"old":true}`)}}}

	if err := runPrompt(context.Background(), cfg, "next step"); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if p.CompleteCalls != 1 || len(p.Requests) != 2 {
		t.Fatalf("expected one compaction and one retry, got %d summaries and %d requests", p.CompleteCalls, len(p.Requests))
	}
	if retry := p.Requests[1]; retry.UserText != modelNote("claude-opus-5-5", provider.Anthropic)+"next step" || string(retry.Conversation.Messages[0]) != `{"seed":true}` {
		t.Fatalf("expected the prompt again in the compacted conversation, got %+v", retry)
	}
}

func TestOverflowPartwayThroughATurnCarriesOnInsteadOfStartingOver(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	rounds := toolRounds(1, 1000)
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s",
		SendErrs:  []error{nil, errors.New("400: This model's maximum context length is 128000 tokens")},
		Responses: rounds,
	}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)

	if err := runPrompt(context.Background(), cfg, "do the work"); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	if len(p.Requests) != 3 {
		t.Fatalf("expected the turn, the failed round and the retry, got %d requests", len(p.Requests))
	}
	retry := p.Requests[2]
	if strings.Contains(retry.UserText, "do the work") || !strings.Contains(retry.UserText, continueAfterRecoveryNote) || !strings.Contains(retry.UserText, "Result of read_dir (ok):") || len(retry.ToolResults) != 0 {
		t.Fatalf("expected the retry to carry on with the owed tool results, got %+v", retry)
	}
}

func TestTurnStartCountsThePromptAboutToBeSent(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	// Claude Haiku 5.5 compacts at 90K, under its 100K price step.
	model := provider.Model{Provider: provider.Anthropic, ID: "claude-haiku-5-5"}
	setup := func() (*testutil.FakeProvider, *config) {
		startConversation(&config{model: model}, conversationState{})
		history.Record(history.Entry{Type: "assistant", Content: "earlier", ResponseID: "r0", ContextTokens: 85000})
		p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s", Responses: []*provider.Response{{ID: "r1", Stop: provider.StopEndTurn, Text: "ok", Conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}}}
		cfg := newModelTestConfig(t, model, p)
		cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.Anthropic, Messages: []json.RawMessage{json.RawMessage(`{}`)}}}
		return p, cfg
	}

	p, cfg := setup()
	if err := runPrompt(context.Background(), cfg, "short"); err != nil || p.CompleteCalls != 0 {
		t.Fatalf("expected a short prompt to go without compacting, got %v after %d summaries", err, p.CompleteCalls)
	}
	p, cfg = setup()
	if err := runPrompt(context.Background(), cfg, strings.Repeat("log line\n", 4000)); err != nil || p.CompleteCalls != 1 {
		t.Fatalf("expected a 10K-token prompt to bring compaction forward, got %v after %d summaries", err, p.CompleteCalls)
	}
}

func TestPromptTooBigByItselfIsRefusedWithoutCompacting(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	p := &testutil.FakeProvider{ProviderName: "ollama", Summary: "s", SendErrs: []error{errors.New("400: This model's maximum context length is 131072 tokens")}}
	cfg := newModelTestConfig(t, provider.Model{Provider: "ollama", ID: "deepseek-r1:8b"}, p)
	err := runPrompt(context.Background(), cfg, strings.Repeat("x", 4*provider.DefaultContextWindow))
	if err == nil || !strings.Contains(err.Error(), "prompt itself is too big") || p.CompleteCalls != 0 {
		t.Fatalf("expected the prompt to be refused without a summary, got %v after %d summaries", err, p.CompleteCalls)
	}
}

func TestRecoveryAfterCompactingPartwayCarriesOnFromTheTurn(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)

	// The conversation starts in the same shape a compaction leaves, so only the turn
	// itself shows that the model had already started.
	seeded := provider.Conversation{Provider: provider.Anthropic, ResponseID: "seeded-claude-opus-5-5", Messages: []json.RawMessage{json.RawMessage(`{"seed":true}`)}}
	p := &testutil.FakeProvider{ProviderName: provider.Anthropic, Summary: "s",
		Responses: toolRounds(1, defaultClaudeAutoCompactTokens+1),
		SendErrs:  []error{nil, errors.New("prompt is too long")},
	}
	p.Responses[0].Conversation = seeded
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}, p)
	cfg.conversation = conversationState{conversation: seeded}

	if err := runPrompt(context.Background(), cfg, "do the work"); err != nil {
		t.Fatalf("expected the retry to succeed, got %v", err)
	}
	retry := p.Requests[len(p.Requests)-1]
	if strings.Contains(retry.UserText, "do the work") || !strings.Contains(retry.UserText, "Result of read_dir (ok):") {
		t.Fatalf("expected the retry to carry on with the owed results, got %q", retry.UserText)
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

func TestSwitchModelWithinOpenCodeGoCarriesOverBetweenAPIs(t *testing.T) {
	settingsTest(t)
	chdirForTest(t, t.TempDir())
	t.Setenv("OPENCODE_API_KEY", "oc-test")
	loadSettings(t)
	history.Record(history.Entry{Type: "user", Content: "Refactor the parser."})

	fake := &testutil.FakeProvider{ProviderName: provider.OpenCodeGo, Summary: "Goal: refactor the parser."}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenCodeGo, ID: "kimi-k3"}, fake)
	cfg.conversation = conversationState{conversation: provider.Conversation{Provider: provider.OpenCodeGo, Format: provider.FormatChat, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":"hi"}`)}}}

	// Another Chat Completions model continues the transcript.
	if err := commandModel(context.Background(), cfg, []string{"opencode-go:glm-5.3"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.Seeded) != 0 || len(cfg.conversation.conversation.Messages) != 1 {
		t.Fatalf("expected the conversation to continue, got %+v (seeded %v)", cfg.conversation, fake.Seeded)
	}

	// A Messages model cannot read it, so it gets a summary, as another provider would.
	if err := commandModel(context.Background(), cfg, []string{"opencode-go:minimax-m3"}); err != nil {
		t.Fatal(err)
	}
	if cfg.model != (provider.Model{Provider: provider.OpenCodeGo, ID: "minimax-m3"}) || !slices.Equal(fake.Seeded, []string{"minimax-m3"}) {
		t.Fatalf("expected minimax-m3 to be seeded, got %v (seeded %v)", cfg.model, fake.Seeded)
	}
}

func TestRenderModelChoices(t *testing.T) {
	a := provider.Model{Provider: provider.OpenAI, ID: "gpt-a"}
	b := provider.Model{Provider: provider.Anthropic, ID: "claude-b"}

	testutil.WithColor(t, false)
	got := renderModelChoices([]provider.Model{a, b}, b)
	want := "   1. " + a.String() + "\n*  2. " + b.String()
	if got != want {
		t.Errorf("plain listing = %q, want %q", got, want)
	}

	testutil.WithColor(t, true)
	if colored := style.StripANSI(renderModelChoices([]provider.Model{a, b}, b)); !strings.Contains(colored, "❯  2. "+b.String()) {
		t.Errorf("colored listing = %q", colored)
	}
}
