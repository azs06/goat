package settings

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/textfmt"
)

func TestAFailedAuthCommandLeavesTheProviderUnavailable(t *testing.T) {
	keyCommandsTest(t)
	dir := configTest(t)
	testutil.WriteFile(t, dir, "config.json", `{"providers": {"router": {"api": "openai", "base_url": "https://r.example/v1", "models": ["m"]}}}`)
	testutil.WriteFile(t, dir, "auth.json", `{"router": {"key_command": "exit 1"}, "openai": {"key_command": "exit 1"}}`)
	testutil.WriteFile(t, dir, ".env", "OPENAI_API_KEY=sk-env\n")
	if warnings := loadAll(t); len(warnings) != 2 {
		t.Fatalf("expected a warning per failed command, got %q", warnings)
	}
	for _, name := range []string{"router", provider.OpenAI} {
		if err := provider.Unavailable(name); err == nil || !strings.Contains(err.Error(), "its key_command in auth.json gave none") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if provider.DefaultModel().Provider == "router" {
		t.Fatal("a keyless default must not be picked once its key command failed")
	}
}

func TestAuthFileCommandBeatsAnEntrysOwnCommand(t *testing.T) {
	keyCommandsTest(t)
	dir := configTest(t)
	marker := filepath.Join(t.TempDir(), "entry-ran")
	testutil.WriteFile(t, dir, "config.json", `{"providers": {"proxy": {"api": "openai", "base_url": "https://p.example/v1", "key_command": "touch `+marker+`; echo entry-key"}}}`)
	testutil.WriteFile(t, dir, "auth.json", `{"proxy": {"key_command": "echo auth-key"}}`)
	loadAll(t)
	if _, value, _ := provider.Credential("proxy"); value != "auth-key" {
		t.Fatalf("got %q", value)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the entry's own command should not run when auth.json supplies the entry")
	}
}

func TestAuthFileErrorsNeverQuoteIt(t *testing.T) {
	for _, test := range []struct{ content, want string }{
		{`{"openai": {"key": "sk-SECRET", "key_command": "x"}}`, "openai needs exactly one of key, auth_token, key_command"},
		{`{"openai": {"api_key": "sk-SECRET"}}`, "openai has an unknown field"},
		{`{"openai": {"key": ""}}`, "openai.key is empty"},
		{`{"openai": {"auth_token": "SECRET"}}`, "auth_token is only for anthropic"},
		{`{"openai": 12}`, "openai must be an object"},
		{"{\n\"openai\": {\"key\": sk-SECRET}}", "line 2: not valid JSON"},
	} {
		dir := configTest(t)
		testutil.WriteFile(t, dir, "auth.json", test.content)
		_, err := loadAuthFile()
		if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "auth.json: ") {
			t.Errorf("%s: expected %q, got %v", test.content, test.want, err)
		} else if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: the error repeats the file: %v", test.content, err)
		}
	}
}

func TestAuthFileGivesAnEntryItsKey(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "config.json", `{"providers": {"router": {"api": "openai", "base_url": "https://router.example/v1"}}}`)
	testutil.WriteFile(t, dir, "auth.json", `{"router": {"key": "rk-auth"}}`)
	loadAll(t)
	if source, value, _ := provider.Credential("router"); source != provider.StoredSource || value != "rk-auth" {
		t.Fatalf("got %s=%s", source, value)
	}
}

func TestAuthFileKeysStayOutOfTheEnvironment(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "auth.json", `{"openai": {"key": "sk-from-auth"}, "deepseek": "ds-from-auth", "anthropic": {"auth_token": "tok-from-auth"}}`)
	if warnings := loadAll(t); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	for _, name := range []string{provider.OpenAI, provider.DeepSeek, provider.Anthropic} {
		if source := provider.CredentialSource(name); source != provider.StoredSource {
			t.Errorf("%s: got source %q", name, source)
		}
	}
	if _, value, token := provider.Credential(provider.Anthropic); value != "tok-from-auth" || !token {
		t.Errorf("expected Anthropic's auth token, got %q token=%v", value, token)
	}
	for _, entry := range os.Environ() {
		if strings.Contains(entry, "from-auth") {
			t.Fatalf("a key from auth.json reached the environment: %s", strings.SplitN(entry, "=", 2)[0])
		}
	}
	if origin := CredentialOrigin(provider.OpenAI); origin != "key from "+textfmt.DisplayPath(filepath.Join(dir, "auth.json")) {
		t.Errorf("got origin %q", origin)
	}
}

func TestAuthFileWarnsAboutUnknownProvidersAndOpenPermissions(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "auth.json", `{"gone": {"key": "x"}, "sk-SECRET-pasted": "y"}`)
	os.Chmod(filepath.Join(dir, "auth.json"), 0o644)
	warnings, err := loadAuthFile()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(warnings, "\n")
	// File modes mean nothing on Windows, so there it has only the name to warn about.
	if strings.Contains(joined, "open to other users") == (runtime.GOOS == "windows") || !strings.Contains(joined, `the name "gone" is not a provider`) || strings.Contains(joined, "SECRET") {
		t.Fatalf("got %q", warnings)
	}
}

func TestEntriesSharingABuiltInKeyFollowAuthFile(t *testing.T) {
	t.Run("the built-in's key in auth.json reaches the entry", func(t *testing.T) {
		dir := configTest(t)
		testutil.WriteFile(t, dir, "config.json", `{"providers": {"work": {"api": "openai", "base_url": "https://w.example/v1", "key_env": "OPENAI_API_KEY"}}}`)
		testutil.WriteFile(t, dir, "auth.json", `{"openai": {"key": "sk-auth"}}`)
		testutil.WriteFile(t, dir, ".env", "OPENAI_API_KEY=sk-env\n")
		loadAll(t)
		for _, name := range []string{provider.OpenAI, "work"} {
			if _, value, _ := provider.Credential(name); value != "sk-auth" {
				t.Errorf("%s: got %q", name, value)
			}
		}
	})
	t.Run("the entry's key in auth.json leaves the built-in its .env key", func(t *testing.T) {
		dir := configTest(t)
		testutil.WriteFile(t, dir, "config.json", `{"providers": {"work": {"api": "openai", "base_url": "https://w.example/v1", "key_env": "OPENAI_API_KEY"}}}`)
		testutil.WriteFile(t, dir, "auth.json", `{"work": {"key": "sk-work"}}`)
		testutil.WriteFile(t, dir, ".env", "OPENAI_API_KEY=sk-env\n")
		loadAll(t)
		if _, value, _ := provider.Credential(provider.OpenAI); value != "sk-env" {
			t.Errorf("openai: got %q", value)
		}
		if _, value, _ := provider.Credential("work"); value != "sk-work" {
			t.Errorf("work: got %q", value)
		}
	})
}

func TestWriteAuthKeyCreatesAPrivateFile(t *testing.T) {
	dir := configTest(t)
	os.RemoveAll(dir)
	path := filepath.Join(dir, "auth.json")
	if err := WriteAuthKey(path, provider.OpenAI, "sk-test-<&>"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for target, want := range map[string]os.FileMode{path: 0o600, dir: 0o700} {
			if info, err := os.Stat(target); err != nil || info.Mode().Perm() != want {
				t.Fatalf("%s: mode %v, err %v; want %v", target, info.Mode().Perm(), err, want)
			}
		}
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{\n  \"openai\": {\n    \"key\": \"sk-test-<&>\"\n  }\n}\n" {
		t.Fatalf("got %q", data)
	}
	if warnings := loadAll(t); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	if source, value, _ := provider.Credential(provider.OpenAI); source != provider.StoredSource || value != "sk-test-<&>" {
		t.Fatalf("the written file did not load back: %s", source)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(dir, ".auth-*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v", leftovers)
	}
}

func TestWriteAuthKeyFollowsALinkToAMissingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	dir := configTest(t)
	target := filepath.Join(t.TempDir(), "dotfiles", "auth.json")
	link := filepath.Join(dir, "auth.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuthKey(link, provider.OpenAI, "sk-new"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("target: %v", err)
	}
}

func TestWriteAuthKeyFollowsASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	dir := configTest(t)
	target := filepath.Join(t.TempDir(), "dotfiles-auth.json")
	os.WriteFile(target, []byte(`{"deepseek": "ds"}`), 0o600)
	link := filepath.Join(dir, "auth.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuthKey(link, provider.OpenAI, "sk-new"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if data, _ := os.ReadFile(target); !strings.Contains(string(data), "sk-new") || !strings.Contains(string(data), `"deepseek": "ds"`) {
		t.Fatalf("got %s", data)
	}
}

func TestWriteAuthKeyKeepsTheRestOfTheFile(t *testing.T) {
	dir := configTest(t)
	path := filepath.Join(dir, "auth.json")
	testutil.WriteFile(t, dir, "auth.json", `{"$comment": "mine", "anthropic": {"key_command": "op read x"}, "openai": "sk-old", "deepseek": {"key": "ds"}}`)
	if err := WriteAuthKey(path, provider.OpenAI, "sk-new"); err != nil {
		t.Fatal(err)
	}
	if err := WriteAuthKey(path, "openrouter", "or-new"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	want := `{
  "$comment": "mine",
  "anthropic": {
    "key_command": "op read x"
  },
  "openai": {
    "key": "sk-new"
  },
  "deepseek": {
    "key": "ds"
  },
  "openrouter": {
    "key": "or-new"
  }
}
`
	if string(data) != want {
		t.Fatalf("got\n%s", data)
	}
	if kind, err := AuthEntryKind(path, provider.Anthropic); kind != "key_command" || err != nil {
		t.Fatalf("anthropic: %q, %v", kind, err)
	}
	if kind, _ := AuthEntryKind(path, "gemini"); kind != "" {
		t.Fatalf("gemini: %q", kind)
	}
}

func TestWriteAuthKeyRefusesABrokenFileWithoutQuotingIt(t *testing.T) {
	dir := configTest(t)
	path := filepath.Join(dir, "auth.json")
	broken := `{"openai": "sk-SECRET-1",` + "\n" + `"deepseek": sk-SECRET-2}`
	testutil.WriteFile(t, dir, "auth.json", broken)
	err := WriteAuthKey(path, provider.OpenAI, "sk-new")
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("got %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != broken {
		t.Fatal("a broken file was changed")
	}
}
