//go:build unix

package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunBashReturnsWhileBackgroundProcessRuns(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	start := time.Now()
	output, err := RunBash(context.Background(), "sleep 20 & echo $! > bg.pid; echo started", ".")
	t.Cleanup(func() { killPIDFile(filepath.Join(workspace, "bg.pid")); BackgroundGroups() })
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("expected run_bash to return promptly, took %s", elapsed)
	}
	if !strings.Contains(output, "started") || !strings.Contains(output, "background process") {
		t.Fatalf("expected output and a background note, got %q", output)
	}
}

func TestRunBashTimeoutKillsProcessGroup(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	previousTimeout := bashToolTimeout
	bashToolTimeout = time.Second
	t.Cleanup(func() { bashToolTimeout = previousTimeout })

	start := time.Now()
	_, err := RunBash(context.Background(), "sleep 30 & echo $! > bg.pid; sleep 30", ".")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("expected the timeout to be enforced, took %s", elapsed)
	}

	pid := readPIDFile(t, filepath.Join(workspace, "bg.pid"))
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("expected the background child to be killed with the shell")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if groups := BackgroundGroups(); len(groups) != 0 {
		t.Fatalf("expected a killed group not to be recorded, got %+v", groups)
	}
}

func TestRunBashReportsInterruption(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := RunBash(ctx, "sleep 30", ".")
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("expected interruption error, got %v", err)
	}
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse pid: %v", err)
	}
	return pid
}

func killPIDFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
		syscall.Kill(pid, syscall.SIGKILL)
	}
}

func TestRunBashCommandFinishingBeforeDeadlineIsNotReportedAsTimeout(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	// Let the deadline pass after the shell exits but while run_bash still waits
	// bashPipeWaitDelay for the background process to release the output.
	start := time.Now()
	if _, err := RunBash(context.Background(), "true", "."); err != nil {
		t.Fatalf("measure shell startup: %v", err)
	}
	shellStartup := time.Since(start)

	previousTimeout := bashToolTimeout
	bashToolTimeout = shellStartup + bashPipeWaitDelay/2
	t.Cleanup(func() { bashToolTimeout = previousTimeout })

	output, err := RunBash(context.Background(), "echo done; sleep 20 & echo $! > bg.pid", ".")
	t.Cleanup(func() { killPIDFile(filepath.Join(workspace, "bg.pid")); BackgroundGroups() })
	if err != nil {
		t.Fatalf("expected a clean exit to succeed, got %v", err)
	}
	if !strings.Contains(output, "done") {
		t.Fatalf("expected output, got %q", output)
	}
}

func TestRunBashCommandHasNoControllingTerminal(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	start := time.Now()
	_, err := RunBash(context.Background(), "read x < /dev/tty", ".")
	if err == nil {
		t.Fatal("expected reading /dev/tty to fail")
	}
	if strings.Contains(err.Error(), "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("expected a prompt for /dev/tty to fail fast, got %v after %s", err, time.Since(start))
	}
}

func TestRunBashForWithoutTimeoutRunsPastTheToolTimeout(t *testing.T) {
	t.Chdir(t.TempDir())
	previousTimeout := bashToolTimeout
	bashToolTimeout = 500 * time.Millisecond
	t.Cleanup(func() { bashToolTimeout = previousTimeout })

	output, err := RunBashFor(context.Background(), "sleep 1; echo done", ".", 0)
	if err != nil || !strings.Contains(output, "done") {
		t.Fatalf("got %q, %v", output, err)
	}
	if _, err := RunBashFor(context.Background(), "sleep 5", ".", 300*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out after 300ms") {
		t.Fatalf("expected its own timeout, got %v", err)
	}
}

func TestRunBashKeepsTheStartAndEndOfLongOutput(t *testing.T) {
	t.Chdir(t.TempDir())
	previousMax := maxBashOutput
	maxBashOutput = 1000
	t.Cleanup(func() { maxBashOutput = previousMax })

	output, err := RunBash(context.Background(), "echo FIRST; head -c 100000 /dev/zero | tr '\\0' x; echo; echo LAST", ".")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output, "FIRST") || !strings.Contains(output, "LAST") || !strings.Contains(output, "bytes of output omitted") || len(output) > 1300 {
		t.Fatalf("got %d bytes: %.200q", len(output), output)
	}
}
