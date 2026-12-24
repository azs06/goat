//go:build unix

package workspace

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestReadFileForModelRefusesLargeFiles(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	os.WriteFile(filepath.Join(workspace, "big.txt"), make([]byte, maxReadFileSize+1), 0644)
	if _, err := ReadFileForModel("big.txt"); err == nil || !strings.Contains(err.Error(), "read_file limit") {
		t.Fatalf("expected size limit error, got %v", err)
	}
	if _, err := ReadFileForModel("."); err == nil {
		t.Fatal("expected reading a directory to fail")
	}
}

func TestBuildTextDiffStaysBoundedForLargeFiles(t *testing.T) {
	var builder strings.Builder
	for i := 0; i < 20000; i++ {
		builder.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	oldContent := builder.String()
	newContent := strings.Replace(oldContent, "line 10000\n", "changed\n", 1)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	diff := buildTextDiff("a", "b", oldContent, newContent)
	runtime.ReadMemStats(&after)

	if !strings.Contains(diff, "-line 10000") || !strings.Contains(diff, "+changed") {
		t.Fatalf("expected the changed line in the diff, got %q", diff)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
		t.Fatalf("expected a bounded diff, allocated %d MB", allocated>>20)
	}

	reversed := strings.Join(reverseLines(strings.Split(strings.TrimSuffix(oldContent, "\n"), "\n")), "\n") + "\n"
	runtime.ReadMemStats(&before)
	buildTextDiff("a", "b", oldContent, reversed)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 64<<20 {
		t.Fatalf("expected a fully rewritten file to fall back to a bounded diff, allocated %d MB", allocated>>20)
	}
}

func reverseLines(lines []string) []string {
	reversed := make([]string, len(lines))
	for i, line := range lines {
		reversed[len(lines)-1-i] = line
	}
	return reversed
}

func TestTransfersRefuseTheSameFileUnderAnotherName(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	os.MkdirAll(filepath.Join(workspace, "Src"), 0755)
	os.WriteFile(filepath.Join(workspace, "Src", "f.txt"), []byte("data"), 0644)
	os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("data"), 0644)

	if caseInsensitiveFilesystem(t, workspace) {
		if err := MoveDir("Src", "src", true); err == nil {
			t.Error("expected a case-only move_dir with overwrite to fail")
		}
		if err := CopyDir("Src", "src", true); err == nil {
			t.Error("expected a case-only copy_dir with overwrite to fail")
		}
		if err := MoveFile("a.txt", "A.txt", true); err == nil {
			t.Error("expected a case-only move_file with overwrite to fail")
		}
	}

	for _, path := range []string{"Src/f.txt", "a.txt"} {
		if data, err := os.ReadFile(filepath.Join(workspace, path)); err != nil || string(data) != "data" {
			t.Fatalf("expected %s to be intact, got %q (%v)", path, data, err)
		}
	}
}

func TestMoveFileAllowsDistinctHardLinks(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("data"), 0644)
	if err := os.Link(filepath.Join(workspace, "a.txt"), filepath.Join(workspace, "b.txt")); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}

	if err := MoveFile("a.txt", "b.txt", true); err != nil {
		t.Fatalf("expected moving between distinct hard links to work, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected a.txt to be gone, got %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(workspace, "b.txt")); err != nil || string(data) != "data" {
		t.Fatalf("expected b.txt to keep the data, got %q (%v)", data, err)
	}
}

func TestWriteFileRefusesDirectory(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	os.MkdirAll(filepath.Join(workspace, "src"), 0755)
	os.WriteFile(filepath.Join(workspace, "src", "a.go"), []byte("package a"), 0644)
	before, _ := os.Stat(filepath.Join(workspace, "src", "a.go"))

	if err := WriteFile("src", "oops"); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("expected a directory error, got %v", err)
	}
	after, err := os.Stat(filepath.Join(workspace, "src", "a.go"))
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("expected the directory to be untouched, got %v", err)
	}
}

func TestDeleteDirRefusesWorkspaceRoot(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("hi"), 0644)

	for _, path := range []string{".", "./", "sub/.."} {
		if err := DeleteDir(path); err == nil || !strings.Contains(err.Error(), "workspace root") {
			t.Fatalf("%s: expected workspace root refusal, got %v", path, err)
		}
		if _, err := PreviewDeleteDir(path); err == nil {
			t.Fatalf("%s: expected preview to refuse the workspace root", path)
		}
	}

	if _, err := os.Stat(filepath.Join(workspace, "a.txt")); err != nil {
		t.Fatalf("expected workspace to be untouched, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(statePath(t, ""), "snapshots")); !os.IsNotExist(err) {
		t.Fatalf("expected no snapshot to be created, got %v", err)
	}
}

func TestCopyDirRefusesDestinationInsideSourceViaAlias(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)

	os.MkdirAll(filepath.Join(workspace, "src", "nested"), 0755)
	os.Symlink(filepath.Join(workspace, "src"), filepath.Join(workspace, "alias"))

	destinations := []string{"alias/nested/inner"}
	if caseInsensitiveFilesystem(t, workspace) {
		destinations = append(destinations, "SRC/nested/inner")
	}
	for _, destination := range destinations {
		if err := CopyDir("src", destination, false); err == nil || !strings.Contains(err.Error(), "overlap") {
			t.Errorf("%s: expected overlap error, got %v", destination, err)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "src", "nested", "inner")); !os.IsNotExist(err) {
		t.Fatalf("expected nothing to be copied into the source, got %v", err)
	}
}
