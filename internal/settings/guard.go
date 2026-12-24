package settings

import (
	"path/filepath"
	"strings"

	"github.com/azs06/goat/internal/workspace"
)

// MentionsConfigDir reports a run_bash command that names goat's config directory, which
// holds the global .env: by config/goat, XDG_CONFIG_HOME or its full path, or by a
// relative path from a workdir above it, or by running inside it. Such commands are
// always confirmed, even when commands run without asking. It is a tripwire, not a
// boundary: it matches text, so quoting, globs, variables or a cd earlier in the
// command get past it.
func MentionsConfigDir(command, workdir string) bool {
	return mentionsDir(command, workdir, Dir(), "config/goat", `config\goat`, "xdg_config_home")
}

// MentionsStateDir reports a command that may touch goat's state directory, with the
// history and undo snapshots: by its path, relative or absolute, or by the usual ways
// to spell it. A .goat directory left by an older goat counts too.
func MentionsStateDir(command, workdir string) bool {
	return workspace.MentionsStateDir(command) || mentionsDir(command, workdir, workspace.StateHome(), "state/goat", `state\goat`, "xdg_state_home")
}

// mentionsDir reports a command that names dir, by its path, relative to workdir or
// absolute, or by one of the needles; a command run inside dir counts too.
func mentionsDir(command, workdir, dir string, needles ...string) bool {
	lower := strings.ToLower(command)
	for strings.Contains(lower, "//") || strings.Contains(lower, "/./") {
		lower = strings.ReplaceAll(strings.ReplaceAll(lower, "//", "/"), "/./", "/")
	}
	if dir != "" {
		// Shells on Windows take C:/Users/... as well as C:\Users\...
		needles = append(needles, strings.ToLower(dir), strings.ToLower(filepath.ToSlash(dir)))
		if abs, err := filepath.Abs(workdir); err == nil {
			if within(abs, dir) {
				return true
			}
			if within(dir, abs) {
				rel, _ := filepath.Rel(abs, dir)
				needles = append(needles, strings.ToLower(filepath.ToSlash(rel)), strings.ToLower(rel))
			}
		}
	}
	for _, needle := range needles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
