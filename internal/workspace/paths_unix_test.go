//go:build unix

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveToolPathRejectsStateDirectory(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	for _, path := range []string{".goat", ".goat/history.jsonl", "./.goat/operations.json", "sub/../.goat"} {
		if _, _, err := ResolvePath(path); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("%s: expected reserved-path error, got %v", path, err)
		}
	}
	if err := WriteFile(".goat/operations.json", "[]"); err == nil {
		t.Fatal("expected write_file into .goat to fail")
	}
	if _, _, err := ResolveStatePath(".goat/history.jsonl"); err != nil {
		t.Fatalf("expected internal state path to resolve, got %v", err)
	}
}

func TestResolveToolPathRejectsSymlinkEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	t.Chdir(workspace)

	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0644); err != nil {
		t.Fatalf("seed outside file: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "escape")); err != nil {
		t.Fatalf("create dir symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(workspace, "secret-link")); err != nil {
		t.Fatalf("create file symlink: %v", err)
	}
	if err := os.Symlink(filepath.Join(workspace, ".goat"), filepath.Join(workspace, "state-link")); err != nil {
		t.Fatalf("create state symlink: %v", err)
	}

	if _, err := ReadFileForModel("escape/secret.txt"); err == nil {
		t.Fatal("expected read through a directory symlink to fail")
	}
	if _, err := ReadFileForModel("secret-link"); err == nil {
		t.Fatal("expected read through a file symlink to fail")
	}
	if err := WriteFile("escape/new.txt", "x"); err == nil {
		t.Fatal("expected write through a directory symlink to fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected no file outside the workspace, got %v", err)
	}
	if err := WriteFile("state-link/operations.json", "[]"); err == nil {
		t.Fatal("expected write through a symlink into .goat to fail")
	}

	if err := os.MkdirAll(filepath.Join(workspace, "real"), 0755); err != nil {
		t.Fatalf("create dir: %v", err)
	}
	if err := os.Symlink(filepath.Join(workspace, "real"), filepath.Join(workspace, "inside")); err != nil {
		t.Fatalf("create inside symlink: %v", err)
	}
	if err := WriteFile("inside/ok.txt", "ok"); err != nil {
		t.Fatalf("expected write through an in-workspace symlink to work, got %v", err)
	}
}

func TestStateDirectoryCaseVariantsAreReserved(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	if err := WriteFile("a.txt", "a"); err != nil {
		t.Fatalf("seed operation log: %v", err)
	}

	for _, path := range []string{".GOAT/operations.json", ".Goat", ".goat./x", ".goat /x"} {
		if _, _, err := ResolvePath(path); err == nil {
			t.Errorf("%s: expected reserved-path error", path)
		}
	}
	if !shouldSkipDir(".GOAT") {
		t.Error("expected searches to skip case variants of .goat")
	}
	if err := os.Symlink(statePath(t, ""), filepath.Join(workspace, "alias")); err != nil {
		t.Fatalf("create alias: %v", err)
	}
	if _, err := ReadFileForModel("alias/operations.json"); err == nil {
		t.Error("expected a symlink alias of .goat to be reserved")
	}
}

func caseInsensitiveFilesystem(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "CaseProbe")
	if err := os.WriteFile(probe, nil, 0644); err != nil {
		t.Fatalf("write probe: %v", err)
	}
	defer os.Remove(probe)
	_, err := os.Stat(filepath.Join(dir, "caseprobe"))
	return err == nil
}
