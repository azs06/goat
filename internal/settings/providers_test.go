package settings

import (
	"os"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestAnEntrySharingABuiltInKeyKeepsTheShellsChoice(t *testing.T) {
	testutil.RegisterEntries(t, `{"corp": {"api": "anthropic", "base_url": "https://corp.example", "key_env": "ANTHROPIC_API_KEY"}}`)
	for range 20 {
		_, global := envFilesTest(t, "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN")
		t.Setenv("ANTHROPIC_AUTH_TOKEN", "shell-token")
		os.WriteFile(global, []byte("ANTHROPIC_API_KEY=file-key\n"), 0o600)
		if _, err := loadGlobalEnv(); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("ANTHROPIC_API_KEY") != "" {
			t.Fatal("the shell's Anthropic token should keep the file's key out, whichever provider owns it")
		}
	}
}

func TestAnEntrysFailingKeyCommandIsNamed(t *testing.T) {
	keyCommandsTest(t)
	testutil.RegisterEntries(t, `{"router": {"api": "openai", "base_url": "https://router.example/v1", "key_command": "echo sk-SECRET >&2; exit 3"}}`)
	t.Setenv("GOAT_PROVIDER_ROUTER_KEY", "")
	warnings := runKeyCommands()
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "router's key_command failed") || strings.Contains(warnings[0], "SECRET") {
		t.Fatalf("got %q", warnings)
	}
}

func TestAnEntrysKeyCommandFillsItsKey(t *testing.T) {
	keyCommandsTest(t)
	testutil.RegisterEntries(t, `{"router": {"api": "openai", "base_url": "https://router.example/v1", "key_command": "printf 'rk-from-command\\n'"}}`)
	t.Setenv("GOAT_PROVIDER_ROUTER_KEY", "")
	if warnings := runKeyCommands(); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	if os.Getenv("GOAT_PROVIDER_ROUTER_KEY") != "rk-from-command" || !provider.Available("router") {
		t.Fatal("the key command should make the entry available")
	}
	if origin := CredentialOrigin("router"); !strings.Contains(origin, "key_command in ") {
		t.Fatalf("got origin %q", origin)
	}
}

func TestNoProviderMessageNamesAnEntrysMissingKey(t *testing.T) {
	for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "DEEPSEEK_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(name, "")
	}
	testutil.RegisterEntries(t, `{"openrouter": {"api": "openai", "base_url": "https://openrouter.ai/api/v1", "key_env": "OPENROUTER_API_KEY"}}`)
	if got := NoKeyMessage(); !strings.Contains(got, "openrouter models need OPENROUTER_API_KEY") {
		t.Fatalf("got %q", got)
	}
}

func TestPresetNamesDoNotTakeAnEntrysModel(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "config.json", `{"providers": {"ollama": {"api": "openai", "base_url": "http://localhost:11434/v1", "models": ["mistral:7b"]}}}`)
	loadAll(t)
	if model, err := provider.ResolveModel("mistral:7b"); err != nil || model.Provider != "ollama" {
		t.Fatalf("got %v, %v", model, err)
	}
	if model, err := provider.ResolveModel("mistral:mistral-large-latest"); err != nil || model.Provider != "mistral" {
		t.Fatalf("got %v, %v", model, err)
	}
}
