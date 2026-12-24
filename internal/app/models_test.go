package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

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
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}, PendingToolResults: []provider.ToolResult{{CallID: "c1"}}}

	if err := commandModel(context.Background(), cfg, []string{"openai:gpt-other"}); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if cfg.model != (provider.Model{Provider: provider.OpenAI, ID: "gpt-other"}) || cfg.conversation.Conversation.ResponseID != "resp-1" || len(cfg.conversation.PendingToolResults) != 1 {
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
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}}

	if err := commandModel(context.Background(), cfg, []string{"claude-opus-5-5"}); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if cfg.model != (provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"}) || cfg.conversation.Conversation.Provider != provider.Anthropic {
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
	if cfg.model.Provider != provider.OpenAI || cfg.conversation.Conversation.ResponseID != "resp-1" {
		t.Fatalf("expected /resume to bring the OpenAI conversation back, got %v %+v", cfg.model, cfg.conversation)
	}
}

func TestFailedProviderSwitchChangesNothing(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, true, true)
	history.Record(history.Entry{Type: "user", Content: "Refactor the parser."})

	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenAI, ID: provider.DefaultOpenAIModel}, &testutil.FakeProvider{ProviderName: provider.OpenAI}, &testutil.FakeProvider{ProviderName: provider.Anthropic, CompleteErr: errors.New("overloaded")})
	start := agent.State{Conversation: provider.Conversation{Provider: provider.OpenAI, ResponseID: "resp-1"}}
	cfg.conversation = start

	if err := commandModel(context.Background(), cfg, []string{"claude-opus-5-5"}); err == nil {
		t.Fatal("expected the switch to fail")
	}
	if cfg.model.Provider != provider.OpenAI || cfg.conversation.Conversation.ResponseID != "resp-1" {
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

func TestSwitchModelWithinOpenCodeGoCarriesOverBetweenAPIs(t *testing.T) {
	settingsTest(t)
	chdirForTest(t, t.TempDir())
	t.Setenv("OPENCODE_API_KEY", "oc-test")
	loadSettings(t)
	history.Record(history.Entry{Type: "user", Content: "Refactor the parser."})

	fake := &testutil.FakeProvider{ProviderName: provider.OpenCodeGo, Summary: "Goal: refactor the parser."}
	cfg := newModelTestConfig(t, provider.Model{Provider: provider.OpenCodeGo, ID: "kimi-k3"}, fake)
	cfg.conversation = agent.State{Conversation: provider.Conversation{Provider: provider.OpenCodeGo, Format: provider.FormatChat, Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":"hi"}`)}}}

	// Another Chat Completions model continues the transcript.
	if err := commandModel(context.Background(), cfg, []string{"opencode-go:glm-5.3"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.Seeded) != 0 || len(cfg.conversation.Conversation.Messages) != 1 {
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

func TestDeepSeekModelsAndCredentials(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, false)
	t.Setenv("DEEPSEEK_API_KEY", "ds-key")

	choices := provider.ModelChoices(provider.Model{}, nil)
	if len(choices) == 0 {
		t.Fatal("expected DeepSeek models")
	}
	for _, choice := range choices {
		if choice.Provider != provider.DeepSeek {
			t.Fatalf("expected only DeepSeek models with only a DeepSeek key, got %v", choice)
		}
	}
	if model := provider.DefaultModel(); model != (provider.Model{Provider: provider.DeepSeek, ID: provider.DefaultDeepSeekModel}) {
		t.Fatalf("expected the DeepSeek default, got %v", model)
	}
	t.Setenv("GOAT_MODEL", "deepseek-flash")
	if model, _ := startupModel(nil, ""); model != (provider.Model{Provider: provider.DeepSeek, ID: "deepseek-flash"}) {
		t.Fatalf("expected GOAT_MODEL to pick DeepSeek, got %v", model)
	}

	fake := testutil.NewFakeAnthropic(t)
	fake.DeepSeekModels = testutil.DeepSeekModels
	ids, err := testutil.NewDeepSeek(fake).ListModels(context.Background())
	if err != nil || strings.Join(ids, ",") != "deepseek-v4-pro,deepseek-flash" {
		t.Fatalf("expected DeepSeek's model list, got %v (%v)", ids, err)
	}
	if auth := fake.Request(0).Header.Get("Authorization"); auth != "Bearer ds-key" {
		t.Fatalf("expected the DeepSeek key on the model list, got %q", auth)
	}
}

func TestDeepSeekUnknownModelIsRefused(t *testing.T) {
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, false)
	t.Setenv("DEEPSEEK_API_KEY", "ds-key")

	fake := testutil.NewFakeAnthropic(t)
	fake.DeepSeekModels = testutil.DeepSeekModels
	cfg := &config{model: provider.Model{Provider: provider.DeepSeek, ID: "deepseek-v4-pro"}, reasoningEffort: provider.EffortHigh, providers: map[string]provider.Provider{provider.DeepSeek: testutil.NewDeepSeek(fake)}}

	err := commandModel(context.Background(), cfg, []string{"deepseek-v4-por"})
	if err == nil || !strings.Contains(err.Error(), "no model named") {
		t.Fatalf("expected a typo to be refused, got %v", err)
	}
	if err := commandModel(context.Background(), cfg, []string{"deepseek-flash"}); err != nil {
		t.Fatalf("expected a listed model to be accepted, got %v", err)
	}
}
