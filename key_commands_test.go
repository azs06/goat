package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/testutil"
)

func TestProcessSendsTheKeyFromACommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test command is sh")
	}
	workDir := t.TempDir()
	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	config := filepath.Join(workDir, "config", "goat")
	os.MkdirAll(config, 0o700)
	os.WriteFile(filepath.Join(config, ".env"), []byte("ANTHROPIC_API_KEY_COMMAND=\"printf 'sk-ant-from-command\\\\n'\"\nANTHROPIC_BASE_URL="+fake.Server.URL+"\n"), 0o600)
	out, errOut, code := runGoat(t, workDir, "hi", nil, "-p", "-m", "claude-opus-5-5")
	if code != 0 || strings.TrimSpace(out) != "ok" {
		t.Fatalf("stdout %q stderr %q exit %d", out, errOut, code)
	}
	if key := fake.Request(0).Header.Get("X-Api-Key"); key != "sk-ant-from-command" {
		t.Errorf("the request carried %q", key)
	}
}

func TestProcessExplainsAFailedKeyCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test command is sh")
	}
	_, errOut, code := runGoat(t, t.TempDir(), "", []string{"OPENAI_API_KEY_COMMAND=exit 7"})
	if code == 0 || !strings.Contains(errOut, "OPENAI_API_KEY_COMMAND failed: exit status 7") || !strings.Contains(errOut, "no API key found") {
		t.Fatalf("got %q (exit %d)", errOut, code)
	}
}

func TestProcessKeepsPipedInputFromAKeyCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test command is sh")
	}
	workDir := t.TempDir()
	fake := testutil.NewFakeAnthropic(t, testutil.NewSSE("msg_1").Text("ok").Stop("end_turn", ""))
	// cat would swallow the piped prompt if the command shared goat's input.
	env := []string{"ANTHROPIC_API_KEY_COMMAND=cat >/dev/null; echo sk-test", "ANTHROPIC_BASE_URL=" + fake.Server.URL}
	out, errOut, code := runGoat(t, workDir, "what is 2+2", env, "-p", "-m", "claude-opus-5-5")
	if code != 0 || strings.TrimSpace(out) != "ok" || !strings.Contains(fake.Request(0).Raw, "what is 2+2") {
		t.Fatalf("stdout %q stderr %q exit %d", out, errOut, code)
	}
}

func TestProcessKeepsKeyCommandErrorsOffARedirectedStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test command is sh")
	}
	// runGoat captures stderr, so it is not a terminal, as when it goes to a log.
	_, errOut, _ := runGoat(t, t.TempDir(), "", []string{"OPENAI_API_KEY_COMMAND=echo sk-FAKE-SECRET >&2; exit 1"})
	if strings.Contains(errOut, "FAKE-SECRET") || !strings.Contains(errOut, "OPENAI_API_KEY_COMMAND failed") {
		t.Fatalf("got %q", errOut)
	}
}
