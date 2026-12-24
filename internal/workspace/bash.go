package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// bashToolTimeout is a variable so tests can shorten it.
var bashToolTimeout = 30 * time.Second

// maxBashOutput is how much of a command's output is kept: half from the start and half
// from the end. A command run without a timeout can print without end.
var maxBashOutput = 1 << 20

// bashPipeWaitDelay is how long run_bash keeps reading output after the shell exits,
// in case a background process it started still holds the output pipe open.
const bashPipeWaitDelay = 2 * time.Second

// cappedOutput keeps the first and last limit/2 bytes written to it and counts the
// rest. Stdout and stderr share it, as with CombinedOutput.
type cappedOutput struct {
	mu      sync.Mutex
	limit   int
	head    []byte
	tail    []byte
	omitted int64
}

func (c *cappedOutput) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	half := c.limit / 2
	if room := half - len(c.head); room > 0 {
		take := min(room, len(p))
		c.head = append(c.head, p[:take]...)
		p = p[take:]
	}
	c.tail = append(c.tail, p...)
	if extra := len(c.tail) - (c.limit - half); extra > 0 {
		c.omitted += int64(extra)
		c.tail = append(c.tail[:0], c.tail[extra:]...)
	}
	return n, nil
}

func (c *cappedOutput) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.omitted == 0 {
		return string(c.head) + string(c.tail)
	}
	return fmt.Sprintf("%s\n... (%d bytes of output omitted) ...\n%s", c.head, c.omitted, c.tail)
}

// RunBash runs a shell command in workdir, which must be inside the workspace, with
// credentials removed from its environment, and returns its combined output. It is
// killed after the run_bash timeout.
func RunBash(ctx context.Context, command, workdir string) (string, error) {
	return RunBashFor(ctx, command, workdir, bashToolTimeout)
}

// RunBashFor is RunBash with its own timeout; zero or less means none, so only ctx
// stops the command. Output past maxBashOutput is cut from the middle.
func RunBashFor(ctx context.Context, command, workdir string, timeout time.Duration) (string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("missing command")
	}

	if strings.TrimSpace(workdir) == "" {
		workdir = "."
	}

	resolvedDir, relDir, err := ResolvePath(workdir)
	if err != nil {
		return "", err
	}

	runCtx, cancel := context.WithCancel(ctx)
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	cmd := exec.CommandContext(runCtx, "bash", "-lc", command)
	cmd.Dir = resolvedDir
	cmd.Env = CommandEnvironment(os.Environ())
	configureProcessGroup(cmd)
	cmd.WaitDelay = bashPipeWaitDelay
	// Whether the command was killed for a timeout or Ctrl-C, rather than exiting on its
	// own as the deadline passed.
	var killed atomic.Bool
	if kill := cmd.Cancel; kill != nil {
		cmd.Cancel = func() error {
			killed.Store(true)
			return kill()
		}
	}

	output := &cappedOutput{limit: maxBashOutput}
	cmd.Stdout = output
	cmd.Stderr = output
	if err = cmd.Start(); err == nil {
		trackRunning(cmd.Process.Pid)
		err = cmd.Wait()
		untrackRunning(cmd.Process.Pid)
	}
	trimmedOutput := strings.TrimRight(output.String(), "\n")
	if trimmedOutput == "" {
		trimmedOutput = "(no output)"
	}

	result := fmt.Sprintf("Bash output for %q in %s:\n%s", command, relDir, trimmedOutput)

	// A shell that exited on its own may leave processes it started running in its group,
	// such as a server started with "&". goat keeps track of them so the user can see and
	// stop them (/ps). An interrupted or timed-out command's group was killed instead.
	// What is recorded here is checked again whenever the list is read.
	if !killed.Load() && cmd.Process != nil {
		rememberIfAlive(cmd.Process.Pid, command, relDir)
	}

	// Check the exit result first: a command that exited cleanly was not killed, even if
	// the deadline passed while waiting for a background process to release the output.
	switch {
	case err == nil:
		return result, nil
	case errors.Is(err, exec.ErrWaitDelay):
		// The shell finished but something it started in the background still holds the
		// output open; that process keeps running and its later output is not captured.
		return result + "\n(a background process is still running; redirect its output to a file to keep it)", nil
	case killed.Load() && ctx.Err() != nil:
		return "", fmt.Errorf("command interrupted by the user\n%s", result)
	case killed.Load():
		return "", fmt.Errorf("command timed out after %s and was killed\n%s", timeout, result)
	default:
		return "", fmt.Errorf("%w\n%s", err, result)
	}
}
