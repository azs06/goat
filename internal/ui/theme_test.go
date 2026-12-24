package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/testutil"
)

func TestApplyThemeLoadsGoatTheme(t *testing.T) {
	t.Cleanup(func() { style.Use(style.Default()) })
	path := filepath.Join(t.TempDir(), "theme.json")
	if err := os.WriteFile(path, []byte(`{"styles": {"accent": "color: red; font-weight: bold"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOAT_THEME", path)
	if got := ApplyTheme(); got != path {
		t.Fatalf("applyTheme() = %q, want %q", got, path)
	}
	if !style.Accent.Style().Bold || style.Muted.Style() != style.Default().Style(style.Muted) {
		t.Fatalf("theme not layered over the default: accent=%+v", style.Accent.Style())
	}

	// A broken file falls back to the built-in theme.
	if err := os.WriteFile(path, []byte(`{"styles":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ApplyTheme(); got != "" || style.Accent.Style() != style.Default().Style(style.Accent) {
		t.Fatalf("broken theme: applyTheme() = %q, accent=%+v", got, style.Accent.Style())
	}
}

func TestGoatThemeNamesABuiltinTheme(t *testing.T) {
	t.Cleanup(func() { style.Use(style.Default()) })
	t.Setenv("GOAT_THEME", "one-dark")
	oneDark, _ := style.Builtin("one-dark")
	if got := ApplyTheme(); got != "the built-in one-dark theme" || style.Accent.Style() != oneDark.Style(style.Accent) {
		t.Fatalf("applyTheme() = %q", got)
	}
	t.Setenv("GOAT_THEME", "One Dark")
	if got := ApplyTheme(); got != "the built-in one-dark theme" {
		t.Fatalf("applyTheme() = %q", got)
	}
}

func TestThemeFileUnderHomeIsSavedWithTilde(t *testing.T) {
	IsolateThemeForTest(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	file := filepath.Join(home, "dotfiles", "goat-theme.json")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte(`{"styles": {}}`), 0o600)
	testutil.CaptureStdout(t, func() {
		if err := SwitchTheme(file); err != nil {
			t.Fatal(err)
		}
	})
	data, _ := os.ReadFile(filepath.Join(home, ".config", "goat", "config.json"))
	if !strings.Contains(string(data), `"theme": "~/dotfiles/goat-theme.json"`) {
		t.Fatalf("got %s", data)
	}
}

func TestThemeOptionsMarkTheThemeInUse(t *testing.T) {
	IsolateThemeForTest(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GOAT_THEME", "one-dark")
	ApplyTheme()
	options, values := ThemeOptions()
	if len(options) != 2 || values[1] != "one-dark" || !options[1].Current || options[0].Current {
		t.Fatalf("got %+v %v", options, values)
	}

	// A theme file of one's own is offered too, and is in use without GOAT_THEME.
	t.Setenv("GOAT_THEME", "")
	path, _ := themePath()
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"styles": {}}`), 0o600)
	ApplyTheme()
	options, values = ThemeOptions()
	if len(options) != 3 || values[2] != path || !options[2].Current || options[0].Current {
		t.Fatalf("got %+v %v", options, values)
	}
}

func TestThemePathUsesXDGConfigHome(t *testing.T) {
	t.Setenv("GOAT_THEME", "")
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if path, explicit := themePath(); path != filepath.Join(cfg, "goat", "theme.json") || explicit {
		t.Fatalf("themePath() = %q, %v", path, explicit)
	}
}

func TestThemePickerFollowsWhatIsOnScreen(t *testing.T) {
	IsolateThemeForTest(t)
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)

	// A theme file config.json named at startup stays offered after a built-in theme
	// is chosen.
	mine := filepath.Join(t.TempDir(), "mine.json")
	os.WriteFile(mine, []byte(`{"styles": {"accent": "color: red"}}`), 0o600)
	settings.SetVariable("GOAT_THEME", mine, "config.json")
	ApplyTheme()
	if CurrentThemeSetting() != mine {
		t.Fatalf("got %q", CurrentThemeSetting())
	}
	testutil.CaptureStdout(t, func() {
		if err := SwitchTheme("one-dark"); err != nil {
			t.Fatal(err)
		}
	})
	if _, values := ThemeOptions(); !slices.Contains(values, mine) || CurrentThemeSetting() != "one-dark" {
		t.Fatalf("got %v, current %q", values, CurrentThemeSetting())
	}

	// With GOAT_THEME from the shell, what /theme switched to is still what is in use.
	settings.Reset()
	t.Setenv("GOAT_THEME", "default")
	ApplyTheme()
	testutil.CaptureStdout(t, func() {
		if err := SwitchTheme("one-dark"); err != nil {
			t.Fatal(err)
		}
	})
	if options, _ := ThemeOptions(); !options[1].Current || options[0].Current {
		t.Fatalf("expected one-dark marked, got %+v", options)
	}

	// A theme file that failed to load is not marked as in use.
	t.Setenv("GOAT_THEME", "")
	broken := filepath.Join(configDir, "goat", "theme.json")
	os.MkdirAll(filepath.Dir(broken), 0o700)
	os.WriteFile(broken, []byte(`{"styles":`), 0o600)
	testutil.CaptureStdout(t, func() { ApplyTheme() })
	if CurrentThemeSetting() != "default" {
		t.Fatalf("expected the default theme in use, got %q", CurrentThemeSetting())
	}
}

func TestThemeSavedAfterAFailedSave(t *testing.T) {
	IsolateThemeForTest(t)
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	configFile := filepath.Join(configDir, "goat", "config.json")
	os.MkdirAll(filepath.Dir(configFile), 0o700)
	os.WriteFile(configFile, []byte(`{"theme":`), 0o600)
	if err := SwitchTheme("one-dark"); err == nil || !strings.Contains(err.Error(), "saving it failed") {
		t.Fatalf("got %v", err)
	}
	// Once config.json is fixed, the next switch saves: goat's own GOAT_THEME is not
	// mistaken for the shell's.
	os.WriteFile(configFile, []byte(`{}`), 0o600)
	out := testutil.CaptureStdout(t, func() {
		if err := SwitchTheme("default"); err != nil {
			t.Fatal(err)
		}
	})
	if data, _ := os.ReadFile(configFile); !strings.Contains(out, "Saved in") || !strings.Contains(string(data), `"theme": "default"`) {
		t.Fatalf("got %q, %s", out, data)
	}
}
