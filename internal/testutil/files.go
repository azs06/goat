package testutil

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/workspace"
)

// Chdir makes dir the working directory for the rest of the test.
func Chdir(t *testing.T, dir string) {
	t.Helper()
	previous, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working dir: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("change working dir: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previous); err != nil {
			t.Fatalf("restore working dir: %v", err)
		}
	})
}

// ConfigHome gives the test an empty config directory, and an environment with no keys,
// key commands, endpoints or settings in it. It returns goat's own directory there.
func ConfigHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, name := range append([]string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "DEEPSEEK_API_KEY", "GOAT_THEME", "GOAT_AUTO_APPROVE_BASH", "GOAT_CODEMODE", "GOAT_AUTO_COMPACT_TOKENS", "GOAT_ANTHROPIC_FALLBACKS", "OPENAI_BASE_URL", "ANTHROPIC_BASE_URL"}, provider.PresetKeyVars()...) {
		t.Setenv(name, "")
		t.Setenv(name+"_COMMAND", "")
	}
	forget := func() {
		provider.ClearStoredKeys()
		provider.ResetEntries()
	}
	forget()
	t.Cleanup(forget)
	config := filepath.Join(dir, "goat")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	return config
}

// StatePath is where goat keeps one of its files for the current directory, such as
// StatePath(t, "history.jsonl").
func StatePath(t *testing.T, name string) string {
	t.Helper()
	root, err := workspace.StateRoot()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, name)
}

// WriteFile writes a file only the user can read, as goat's own configuration must be.
func WriteFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// WritePNG returns a PNG of the given size, and writes it to path unless that is "".
func WritePNG(t *testing.T, path string, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if path != "" {
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

// GitRepo makes a git repository on the branch "trunk" the working directory for the
// rest of the test. It has one commit, a changed a.go and an untracked new.txt.
func GitRepo(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workDir := t.TempDir()
	Chdir(t, workDir)
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	run("init", "-q", "-b", "trunk")
	os.WriteFile("a.go", []byte("package a\n"), 0o644)
	run("add", ".")
	run("commit", "-q", "-m", "first")
	os.WriteFile("a.go", []byte("package a\n\nvar X = 1\n"), 0o644)
	os.WriteFile("new.txt", []byte("hi\n"), 0o644)
}
