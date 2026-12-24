// Package testutil holds what the tests of several packages share: isolation from the
// user's own files, output capture, and stand-ins for a provider and its API. It must
// not import the packages whose tests use it, so what touches their state stays in their
// own test files.
package testutil

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azs06/goat/internal/skills"
	"github.com/azs06/goat/internal/style"
)

// Main runs a package's tests with their history, sessions and snapshots kept out of
// the user's own state directory. Every package whose tests reach goat's state or
// settings calls it from TestMain. goat run as a child process sets GOAT_TEST_MAIN and
// gets its own directories from the test that starts it.
func Main(m *testing.M) {
	if os.Getenv("GOAT_TEST_MAIN") != "" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "goat-test-state-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_STATE_HOME", dir)
	// A verify command from the shell would run after every test turn that changes files.
	os.Unsetenv("GOAT_VERIFY")
	// The user's own skills would be listed in every test's first message. A test that
	// wants user skills sets XDG_CONFIG_HOME.
	skills.HomeDir = func() (string, error) { return "", nil }
	skills.UserConfigDir = func() string {
		if config := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(config) {
			return filepath.Join(config, "goat")
		}
		return ""
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// CaptureStdout returns what fn prints to stdout.
func CaptureStdout(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	done := make(chan string)
	go func() {
		data, _ := io.ReadAll(reader)
		done <- string(data)
	}()
	defer func() { os.Stdout = original }()
	fn()
	writer.Close()
	os.Stdout = original
	return <-done
}

// WithColor turns styling on or off for the rest of the test.
func WithColor(t *testing.T, enabled bool) {
	t.Helper()
	t.Cleanup(style.SetEnabled(enabled))
	t.Cleanup(style.SetTrueColor(false))
}

// AssertPlain fails the test when text has an escape sequence or a carriage return,
// which goat's plain output must never have.
func AssertPlain(t *testing.T, name, text string) {
	t.Helper()
	if strings.ContainsAny(text, "\x1b\r") {
		t.Errorf("%s: plain output contains escapes or carriage returns: %q", name, text)
	}
}

// WaitFor polls cond until it holds, failing the test after a few seconds.
func WaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Hammer runs each of work in its own goroutines many times over, for the race
// detector to check.
func Hammer(work ...func(i int)) {
	var wg sync.WaitGroup
	for _, w := range work {
		for g := range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 200 {
					w(g*200 + i)
				}
			}()
		}
	}
	wg.Wait()
}
