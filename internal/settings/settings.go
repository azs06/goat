// Package settings reads goat's settings and the user's keys. goat reads three files
// from its config directory, never from the workspace:
//
//   - config.json holds settings and providers; it never holds keys, so it is safe to
//     share or keep in a dotfiles repository.
//   - auth.json holds keys, or commands that print them, and is readable only by the user.
//   - .env is the older way to set both, still read below the JSON files.
//
// Settings are looked up in the shell, then config.json, then .env. A provider's key is
// settled as a group in the same order: if the shell sets any of its credential
// variables or their _COMMAND, auth.json and .env are not used for it; otherwise if
// auth.json names it, .env is not used for it.
//
// What the files set goes into the environment, where the rest of goat reads it, except
// the keys of auth.json, which stay in goat's memory.
package settings

import (
	"os"
	"strconv"
	"strings"
)

// LoadConfig reads config.json and registers the providers it and providers.json add. It
// runs before the flags are parsed, so --model can name a model of theirs, and before
// LoadKeys, which treats their key variables as credentials.
func LoadConfig() (warnings []string, err error) {
	entries, warnings, err := loadConfigFile()
	if err != nil {
		return warnings, err
	}
	more, err := loadProviderEntries(entries)
	return append(warnings, more...), err
}

// LoadKeys reads auth.json, then the global .env, which is not used for the providers
// auth.json supplies, and then runs the key commands of those still without a key. The
// .env can hold any GOAT_ setting, so this comes before the settings are read; a key
// command may prompt, so it comes before the terminal is set up.
func LoadKeys() (warnings []string, err error) {
	warnings, err = loadAuthFile()
	if err != nil {
		return warnings, err
	}
	more, err := loadGlobalEnv()
	warnings = append(warnings, more...)
	if err != nil {
		return warnings, err
	}
	return append(warnings, runKeyCommands()...), nil
}

// EnvFlag reports an on/off setting that is on, such as GOAT_CODEMODE=true.
func EnvFlag(name string) bool {
	enabled, err := strconv.ParseBool(strings.TrimSpace(os.Getenv(name)))
	return err == nil && enabled
}

// envSources records the file each variable goat set at startup came from, for /status.
// Variables that were already in the environment are not in it.
var envSources = map[string]string{}

// SetVariable sets a variable goat reads a setting from, and records which file, or
// command, the value came from.
func SetVariable(name, value, source string) error {
	if err := os.Setenv(name, value); err != nil {
		return err
	}
	envSources[name] = source
	return nil
}

// SetInShell reports a variable that has a value goat did not put there itself.
func SetInShell(name string) bool {
	return strings.TrimSpace(os.Getenv(name)) != "" && envSources[name] == ""
}

// variableOrigin says where a variable came from: a file goat loaded, or the environment.
func variableOrigin(name string) string {
	if file := envSources[name]; file != "" {
		return name + " from " + file
	}
	return name + " from the environment"
}

// Reset forgets everything the loaders remember, as before startup, and returns a
// function that brings it back. It is for tests, which load settings of their own.
func Reset() (restore func()) {
	sources, commands, origins, settled, startup := envSources, authCommands, authOrigins, authSettled, Startup
	envSources, authCommands, authOrigins, authSettled = map[string]string{}, map[string]string{}, map[string]string{}, map[string]bool{}
	Startup.Model, Startup.Effort = "", ""
	verify := setVerifyCommands(map[string]string{})
	return func() {
		envSources, authCommands, authOrigins, authSettled, Startup = sources, commands, origins, settled, startup
		setVerifyCommands(verify)
	}
}
