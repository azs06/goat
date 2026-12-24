// Package gitinfo reads the workspace's git repository: its branch, the changed files
// and their diff. It never changes anything in it.
package gitinfo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/workspace"
)

// State is what goat shows about the workspace's repository.
type State struct {
	Branch string
	// Changed has the porcelain status lines, e.g. " M main.go".
	Changed []string
}

// FooterText is the branch with a count of changed files, for the prompt footer.
func (s State) FooterText() string {
	if len(s.Changed) == 0 {
		return s.Branch
	}
	return fmt.Sprintf("%s %s %d changed", s.Branch, style.Glyphs().Dot, len(s.Changed))
}

// run runs a read-only git command in the workspace, without the user's credentials
// in its environment, and gives up after a few seconds.
func run(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(workspace.CommandEnvironment(os.Environ()), "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	return string(out), err
}

// cache keeps the last status briefly, since the footer, banner and /status may
// all ask for it within moments and git status is slow in large repositories.
var cache struct {
	sync.Mutex
	dir   string
	at    time.Time
	state State
	ok    bool
}

// cacheTTL is how long the last status is good for.
const cacheTTL = 2 * time.Second

// Read returns the repository's branch and changed files, or false when the
// workspace is not in a git repository.
func Read() (State, bool) {
	dir, _ := os.Getwd()
	cache.Lock()
	defer cache.Unlock()
	if cache.dir == dir && time.Since(cache.at) < cacheTTL {
		return cache.state, cache.ok
	}
	state, ok := readNow()
	cache.dir, cache.at, cache.state, cache.ok = dir, time.Now(), state, ok
	return state, ok
}

// readNow is Read without the cache.
func readNow() (State, bool) {
	out, err := run("status", "--porcelain=v1", "--branch", "--untracked-files=normal")
	if err != nil {
		return State{}, false
	}
	var state State
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if header, ok := strings.CutPrefix(line, "## "); ok {
			branch, _, _ := strings.Cut(header, "...")
			branch = strings.TrimPrefix(branch, "No commits yet on ")
			if strings.HasPrefix(branch, "HEAD (no branch)") {
				branch = "detached HEAD"
			}
			state.Branch = branch
			continue
		}
		if line != "" {
			state.Changed = append(state.Changed, line)
		}
	}
	return state, true
}

// maxContextFiles bounds the changed files listed for the model.
const maxContextFiles = 30

// ContextText describes the repository for the start of a new conversation, or ""
// outside git.
func ContextText() string {
	state, ok := Read()
	if !ok {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The workspace is a git repository on branch %s", state.Branch)
	if len(state.Changed) == 0 {
		b.WriteString(" with no uncommitted changes.\n")
		return b.String()
	}
	fmt.Fprintf(&b, " with %d uncommitted change(s) (git status --porcelain):\n", len(state.Changed))
	for i, line := range state.Changed {
		if i == maxContextFiles {
			fmt.Fprintf(&b, "... and %d more\n", len(state.Changed)-maxContextFiles)
			break
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// Diff returns the uncommitted changes, or only what is staged.
func Diff(staged bool) string {
	args := []string{"--no-pager", "diff", "--no-color", "--no-ext-diff"}
	if staged {
		args = append(args, "--staged")
	} else {
		args = append(args, "HEAD")
	}
	diff, err := run(args...)
	if err != nil {
		// A repository without commits has no HEAD to compare with.
		diff, _ = run("--no-pager", "diff", "--no-color", "--no-ext-diff")
	}
	return diff
}
