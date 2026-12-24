package main

import (
	"context"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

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
