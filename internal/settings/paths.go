package settings

import (
	"os"
	"path/filepath"
)

// Dir is goat's config directory: $XDG_CONFIG_HOME/goat, or ~/.config/goat. It is ""
// when neither can be found.
func Dir() string {
	// The XDG spec says a relative XDG_CONFIG_HOME is invalid and should be ignored.
	if dir := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "goat")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "goat")
}

// File is the path of a file in the config directory, or "" when there is no config
// directory.
func File(name string) string {
	if dir := Dir(); dir != "" {
		return filepath.Join(dir, name)
	}
	return ""
}

// ConfigPath is the path of config.json, which holds settings and never keys.
func ConfigPath() string { return File("config.json") }

// AuthPath is the path of auth.json, which holds keys.
func AuthPath() string { return File("auth.json") }

// EnvPath is the path of the .env goat reads in every workspace.
func EnvPath() string { return File(".env") }
