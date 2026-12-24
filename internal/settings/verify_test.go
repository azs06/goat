package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/azs06/goat/internal/testutil"
)

// verifyConfigTest gives a test a config directory and a workspace, with verification
// settings cleared.
func verifyConfigTest(t *testing.T) (configDir, workDir string) {
	t.Helper()
	configDir = configTest(t)
	t.Setenv("GOAT_VERIFY", "")
	t.Setenv("GOAT_VERIFY_TIMEOUT", "")
	workDir = t.TempDir()
	testutil.Chdir(t, workDir)
	return configDir, workDir
}

func TestSameDirectory(t *testing.T) {
	dir := t.TempDir()
	if !sameDirectory(dir, dir+string(filepath.Separator)) {
		t.Error("a directory should match itself")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err == nil && !sameDirectory(link, dir) {
		t.Error("a symbolic link should match its target")
	}
	if sameDirectory(dir, t.TempDir()) {
		t.Error("two directories should not match")
	}

	// A path that does not exist matches only its own spelling, whatever the system:
	// on a case-sensitive volume /code/App and /code/app are different workspaces.
	gone := filepath.Join(dir, "Gone", "App")
	if !sameDirectory(gone, gone) {
		t.Error("a missing path should match itself")
	}
	if sameDirectory(gone, filepath.Join(dir, "Gone", "app")) || sameDirectory(gone, filepath.Join(dir, "gone", "App")) {
		t.Error("a missing path must not match another spelling")
	}

	// Two spellings of one existing directory match only where the volume ignores case.
	upper := filepath.Join(dir, "Work")
	os.Mkdir(upper, 0o755)
	lower := filepath.Join(dir, "work")
	_, err := os.Stat(lower)
	ignoresCase := err == nil
	if sameDirectory(upper, lower) != ignoresCase {
		t.Errorf("Work and work should match only on a case-insensitive volume (ignores case: %v)", ignoresCase)
	}
	if !ignoresCase {
		os.Mkdir(lower, 0o755)
		if sameDirectory(upper, lower) {
			t.Error("Work and work are different directories here")
		}
	}
}

func TestVerifyCommandComesFromConfigJSONByWorkspace(t *testing.T) {
	configDir, workDir := verifyConfigTest(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	testutil.WriteFile(t, configDir, "config.json", `{
  "verify": {
    "`+filepath.ToSlash(workDir)+`": "go vet ./... && go test ./...",
    "~/elsewhere": "npm test"
  },
  "verify_timeout": 90
}`)
	if _, _, err := loadConfigFile(); err != nil {
		t.Fatal(err)
	}
	command, source := VerifyCommand()
	if command != "go vet ./... && go test ./..." || !strings.Contains(source, "config.json") {
		t.Fatalf("got %q from %q", command, source)
	}
	if commands := snapshotVerifyCommands(); commands[filepath.Join(home, "elsewhere")] != "npm test" {
		t.Errorf("expected ~ to stand for the home directory: %v", commands)
	}
	if VerifyTimeout() != 90*time.Second {
		t.Errorf("got timeout %s", VerifyTimeout())
	}

	// The shell's GOAT_VERIFY applies everywhere and wins; "off" turns it off.
	t.Setenv("GOAT_VERIFY", "make check")
	if command, source := VerifyCommand(); command != "make check" || source != "GOAT_VERIFY from the shell" {
		t.Errorf("got %q from %q", command, source)
	}
	t.Setenv("GOAT_VERIFY", "off")
	if command, _ := VerifyCommand(); command != "" {
		t.Errorf("GOAT_VERIFY=off should turn verification off, got %q", command)
	}

	// Another workspace has none.
	t.Setenv("GOAT_VERIFY", "")
	testutil.Chdir(t, t.TempDir())
	if command, _ := VerifyCommand(); command != "" {
		t.Errorf("another workspace got %q", command)
	}
}

func TestVerifyCommandsAreSafeToShare(t *testing.T) {
	_, workDir := verifyConfigTest(t)
	testutil.Hammer(
		func(i int) { setVerifyCommands(map[string]string{workDir: "make test", "/elsewhere": "npm test"}) },
		func(int) { VerifyCommand() },
		func(int) { lookupVerifyCommand(workDir) },
		func(int) { _ = snapshotVerifyCommands() },
	)
	if command, _ := VerifyCommand(); command != "make test" {
		t.Fatalf("got %q", command)
	}
}

func TestVerifySettingErrors(t *testing.T) {
	for _, test := range []struct{ content, want string }{
		{`{"verify": "go test ./..."}`, "verify must be an object"},
		{`{"verify": {"relative/dir": "go test"}}`, "full path"},
		{`{"verify": {"/abs": ""}}`, "must be a command"},
		{"{\"verify\": {\n\"/abs\": 3}}", "line 2"},
		{`{"verify_timeout": 0}`, "verify_timeout must be a whole number"},
	} {
		configDir, _ := verifyConfigTest(t)
		testutil.WriteFile(t, configDir, "config.json", test.content)
		if _, _, err := loadConfigFile(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: expected %q, got %v", test.content, test.want, err)
		}
	}
}
