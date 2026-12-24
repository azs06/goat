package app

import (
	"testing"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

// chdirForTest makes dir the working directory for the rest of the test, with no
// conversation going on in it.
func chdirForTest(t *testing.T, dir string) {
	t.Helper()
	testutil.Chdir(t, dir)
	testutil.Set(t, &history.ActiveConversationID, "")
}

// captureTerminal returns everything fn writes to the terminal, tool calls included.
func captureTerminal(t *testing.T, fn func()) string {
	t.Helper()
	return testutil.CaptureTerminal(t, fn, &ui.ActivityOut)
}

// settingsTest gives a test its own config directory, with no settings loaded, and
// returns goat's directory in it.
func settingsTest(t *testing.T) string {
	t.Helper()
	t.Cleanup(settings.Reset())
	return testutil.ConfigHome(t)
}

// newModelTestConfig is a session on the model current, with the given providers.
func newModelTestConfig(t *testing.T, current provider.Model, providers ...*testutil.FakeProvider) *config {
	t.Helper()
	cfg := &config{model: current, reasoningEffort: provider.EffortMedium, providers: map[string]provider.Provider{}}
	for _, p := range providers {
		cfg.providers[p.ProviderName] = p
	}
	return cfg
}

// newTestConfig is a session in a workspace of its own, on Claude Opus 5.5 through p.
func newTestConfig(t *testing.T, p provider.Provider) *config {
	t.Helper()
	workDir := t.TempDir()
	chdirForTest(t, workDir)
	testutil.SetCredentials(t, false, true)
	return &config{
		model:           provider.Model{Provider: provider.Anthropic, ID: "claude-opus-5-5"},
		reasoningEffort: provider.EffortMedium,
		providers:       map[string]provider.Provider{provider.Anthropic: p},
		approver:        &ui.Approver{},
	}
}
