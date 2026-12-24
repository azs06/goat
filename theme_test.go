package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
	"github.com/azs06/goat/internal/ui"
)

func TestThemeCommandSwitchesAndSaves(t *testing.T) {
	ui.IsolateThemeForTest(t)
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	configFile := filepath.Join(configDir, "goat", "config.json")
	os.MkdirAll(filepath.Dir(configFile), 0o700)
	os.WriteFile(configFile, []byte(`{"code_mode": true}`), 0o600)

	out := testutil.CaptureStdout(t, func() {
		if err := commandTheme(context.Background(), &config{}, []string{"one-dark"}); err != nil {
			t.Fatal(err)
		}
	})
	oneDark, _ := style.Builtin("one-dark")
	if style.Accent.Style() != oneDark.Style(style.Accent) || !strings.Contains(out, "Saved in") {
		t.Fatalf("expected the one-dark theme, saved:\n%s", out)
	}
	data, _ := os.ReadFile(configFile)
	if !strings.Contains(string(data), `"code_mode": true`) || !strings.Contains(string(data), `"theme": "one-dark"`) {
		t.Fatalf("expected config.json to keep its settings and gain the theme:\n%s", data)
	}
	if info, _ := os.Stat(configFile); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected config.json to keep its permissions, got %v", info.Mode().Perm())
	}
	if _, err := settings.LoadConfig(); err != nil {
		t.Fatalf("the saved config.json does not load: %v", err)
	}

	// A near miss is not applied, but named.
	style.Use(style.Default())
	err := commandTheme(context.Background(), &config{}, []string{"ondedark"})
	if err == nil || !strings.Contains(err.Error(), "did you mean one-dark?") || style.Accent.Style() != style.Default().Style(style.Accent) {
		t.Fatalf("got %v", err)
	}
	// Spelled without the hyphen, or as two words, it is one-dark.
	for _, args := range [][]string{{"onedark"}, {"One", "Dark"}} {
		style.Use(style.Default())
		testutil.CaptureStdout(t, func() {
			if err := commandTheme(context.Background(), &config{}, args); err != nil || style.Accent.Style() != oneDark.Style(style.Accent) {
				t.Fatalf("%v: got %v", args, err)
			}
		})
	}

	// Without a terminal to pick on, /theme reloads the configured theme: the saved one.
	style.Use(style.Default())
	out = testutil.CaptureStdout(t, func() {
		if err := commandTheme(context.Background(), &config{}, nil); err != nil || style.Accent.Style() != oneDark.Style(style.Accent) {
			t.Fatalf("got %v", err)
		}
	})
	if !strings.Contains(out, "Using the built-in one-dark theme") {
		t.Fatalf("got %q", out)
	}
}

func TestThemeFromTheShellIsNotSaved(t *testing.T) {
	ui.IsolateThemeForTest(t)
	t.Setenv("GOAT_THEME", "default")
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	out := testutil.CaptureStdout(t, func() {
		if err := commandTheme(context.Background(), &config{}, []string{"one-dark"}); err != nil {
			t.Fatal(err)
		}
	})
	if !strings.Contains(out, "set in your shell") || os.Getenv("GOAT_THEME") != "default" {
		t.Fatalf("got %q, GOAT_THEME=%q", out, os.Getenv("GOAT_THEME"))
	}
	if _, err := os.Stat(filepath.Join(configDir, "goat", "config.json")); err == nil {
		t.Fatal("expected nothing saved while the shell sets the theme")
	}
}

func TestProcessStaysPlainWithAColorTheme(t *testing.T) {
	out, _, code := runGoat(t, t.TempDir(), "/theme one-dark\n/status\n/exit\n", []string{"OPENAI_API_KEY=test", "GOAT_THEME=one-dark"})
	if code != 0 || strings.Contains(out, "\x1b") {
		t.Fatalf("piped output must stay plain (exit %d):\n%q", code, out)
	}
}

func TestThemeFileStaysOfferedAndBrokenOnesAreNotSaved(t *testing.T) {
	ui.IsolateThemeForTest(t)
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	file := filepath.Join(configDir, "goat", "theme.json")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte(`{"styles": {"accent": "color: red"}}`), 0o600)

	testutil.CaptureStdout(t, func() {
		if err := commandTheme(context.Background(), &config{}, []string{"one-dark"}); err != nil {
			t.Fatal(err)
		}
	})
	// With a built-in theme chosen, the file is still there to go back to.
	if _, values := ui.ThemeOptions(); len(values) != 3 || values[2] != file {
		t.Fatalf("expected the theme file offered, got %v", values)
	}
	testutil.CaptureStdout(t, func() {
		if err := ui.SwitchTheme(file); err != nil {
			t.Fatal(err)
		}
	})
	if ui.CurrentThemeSetting() != file {
		t.Fatalf("expected the file in use, got %q", ui.CurrentThemeSetting())
	}

	// A file that does not load is not switched to or saved.
	os.WriteFile(file, []byte(`{"styles":`), 0o600)
	before, _ := os.ReadFile(filepath.Join(configDir, "goat", "config.json"))
	if err := ui.SwitchTheme(file); err == nil {
		t.Fatal("expected a broken theme file to be refused")
	}
	after, _ := os.ReadFile(filepath.Join(configDir, "goat", "config.json"))
	if string(before) != string(after) {
		t.Fatalf("config.json changed:\n%s", after)
	}
}
