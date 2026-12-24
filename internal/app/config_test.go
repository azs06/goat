package app

import (
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/testutil"
)

func TestProviderCacheIsSafeToShare(t *testing.T) {
	c := &config{providers: map[string]provider.Provider{provider.OpenAI: nil}}
	testutil.Hammer(
		func(int) {
			if _, err := c.provider(provider.OpenAI); err != nil {
				t.Error(err)
			}
		},
		func(int) { c.cachedProvider(provider.DeepSeek) },
		func(int) { c.forgetProviders(func(name string) bool { return name == provider.DeepSeek }) },
	)
	if _, cached := c.providers[provider.OpenAI]; !cached {
		t.Fatal("expected the cached client to stay")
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

func TestConfigFileModelIsADefaultNotAnOverride(t *testing.T) {
	settingsTest(t)
	t.Setenv("OPENAI_API_KEY", "sk")
	t.Setenv("ANTHROPIC_API_KEY", "sk")
	t.Setenv("GOAT_MODEL", "")
	t.Setenv("GOAT_EFFORT", "")
	settings.Startup.Model, settings.Startup.Effort = "anthropic:claude-sonnet-5-5", "high"
	if model, source := startupModel(&history.Session{Model: "openai:gpt-6-luna"}, ""); model.String() != "openai:gpt-6-luna" || source != "saved session" {
		t.Fatalf("the saved session should win, got %s from %s", model, source)
	}
	if model, source := startupModel(nil, ""); model.String() != "anthropic:claude-sonnet-5-5" || source != "config.json" {
		t.Fatalf("got %s from %s", model, source)
	}
	if effort := startupEffort(&history.Session{Effort: "low"}, ""); effort != "low" {
		t.Fatalf("got %s", effort)
	}
	if effort := startupEffort(nil, ""); effort != "high" {
		t.Fatalf("got %s", effort)
	}
}
