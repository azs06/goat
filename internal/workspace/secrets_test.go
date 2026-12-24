package workspace

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
)

func TestSecretFilesAreClosedToFileTools(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	for name, content := range map[string]string{".env": "OPENAI_API_KEY=sk-secret\n", ".env.local": "TOKEN=sk-local\n", ".env.example": "OPENAI_API_KEY=\n", "notes.txt": "sk-secret is not here\n"} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{".env", ".env.local", "./.ENV", "sub/../.env"} {
		if _, err := readFile(name); err == nil || !strings.Contains(err.Error(), "credentials") {
			t.Errorf("%s: expected the file to be refused, got %v", name, err)
		}
	}
	if _, err := readFile(".env.example"); err != nil {
		t.Errorf("expected .env.example to stay readable, got %v", err)
	}
	if err := os.Symlink(".env", "innocent.txt"); err == nil {
		if _, err := readFile("innocent.txt"); err == nil {
			t.Error("expected a symlink to .env to be refused")
		}
	}

	matches, _, err := grepFiles(".", "sk-", false, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range matches {
		if strings.HasPrefix(match, ".env") {
			t.Errorf("expected grep to skip secret files, got %q", match)
		}
	}
}

func TestRunBashDoesNotInheritCredentials(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	t.Setenv("OPENAI_API_KEY", "sk-openai")
	t.Setenv("SOME_SERVICE_API_KEY", "sk-other")
	t.Setenv("FROM_DOTENV", "dotenv-value")
	t.Setenv("GOAT_HARMLESS", "visible")
	dotenvKeys["FROM_DOTENV"] = true
	t.Cleanup(func() { delete(dotenvKeys, "FROM_DOTENV") })

	output, err := RunBash(context.Background(), "env", ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sk-openai", "sk-other", "dotenv-value"} {
		if strings.Contains(output, secret) {
			t.Errorf("expected %s to be scrubbed from the command environment", secret)
		}
	}
	if !strings.Contains(output, "GOAT_HARMLESS=visible") {
		t.Error("expected ordinary variables to be passed on")
	}
}

func TestKeyCommandsAreHiddenFromCommands(t *testing.T) {
	env := CommandEnvironment([]string{"OPENAI_API_KEY_COMMAND=echo sk-literal", "ANTHROPIC_AUTH_TOKEN_COMMAND=op read x", "MY_SERVICE_API_KEY_COMMAND=x", "BUILD_COMMAND=make"})
	if !slices.Equal(env, []string{"BUILD_COMMAND=make"}) {
		t.Errorf("got %q", env)
	}
}

func TestBaseURLsAreHiddenFromCommands(t *testing.T) {
	env := CommandEnvironment([]string{"OPENAI_BASE_URL=https://proxy.example/t/FAKE/v1", "anthropic_base_url=https://p", "SITE_URL=https://x"})
	if !slices.Equal(env, []string{"SITE_URL=https://x"}) {
		t.Errorf("got %q", env)
	}
}

func TestEntryKeysAreHiddenFromCommands(t *testing.T) {
	registerEntries(t, `{"proxy": {"api": "anthropic", "base_url": "https://p.example", "key_env": "WORK_LLM"},
		"router": {"api": "openai", "base_url": "https://router.example/v1", "key_command": "x"}}`)
	env := CommandEnvironment([]string{"WORK_LLM=secret", "WORK_LLM_COMMAND=op read x", "GOAT_PROVIDER_ROUTER_KEY=secret", "PATH=/bin"})
	if !slices.Equal(env, []string{"PATH=/bin"}) {
		t.Fatalf("got %q", env)
	}
}

func TestEntryKeysAreHiddenWhateverTheirCase(t *testing.T) {
	registerEntries(t, `{"proxy": {"api": "anthropic", "base_url": "https://p.example", "key_env": "WORK_LLM"}}`)
	if env := CommandEnvironment([]string{"work_llm=secret", "PATH=/bin"}); !slices.Equal(env, []string{"PATH=/bin"}) {
		t.Fatalf("got %q", env)
	}
}

// registerEntries registers provider entries for one test.
func registerEntries(t *testing.T, json string) {
	t.Helper()
	entries, err := provider.ParseEntries([]byte(json))
	if err != nil {
		t.Fatal(err)
	}
	provider.RegisterEntries(entries)
	t.Cleanup(provider.ResetEntries)
}
