//go:build unix

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrepFilesSkipsSymlinksAndUnreadableDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission test needs a non-root user")
	}
	workspace := t.TempDir()
	outside := t.TempDir()
	t.Chdir(workspace)

	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("needle outside"), 0644)
	os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(workspace, "link.txt"))
	os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("needle inside"), 0644)
	locked := filepath.Join(workspace, "locked")
	os.Mkdir(locked, 0755)
	os.WriteFile(filepath.Join(locked, "b.txt"), []byte("needle locked"), 0644)
	os.Chmod(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0755) })

	matches, _, err := grepFiles(".", "needle", false, 0)
	if err != nil {
		t.Fatalf("expected unreadable entries to be skipped, got %v", err)
	}
	if len(matches) != 1 || !strings.HasPrefix(matches[0], "a.txt:") {
		t.Fatalf("expected only a.txt to match, got %q", matches)
	}
}

func TestTreeDirMarksUnreadableDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission test needs a non-root user")
	}
	workspace := t.TempDir()
	t.Chdir(workspace)

	os.WriteFile(filepath.Join(workspace, "a.txt"), nil, 0644)
	locked := filepath.Join(workspace, "locked")
	os.Mkdir(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0755) })
	os.WriteFile(filepath.Join(workspace, "z.txt"), nil, 0644)

	lines, _, err := TreeDir(".", 0)
	if err != nil {
		t.Fatalf("expected the tree to render, got %v", err)
	}
	tree := strings.Join(lines, "\n")
	if !strings.Contains(tree, "locked/ [unreadable]") || !strings.Contains(tree, "z.txt") {
		t.Fatalf("expected the unreadable directory to be marked and the rest listed, got\n%s", tree)
	}
}
