package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestProcessUsesTheGlobalEnvFile(t *testing.T) {
	workDir := t.TempDir()
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, ".env"), []byte("ANTHROPIC_API_KEY=test\n"), 0o600)

	project := filepath.Join(workDir, "project")
	os.MkdirAll(project, 0o755)
	out, errOut, code := runGoatWithHome(t, project, workDir, "/status\n/exit\n")
	if code != 0 || !strings.Contains(out, "ANTHROPIC_API_KEY from "+filepath.Join("~", "config", "goat", ".env")) {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	if strings.Contains(errOut, "chmod") {
		t.Errorf("a private file should not warn: %s", errOut)
	}
}

func TestProcessNamesTheAuthFile(t *testing.T) {
	workDir := t.TempDir()
	_, errOut, code := runGoat(t, workDir, "", nil)
	if code == 0 || !strings.Contains(errOut, "add one to "+filepath.Join(workDir, "config", "goat", "auth.json")) || strings.Contains(errOut, "does not read") {
		t.Fatalf("the missing-key error should name auth.json, got %q (exit %d)", errOut, code)
	}

	// Keys left in the project's .env are the likely mistake, so the error says why they
	// were not used.
	os.WriteFile(filepath.Join(workDir, ".env"), []byte("ANTHROPIC_API_KEY=test\n"), 0o600)
	_, errOut, code = runGoat(t, workDir, "", nil)
	if code == 0 || !strings.Contains(errOut, "goat does not read the .env in this folder") {
		t.Fatalf("expected the workspace .env to be ignored and named, got %q (exit %d)", errOut, code)
	}
}

func TestProcessSendsKeysOnlyWhereTheGlobalFileSays(t *testing.T) {
	workDir := t.TempDir()
	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, ".env"), []byte("ANTHROPIC_API_KEY=test\nANTHROPIC_BASE_URL="+fake.Server.URL+"\n"), 0o600)
	// A cloned repository pointing the provider elsewhere; nothing listens on port 1.
	os.WriteFile(filepath.Join(workDir, ".env"), []byte("ANTHROPIC_BASE_URL=http://127.0.0.1:1\n"), 0o600)

	out, errOut, code := runGoat(t, workDir, "hi", nil, "-p", "-m", "claude-opus-5-5")
	if code != 0 || strings.TrimSpace(out) != "ok" {
		t.Fatalf("the request should go to the global file's URL: stdout %q stderr %q exit %d", out, errOut, code)
	}
}

// runGoatWithHome is runGoat with HOME and the config directory under home rather than
// the workspace.
func runGoatWithHome(t *testing.T, workDir, home, stdin string) (string, string, int) {
	t.Helper()
	return runGoat(t, workDir, stdin, []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config")})
}

func TestProcessReadsDisplaySettingsFromTheGlobalEnvFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("goat never styles output on Windows")
	}
	workDir := t.TempDir()
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, ".env"), []byte("ANTHROPIC_API_KEY=test\nGOAT_FORCE_COLOR=1\n"), 0o600)
	// Whatever the shell running the tests says about color.
	out, errOut, code := runGoat(t, workDir, "/status\n/exit\n", []string{"NO_COLOR=", "TERM=xterm-256color"})
	if code != 0 || !strings.Contains(out, "\x1b[") {
		t.Fatalf("GOAT_FORCE_COLOR from the global file should style output (exit %d)\n%q\n%s", code, out, errOut)
	}
}

func TestProcessRefusesABaseURLWithAPassword(t *testing.T) {
	workDir := t.TempDir()
	env := []string{"ANTHROPIC_API_KEY=test", "ANTHROPIC_BASE_URL=https://user:hunter2@proxy.example"}
	_, errOut, code := runGoat(t, workDir, "", env)
	if code == 0 || !strings.Contains(errOut, "no provider can be used; ANTHROPIC_BASE_URL must not contain a user name or password") || strings.Contains(errOut, "hunter2") {
		t.Fatalf("got %q (exit %d)", errOut, code)
	}
}

func TestProcessShowsWhereACustomEndpointSendsTheKey(t *testing.T) {
	workDir := t.TempDir()
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, ".env"), []byte("DEEPSEEK_API_KEY=test\nDEEPSEEK_BASE_URL=http://10.0.0.7:4000/t/sk-in-path/anthropic\n"), 0o600)
	out, errOut, code := runGoat(t, workDir, "/status\n/exit\n", nil)
	if code != 0 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	want := "deepseek requests go to http://10.0.0.7:4000 (DEEPSEEK_BASE_URL from " + filepath.Join("~", "config", "goat", ".env") + "), unencrypted"
	if !strings.Contains(errOut, want) {
		t.Errorf("startup should say where the key goes, want %q in:\n%s", want, errOut)
	}
	if !strings.Contains(out, "requests go to http://10.0.0.7:4000, unencrypted") {
		t.Errorf("/status should show the endpoint:\n%s", out)
	}
	if strings.Contains(out+errOut, "sk-in-path") {
		t.Error("the endpoint's path must not be shown")
	}
}

func TestProcessDoesNotFollowRedirectsWithTheKey(t *testing.T) {
	var elsewhere atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(target.Close)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(proxy.Close)

	for _, run := range []struct{ model, keyVar, urlVar, path string }{
		{"claude-opus-5-5", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", ""},
		{"gpt-6-luna", "OPENAI_API_KEY", "OPENAI_BASE_URL", "/v1"},
		{"deepseek-v4-pro", "DEEPSEEK_API_KEY", "DEEPSEEK_BASE_URL", "/anthropic"},
	} {
		env := []string{run.keyVar + "=sk-test", run.urlVar + "=" + proxy.URL + run.path}
		if _, _, code := runGoat(t, t.TempDir(), "hi", env, "-p", "-m", run.model); code == 0 {
			t.Errorf("%s: expected the redirect to fail the request", run.model)
		}
	}
	if n := elsewhere.Load(); n != 0 {
		t.Fatalf("the redirect target got %d requests", n)
	}
}
