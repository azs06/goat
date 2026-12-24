package settings

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/testutil"
)

func TestAStoredAnthropicKeyIgnoresTheSDKsEnvironment(t *testing.T) {
	configTest(t)
	var header http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"data":[],"has_more":false}`)
	}))
	t.Cleanup(server.Close)
	t.Setenv("ANTHROPIC_BASE_URL", server.URL)
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "Authorization: Bearer other-token")
	provider.StoreKey(provider.Anthropic, "sk-ant-stored", false)
	if _, err := provider.NewAnthropic().ListModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	if header.Get("X-Api-Key") != "sk-ant-stored" || header.Get("Authorization") != "" {
		t.Fatalf("expected only the stored key, got %v", header)
	}
}

func TestConfigFileErrorsNameTheLineAndNeverAKey(t *testing.T) {
	for _, test := range []struct{ content, want string }{
		{`{"openai_api_key": "sk-SECRET"}`, `line 1: config.json has a field for a key "openai_api_key"; keys go in auth.json`},
		{"{\n  \"sk-proj-SECRET\": 1\n}", "line 2: config.json has a field for a key; keys go in auth.json"},
		{`{"colour": "red"}`, `an unknown field "colour"`},
		{`{"theme": "solarized"}`, "theme must be a built-in theme (default, one-dark) or the full path"},
		{`{"theme": "ondedark"}`, "full path of a theme file; did you mean one-dark?"},
		{`{"code_mode": "yes"}`, "code_mode must be true or false"},
		{`{"auto_compact_tokens": -5}`, "auto_compact_tokens must be a whole number above 0"},
		{`{"effort": "turbo"}`, "effort must be one of"},
		{`{"base_urls": {"anthropic": "https://me:SECRET@x.example"}}`, "base_urls.anthropic must not contain a user name or password"},
		{`{"base_urls": {"gemini": "https://x.example"}}`, "it takes openai, anthropic and deepseek"},
		{"{\n  \"theme\": \"one-dark\",\n  \"providers\": {\n    \"local\": {\"api\": \"openai\"}\n  }\n}", "line 4: local needs a base_url"},
		{`{"theme": "one-dark", "theme": "default"}`, `a name "theme" appears twice`},
		{"{\"theme\": sk-SECRET}", "line 1: not valid JSON"},
	} {
		dir := configTest(t)
		testutil.WriteFile(t, dir, "config.json", test.content)
		_, _, err := loadConfigFile()
		if err == nil || !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "config.json: ") {
			t.Errorf("%s: expected %q, got %v", test.content, test.want, err)
		} else if strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: the error repeats the file: %v", test.content, err)
		}
	}
}

func TestEntryMessagesNameTheirFile(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "config.json", `{"providers": {"broken": {"api": "openai", "base_url": "https://b.example/v1", "key_command": "exit 1"}}}`)
	keyCommandsTest(t)
	loadAll(t)
	if err := provider.Unavailable("broken"); err == nil || !strings.Contains(err.Error(), "key_command in config.json gave none") {
		t.Fatalf("got %v", err)
	}
	if err := provider.Unavailable("nope"); err == nil || strings.Contains(err.Error(), "providers.json") {
		t.Fatalf("got %v", err)
	}
}

func TestJSONFilesMayBeEmptyAndRefuseNull(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "config.json", "  \n")
	testutil.WriteFile(t, dir, "auth.json", "")
	if warnings := loadAll(t); len(warnings) != 0 {
		t.Fatalf("got %q", warnings)
	}
	testutil.WriteFile(t, dir, "config.json", `{"auto_approve_bash": null}`)
	if _, _, err := loadConfigFile(); err == nil || !strings.Contains(err.Error(), "auto_approve_bash must be true or false") {
		t.Fatalf("got %v", err)
	}
}

func TestNestedConfigErrorsNameTheFilesLine(t *testing.T) {
	for _, test := range []struct{ content, want string }{
		{"{\n  \"theme\": \"one-dark\",\n  \"base_urls\": {\n    \"anthropic\": \"https://a.example\",\n    \"mistral\": \"https://m.example\"\n  }\n}", "line 5: base_urls has a provider"},
		{"{\n  \"providers\":\n  {\n    \"x\": {\"api\": \"openai\", \"base_url\": \"https://x.example\"},\n    \"x\": {\"api\": \"openai\", \"base_url\": \"https://y.example\"}\n  }\n}", `line 5: a name "x" appears twice`},
	} {
		dir := configTest(t)
		testutil.WriteFile(t, dir, "config.json", test.content)
		if _, _, err := loadConfigFile(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("expected %q, got %v", test.want, err)
		}
	}
}

func TestProvidersMayNotBeDefinedInBothFiles(t *testing.T) {
	dir := configTest(t)
	testutil.WriteFile(t, dir, "config.json", `{"providers": {"local": {"api": "openai", "base_url": "http://localhost:1/v1"}}}`)
	testutil.WriteFile(t, dir, "providers.json", `{"local": {"api": "openai", "base_url": "http://localhost:2/v1"}}`)
	entries, _, err := loadConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := loadProviderEntries(entries); err == nil || !strings.Contains(err.Error(), "local, which config.json's providers define too") {
		t.Fatalf("got %v", err)
	}
}
