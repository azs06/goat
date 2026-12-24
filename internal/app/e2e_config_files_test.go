package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProcessUsesTheJSONFiles(t *testing.T) {
	var gotKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("Authorization")
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"pong\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	workDir := t.TempDir()
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, "config.json"), []byte(`{"theme": "one-dark", "model": "router:m", "providers": {"router": {"api": "openai", "base_url": "`+server.URL+`/v1"}}}`), 0o600)
	os.WriteFile(filepath.Join(config, "auth.json"), []byte(`{"router": {"key": "rk-auth"}}`), 0o600)

	out, errOut, code := runGoat(t, workDir, "ping", nil, "-p")
	if code != 0 || strings.TrimSpace(out) != "pong" || gotKey != "Bearer rk-auth" {
		t.Fatalf("exit %d, key %q\n%s\n%s", code, gotKey, out, errOut)
	}
	out, _, _ = runGoat(t, workDir, "/status\n/exit\n", nil)
	if !strings.Contains(out, "router:m") || !strings.Contains(out, "available (key from "+filepath.Join("~", "config", "goat", "auth.json")) {
		t.Fatalf("expected the model from config.json and the key from auth.json:\n%s", out)
	}
}

func TestConfigFileModelErrorsNeverRepeatIt(t *testing.T) {
	workDir := t.TempDir()
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, "config.json"), []byte(`{"model": "sk-proj-SECRET"}`), 0o600)
	_, errOut, _ := runGoat(t, workDir, "/exit\n", []string{"OPENAI_API_KEY=test"})
	if !strings.Contains(errOut, "ignoring the model in config.json") || strings.Contains(errOut, "SECRET") {
		t.Fatalf("got %q", errOut)
	}

	os.WriteFile(filepath.Join(config, "config.json"), []byte(`{"model": "anthropic:claude-opus-5-5"}`), 0o600)
	_, errOut, _ = runGoat(t, workDir, "/exit\n", []string{"OPENAI_API_KEY=test"})
	if !strings.Contains(errOut, "ignoring the model in config.json: anthropic models need") {
		t.Fatalf("a configured model without a key should be mentioned, got %q", errOut)
	}
}
