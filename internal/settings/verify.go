package settings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/azs06/goat/internal/jsonfile"
	"github.com/azs06/goat/internal/textfmt"
)

// defaultVerifyTimeout is how long the verify command may run unless
// GOAT_VERIFY_TIMEOUT (config.json's verify_timeout) says otherwise, in seconds.
const defaultVerifyTimeout = 5 * time.Minute

// verifyCommands are config.json's verify commands by workspace, with ~ expanded.
// verifyCommandsMu guards it, since turns running beside the main one read it.
var (
	verifyCommandsMu sync.RWMutex
	verifyCommands   = map[string]string{}
)

// setVerifyCommands replaces the verify commands and returns the ones it replaced.
func setVerifyCommands(commands map[string]string) map[string]string {
	verifyCommandsMu.Lock()
	defer verifyCommandsMu.Unlock()
	previous := verifyCommands
	verifyCommands = commands
	return previous
}

// SetVerifyCommand sets the verify command for the workspace at dir, or removes it when
// command is "", and reports whether there was one. SaveVerifyCommands keeps it for the
// next start.
func SetVerifyCommand(dir, command string) (replaced bool) {
	verifyCommandsMu.Lock()
	defer verifyCommandsMu.Unlock()
	for path := range verifyCommands {
		if sameDirectory(path, dir) {
			delete(verifyCommands, path)
			replaced = true
		}
	}
	if command != "" {
		verifyCommands[filepath.Clean(dir)] = command
	}
	return replaced
}

// snapshotVerifyCommands is a copy of the verify commands.
func snapshotVerifyCommands() map[string]string {
	verifyCommandsMu.RLock()
	defer verifyCommandsMu.RUnlock()
	return maps.Clone(verifyCommands)
}

// lookupVerifyCommand is the verify command for the workspace at dir, if any.
func lookupVerifyCommand(dir string) (string, bool) {
	verifyCommandsMu.RLock()
	defer verifyCommandsMu.RUnlock()
	for path, command := range verifyCommands {
		if sameDirectory(path, dir) {
			return command, true
		}
	}
	return "", false
}

// VerifyCommand is the verify command for the workspace goat runs in, and where it was
// set; "" when there is none. GOAT_VERIFY applies to every workspace and wins; "off"
// turns verification off for the run.
func VerifyCommand() (command, source string) {
	if value := strings.TrimSpace(os.Getenv("GOAT_VERIFY")); value != "" {
		if strings.EqualFold(value, "off") {
			return "", ""
		}
		source = envSources["GOAT_VERIFY"]
		if source == "" {
			source = "the shell"
		}
		return value, "GOAT_VERIFY from " + source
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", ""
	}
	if command, ok := lookupVerifyCommand(wd); ok {
		return command, textfmt.DisplayPath(ConfigPath())
	}
	return "", ""
}

// VerifyTimeout is how long the verify command may run.
func VerifyTimeout() time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOAT_VERIFY_TIMEOUT"))); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	return defaultVerifyTimeout
}

// parseVerifySetting reads config.json's verify object: workspace paths, absolute or
// starting with ~/, to the command to run there.
func parseVerifySetting(raw json.RawMessage, valueLine int) (map[string]string, error) {
	members, err := jsonfile.Object(raw, `verify must be an object of workspaces and commands, such as {"~/code/app": "go test ./..."}`)
	if err != nil {
		return nil, jsonfile.Shift(err, valueLine)
	}
	commands := map[string]string{}
	for _, member := range members {
		// Lines inside verify count from its own first line.
		fail := func(message string) error {
			return &jsonfile.Error{Line: member.Line + valueLine - 1, Message: message}
		}
		var command string
		if json.Unmarshal(member.Value, &command) != nil || strings.TrimSpace(command) == "" {
			return nil, fail("verify." + member.Name + " must be a command such as \"go test ./...\"")
		}
		path := expandHome(strings.TrimSpace(member.Name))
		if !filepath.IsAbs(path) {
			return nil, fail(fmt.Sprintf("verify has %s; name each workspace by its full path or a path starting with ~/", jsonfile.Quote(member.Name, "a workspace")))
		}
		commands[filepath.Clean(path)] = strings.TrimSpace(command)
	}
	return commands, nil
}

// SaveVerifyCommands writes the verify commands to config.json's verify field. Workspaces
// under the home directory are saved as ~/..., so a config.json kept in a dotfiles
// repository works under another home directory.
func SaveVerifyCommands() error {
	home, _ := os.UserHomeDir()
	saved := map[string]string{}
	for path, command := range snapshotVerifyCommands() {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok && home != "" {
			path = "~/" + filepath.ToSlash(rest)
		}
		saved[path] = command
	}
	// Commands are kept as typed: && stays && rather than \u0026\u0026.
	var value bytes.Buffer
	encoder := json.NewEncoder(&value)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(saved); err != nil {
		return err
	}
	return SaveConfigField("verify", bytes.TrimSpace(value.Bytes()))
}

// sameDirectory reports whether two paths name the same directory. When both exist the
// file system decides, which follows symbolic links and ignores case only where the
// volume does. A path that does not exist matches only its exact spelling: guessing
// that case does not matter could run another workspace's command.
func sameDirectory(a, b string) bool {
	aInfo, aErr := os.Stat(a)
	bInfo, bErr := os.Stat(b)
	if aErr == nil && bErr == nil {
		return os.SameFile(aInfo, bInfo)
	}
	canonical := func(path string) string {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		return filepath.Clean(path)
	}
	return canonical(a) == canonical(b)
}

// expandHome turns a leading ~/ into the home directory.
func expandHome(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, rest)
		}
	}
	return path
}
