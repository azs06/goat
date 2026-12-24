package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/textfmt"
)

// configTest gives a test an empty config directory and clears the credentials, the
// settings config.json can set, and what the loaders remember. It returns the config
// directory.
func configTest(t *testing.T) string {
	t.Helper()
	t.Cleanup(Reset())
	return testutil.ConfigHome(t)
}

// loadAll runs the loaders in startup order.
func loadAll(t *testing.T) []string {
	t.Helper()
	warnings, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	more, err := LoadKeys()
	if err != nil {
		t.Fatal(err)
	}
	return append(warnings, more...)
}

func TestConfigFileSettingsSitBetweenTheShellAndGlobalEnv(t *testing.T) {
	dir := configTest(t)
	t.Setenv("GOAT_CODEMODE", "false")
	testutil.WriteFile(t, dir, "config.json", `{"theme": "one-dark", "code_mode": true, "auto_approve_bash": false, "auto_compact_tokens": 50000, "anthropic_fallbacks": false, "base_urls": {"anthropic": "https://proxy.example"}}`)
	testutil.WriteFile(t, dir, ".env", "GOAT_THEME=default\nGOAT_AUTO_COMPACT_TOKENS=1\n")
	loadAll(t)
	for name, want := range map[string]string{
		"GOAT_THEME":               "one-dark",
		"GOAT_CODEMODE":            "false", // the shell's
		"GOAT_AUTO_APPROVE_BASH":   "false",
		"GOAT_AUTO_COMPACT_TOKENS": "50000",
		"GOAT_ANTHROPIC_FALLBACKS": "off",
		"ANTHROPIC_BASE_URL":       "https://proxy.example",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if variableOrigin("GOAT_THEME") != "GOAT_THEME from "+textfmt.DisplayPath(filepath.Join(dir, "config.json")) {
		t.Errorf("got %q", variableOrigin("GOAT_THEME"))
	}
}

func TestGoatConfigDir(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if dir := Dir(); dir != filepath.Join(cfg, "goat") {
		t.Errorf("got %q", dir)
	}
	if path := EnvPath(); path != filepath.Join(cfg, "goat", ".env") {
		t.Errorf("got %q", path)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	home, _ := os.UserHomeDir()
	if dir := Dir(); dir != filepath.Join(home, ".config", "goat") {
		t.Errorf("got %q", dir)
	}
	if shown := textfmt.DisplayPath(filepath.Join(home, ".config", "goat", ".env")); shown != filepath.Join("~", ".config", "goat", ".env") {
		t.Errorf("got %q", shown)
	}
}

func TestGoatConfigDirIgnoresARelativeXDGConfigHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "~/cfg")
	home, _ := os.UserHomeDir()
	if dir := Dir(); dir != filepath.Join(home, ".config", "goat") {
		t.Errorf("got %q", dir)
	}
}

func TestKeyPrecedenceShellThenAuthThenGlobalEnv(t *testing.T) {
	t.Run("a shell key beats auth.json", func(t *testing.T) {
		dir := configTest(t)
		t.Setenv("OPENAI_API_KEY", "sk-shell")
		testutil.WriteFile(t, dir, "auth.json", `{"openai": {"key": "sk-auth"}}`)
		loadAll(t)
		if source, value, _ := provider.Credential(provider.OpenAI); source != "OPENAI_API_KEY" || value != "sk-shell" {
			t.Fatalf("got %s=%s", source, value)
		}
	})
	t.Run("a shell key command beats a key in auth.json", func(t *testing.T) {
		keyCommandsTest(t)
		dir := configTest(t)
		t.Setenv("OPENAI_API_KEY_COMMAND", "echo sk-shell-command")
		testutil.WriteFile(t, dir, "auth.json", `{"openai": {"key": "sk-auth"}}`)
		loadAll(t)
		if _, value, _ := provider.Credential(provider.OpenAI); value != "sk-shell-command" {
			t.Fatalf("got %s", value)
		}
	})
	t.Run("auth.json beats the global .env", func(t *testing.T) {
		dir := configTest(t)
		testutil.WriteFile(t, dir, "auth.json", `{"openai": {"key": "sk-auth"}}`)
		testutil.WriteFile(t, dir, ".env", "OPENAI_API_KEY=sk-env\nOPENAI_API_KEY_COMMAND=echo sk-env-command\n")
		loadAll(t)
		if source, value, _ := provider.Credential(provider.OpenAI); source != provider.StoredSource || value != "sk-auth" || os.Getenv("OPENAI_API_KEY") != "" {
			t.Fatalf("got %s=%s", source, value)
		}
	})
	t.Run("an auth.json key command beats a key in the global .env", func(t *testing.T) {
		keyCommandsTest(t)
		dir := configTest(t)
		testutil.WriteFile(t, dir, "auth.json", `{"openai": {"key_command": "printf 'sk-auth-command\\n'"}}`)
		testutil.WriteFile(t, dir, ".env", "OPENAI_API_KEY=sk-env\n")
		if warnings := loadAll(t); len(warnings) != 0 {
			t.Fatal(warnings)
		}
		if source, value, _ := provider.Credential(provider.OpenAI); source != provider.StoredSource || value != "sk-auth-command" || os.Getenv("OPENAI_API_KEY") != "" {
			t.Fatalf("got %s=%s", source, value)
		}
		if origin := CredentialOrigin(provider.OpenAI); !strings.HasPrefix(origin, "key from key_command in ") {
			t.Fatalf("got origin %q", origin)
		}
	})
	t.Run("the global .env still works alone", func(t *testing.T) {
		dir := configTest(t)
		testutil.WriteFile(t, dir, ".env", "OPENAI_API_KEY=sk-env\n")
		loadAll(t)
		if source, value, _ := provider.Credential(provider.OpenAI); source != "OPENAI_API_KEY" || value != "sk-env" {
			t.Fatalf("got %s=%s", source, value)
		}
	})
}
