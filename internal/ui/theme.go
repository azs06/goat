package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
)

// themePath is the theme file goat uses: the one GOAT_THEME names, or theme.json in
// goat's config directory ($XDG_CONFIG_HOME/goat, or ~/.config/goat). explicit reports
// that GOAT_THEME named it, so a missing file is worth a warning.
func themePath() (path string, explicit bool) {
	if path := strings.TrimSpace(os.Getenv("GOAT_THEME")); path != "" {
		return path, true
	}
	return settings.File("theme.json"), false
}

// ApplyTheme makes the configured theme current: the built-in theme GOAT_THEME names,
// or else the theme file (GOAT_THEME's path, or theme.json in the config directory)
// layered over the built-in default or the theme its "extends" names. Declarations that
// cannot be used are warned about and skipped; a file that cannot be read or is not
// valid JSON leaves the default theme in place. It returns what is in use, such as
// "the built-in one-dark theme" or the file's path, or "" for the default theme.
func ApplyTheme() string {
	if name, ok := style.BuiltinName(os.Getenv("GOAT_THEME")); ok {
		theme, _ := style.Builtin(name)
		style.Use(theme)
		themeInUse = name
		return "the built-in " + name + " theme"
	}
	themeInUse = style.DefaultThemeName
	path, explicit := themePath()
	if path == "" {
		style.Use(style.Default())
		return ""
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	if explicit {
		rememberThemeFile(path)
	}
	theme, problems, err := style.LoadTheme(path)
	if err != nil {
		style.Use(style.Default())
		if explicit || !errors.Is(err, fs.ErrNotExist) {
			Warnf("theme %s not used: %v", path, err)
		}
		return ""
	}
	for _, problem := range problems {
		Warnf("theme %s: %s", path, problem)
	}
	style.Use(theme)
	themeInUse = path
	return path
}

// themeInUse is the theme on screen, as config.json's "theme" would name it: a
// built-in theme's name or a theme file's path. It is what ApplyTheme or /theme last
// applied, which a GOAT_THEME from the shell or a theme file that failed to load may
// differ from.
var themeInUse string

// themeFiles are the theme files goat has used or been pointed at this session, so
// /theme keeps offering them after a built-in theme is chosen.
var themeFiles []string

func rememberThemeFile(path string) {
	if !slices.Contains(themeFiles, path) {
		themeFiles = append(themeFiles, path)
	}
}

// ThemeOptions lists the built-in themes, then the theme file when there is one, with
// the theme in use marked. values holds what each option sets "theme" to.
func ThemeOptions() (options []Option, values []string) {
	current := CurrentThemeSetting()
	currentName, currentIsBuiltin := style.BuiltinName(current)
	for _, name := range style.BuiltinNames() {
		options = append(options, Option{Label: name, Hint: ThemeHints[name], Current: currentIsBuiltin && name == currentName})
		values = append(values, name)
	}
	for _, path := range themeFileCandidates() {
		options = append(options, Option{Label: textfmt.DisplayPath(path), Hint: "your theme file", Current: path == current})
		values = append(values, path)
	}
	return options, values
}

// themeFileCandidates are the theme files /theme offers, as full paths: theme.json in
// the config directory and any other file used this session, such as the one
// config.json named at startup, while they exist.
func themeFileCandidates() []string {
	var candidates []string
	if path := settings.File("theme.json"); path != "" {
		candidates = append(candidates, path)
	}
	candidates = append(candidates, themeFiles...)
	var files []string
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	return files
}

// CurrentThemeSetting is the theme in use: a built-in theme's name or the theme file's
// path, as config.json's "theme" would say it. The default theme is "default".
func CurrentThemeSetting() string {
	if themeInUse == "" {
		return style.DefaultThemeName
	}
	return themeInUse
}

// ThemeLabel names a theme setting for messages: "one-dark theme" or "theme in
// ~/.config/goat/theme.json".
func ThemeLabel(setting string) string {
	if name, ok := style.BuiltinName(setting); ok {
		return name + " theme"
	}
	return "theme in " + textfmt.DisplayPath(setting)
}

// SwitchTheme makes setting, a built-in theme's name or a theme file's path, the theme
// now and at the next start: it is saved as "theme" in config.json. A theme file that
// cannot be used changes nothing.
func SwitchTheme(setting string) error {
	theme, ok := style.Builtin(setting)
	if name, builtin := style.BuiltinName(setting); builtin {
		setting = name
	} else {
		// config.json takes only full paths.
		if absolute, err := filepath.Abs(setting); err == nil {
			setting = absolute
		}
		loaded, problems, err := style.LoadTheme(setting)
		if err != nil {
			return fmt.Errorf("the theme in %s cannot be used: %w", textfmt.DisplayPath(setting), err)
		}
		for _, problem := range problems {
			Warnf("theme %s: %s", setting, problem)
		}
		theme, ok = loaded, true
	}
	if !ok {
		return fmt.Errorf("there is no theme %q", setting)
	}
	style.Use(theme)
	themeInUse = setting
	if _, builtin := style.BuiltinName(setting); !builtin {
		rememberThemeFile(setting)
	}

	// The shell's GOAT_THEME wins over config.json at the next start, so it is left
	// alone and only this session changes. Once goat has set it, it is goat's.
	message := "Switched to the " + ThemeLabel(setting) + "."
	if settings.SetInShell("GOAT_THEME") {
		fmt.Println(FormatSuccess(message) + style.Muted.Render(" GOAT_THEME is set in your shell, so it applies again at the next start."))
		return nil
	}
	if settings.ConfigPath() == "" {
		settings.SetVariable("GOAT_THEME", setting, "/theme")
		fmt.Println(FormatSuccess(message) + style.Muted.Render(" There is no config directory to save it in, so it lasts for this session."))
		return nil
	}
	settings.SetVariable("GOAT_THEME", setting, textfmt.DisplayPath(settings.ConfigPath()))
	// A file under the home directory is saved as ~/..., which config.json reads, so a
	// config.json kept in a dotfiles repository works under another home directory.
	saved := setting
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rest, ok := strings.CutPrefix(setting, home+string(filepath.Separator)); ok {
			saved = "~/" + filepath.ToSlash(rest)
		}
	}
	value, _ := json.Marshal(saved)
	if err := settings.SaveConfigField("theme", value); err != nil {
		return fmt.Errorf("switched for this session, but saving it failed: %w", err)
	}
	fmt.Println(FormatSuccess(message) + style.Muted.Render(" Saved in "+textfmt.DisplayPath(settings.ConfigPath())+"."))
	return nil
}

// ReloadTheme reads the configured theme again, such as after editing the theme file,
// and lists the built-in themes.
func ReloadTheme() error {
	using := ApplyTheme()
	switch {
	case using == "":
		wanted, _ := themePath()
		fmt.Println("Using the default theme. " + style.Muted.Render(fmt.Sprintf(`Set "theme" in %s, or put your own in %s.`, textfmt.DisplayPath(settings.ConfigPath()), wanted)))
	case strings.HasPrefix(using, "the built-in "):
		fmt.Println("Using " + using + ".")
	default:
		fmt.Println(FormatSuccess("Reloaded the theme from " + using))
	}
	fmt.Println(style.Muted.Render("Built-in themes: " + strings.Join(style.BuiltinNames(), ", ") + ". /theme <name> switches."))
	return nil
}

// ThemeHints describe the built-in themes.
var ThemeHints = map[string]string{
	"default":  "black and white",
	"one-dark": "colors after Atom's One Dark",
}
