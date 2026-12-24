package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/workspace"
	"github.com/joho/godotenv"
)

// fixedByEnvironment are variables the global .env cannot set: goat finds the file
// through them before it reads it.
var fixedByEnvironment = map[string]bool{"HOME": true, "XDG_CONFIG_HOME": true}

// loadGlobalEnv fills the environment from the .env in goat's config directory, so the
// same keys work in every folder. A variable the environment already gives a non-empty
// value keeps it, so the shell wins. A provider's credentials are settled together: if
// the shell supplies, say, ANTHROPIC_AUTH_TOKEN, the file's ANTHROPIC_API_KEY is ignored,
// since either one is a complete credential. Variables goat takes from the file are kept
// out of run_bash commands.
//
// goat does not read the .env in the workspace. That file belongs to the project (its
// own keys, database URLs and the like), and a cloned repository could use it to point a
// provider's base URL at a server that would then receive the user's key.
//
// It returns warnings to show once the terminal is set up, and fails on a file that
// cannot be parsed, without quoting it, since it holds keys.
func loadGlobalEnv() (warnings []string, err error) {
	path := EnvPath()
	if path == "" {
		return nil, nil
	}
	values, err := readEnvFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var parseErr *envParseError
	if err != nil && !errors.As(err, &parseErr) {
		// A file goat cannot open should not stop it in every folder.
		return []string{fmt.Sprintf("skipping %s: %v", textfmt.DisplayPath(path), err)}, nil
	}
	if err != nil {
		return nil, err
	}
	if warning := sharedFileWarning(path); warning != "" {
		warnings = append(warnings, warning)
	}

	// A credential the shell gives, directly or as a key command, settles the provider.
	fromShell := map[string]bool{}
	for _, name := range provider.Names {
		fromShell[name] = shellSettles(name)
	}
	// A key command belongs to its provider like the key: a shell credential keeps the
	// file's commands out too. A variable can belong to several providers when an
	// entry's key_env names a built-in key; the shell settling any of them keeps it out.
	credentialOf := map[string][]string{}
	for name, vars := range provider.CredentialVars {
		for _, variable := range vars {
			credentialOf[variable] = append(credentialOf[variable], name)
			credentialOf[variable+"_COMMAND"] = append(credentialOf[variable+"_COMMAND"], name)
		}
	}

	var taken []string
	for _, name := range slices.Sorted(maps.Keys(values)) {
		// On Windows anthropic_auth_token is ANTHROPIC_AUTH_TOKEN, so checks go by EnvName.
		canonical := workspace.EnvName(name)
		if fixedByEnvironment[canonical] || strings.TrimSpace(os.Getenv(name)) != "" || strings.TrimSpace(values[name]) == "" {
			continue
		}
		// The shell settling any owner keeps the variable out, and so does auth.json
		// settling every owner. auth.json settling only some leaves it for the others;
		// Credential gives the settled ones their auth.json key first.
		if owners := credentialOf[canonical]; slices.ContainsFunc(owners, func(owner string) bool { return fromShell[owner] }) ||
			len(owners) > 0 && !slices.ContainsFunc(owners, func(owner string) bool { return !authSettled[owner] }) {
			continue
		}
		if err := os.Setenv(name, values[name]); err != nil {
			return warnings, fmt.Errorf("setting %s from %s: %w", name, path, err)
		}
		envSources[canonical] = textfmt.DisplayPath(path)
		taken = append(taken, name)
	}
	workspace.HideFromCommands(taken...)
	return warnings, nil
}

// envParseError is a .env file the parser rejects. Its message names the file and,
// where it can be found, the line, but never quotes the file: the parser's own
// messages repeat its contents, keys included.
type envParseError struct {
	path string
	line int
}

func (e *envParseError) Error() string {
	if e.line > 0 {
		return fmt.Sprintf("%s is not a valid .env file: check line %d, which should look like NAME=value", e.path, e.line)
	}
	return fmt.Sprintf("%s is not a valid .env file: look for an unclosed quote or a line that is not NAME=value", e.path)
}

// readEnvFile parses a .env file. An I/O error is returned as it is, with the path; a
// file the parser rejects is an *envParseError.
func readEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Editors on Windows may start the file with a byte order mark.
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	values, err := parseEnv(data)
	if err != nil {
		return nil, &envParseError{path: path, line: badLine(data)}
	}
	return values, nil
}

// parseEnv parses .env text. Text without any NAME, such as a key pasted on its own
// last line, comes back from the parser as a value for the empty name; that is an
// error too.
func parseEnv(data []byte) (map[string]string, error) {
	values, err := godotenv.UnmarshalBytes(data)
	if err != nil {
		return nil, err
	}
	if _, ok := values[""]; ok {
		return nil, errors.New("a line has no name")
	}
	return values, nil
}

// badLine finds the line a parse error starts on: the line after the longest run of
// whole lines that parses. Lines after it all fail too, so a quoted value that spans
// lines does not count as the error. It returns 0 when every prefix parses.
func badLine(data []byte) int {
	lines := strings.SplitAfter(string(data), "\n")
	for n := len(lines); n >= 0; n-- {
		prefix := strings.Join(lines[:n], "")
		if !strings.HasSuffix(prefix, "\n") && prefix != "" {
			prefix += "\n"
		}
		if _, err := parseEnv([]byte(prefix)); err == nil {
			if n == len(lines) {
				return 0
			}
			return n + 1
		}
	}
	return 0
}

// sharedFileWarning warns about a key file other users can read. File modes mean
// nothing on Windows, so it never warns there.
func sharedFileWarning(path string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return ""
	}
	return fmt.Sprintf("%s is open to other users, who may read your keys; run chmod 600 %s", textfmt.DisplayPath(path), textfmt.ShellQuote(path))
}
