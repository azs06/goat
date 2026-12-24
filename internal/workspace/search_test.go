package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeSearchFixture(t *testing.T) {
	t.Helper()
	files := map[string]string{
		".gitignore":      "build/\n*.log\n/vendor\n",
		"main.go":         "package main\nfunc Handler() {}\n",
		"util/strings.go": "package util\nfunc handlerName() {}\n",
		"build/out.go":    "func Handler() {}\n",
		"debug.log":       "Handler crashed\n",
		"vendor/lib/x.go": "func Handler() {}\n",
		"docs/notes.md":   "Handler docs\n",
	}
	for name, content := range files {
		if err := os.MkdirAll(dirOf(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func dirOf(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[:i]
	}
	return "."
}

func checkIgnoredSearch(t *testing.T) {
	t.Helper()
	matches, _, err := GrepFiles(".", GrepOptions{Query: "handler"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(matches, "\n")
	for _, ignored := range []string{"build/", "debug.log", "vendor/"} {
		if strings.Contains(got, ignored) {
			t.Errorf("expected %s to be skipped:\n%s", ignored, got)
		}
	}
	if !strings.Contains(got, "main.go:2:") || !strings.Contains(got, "util/strings.go:2:") {
		t.Errorf("expected the tracked files:\n%s", got)
	}

	all, _, _ := GrepFiles(".", GrepOptions{Query: "handler", IncludeIgnored: true})
	if !strings.Contains(strings.Join(all, "\n"), "build/out.go") {
		t.Error("expected include_ignored to search ignored files")
	}

	files, _, _ := FindFiles(".", "*.go", 0, false)
	if strings.Contains(strings.Join(files, " "), "build") || len(files) != 2 {
		t.Errorf("find_files: %v", files)
	}
	tree, _, _ := TreeDir(".", 0)
	if strings.Contains(strings.Join(tree, "\n"), "build/") {
		t.Errorf("tree_dir lists ignored dirs:\n%s", strings.Join(tree, "\n"))
	}
}

func TestSearchSkipsIgnoredFilesWithoutGit(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	t.Setenv("GIT_DIR", workspace+"/no-such-git-dir")
	writeSearchFixture(t)
	checkIgnoredSearch(t)
}

func TestSearchSkipsIgnoredFilesInGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workspace := t.TempDir()
	t.Chdir(workspace)
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git init failed: %s", out)
	}
	writeSearchFixture(t)
	checkIgnoredSearch(t)
}

func TestGrepRegexAndGlob(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	writeSearchFixture(t)

	matches, _, err := GrepFiles(".", GrepOptions{Query: `func [A-Z]\w+\(`, Regex: true, CaseSensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || !strings.HasPrefix(matches[0], "main.go:2:") {
		t.Fatalf("regex matches: %v", matches)
	}
	if matches, _, _ := GrepFiles(".", GrepOptions{Query: "handler", Glob: "*.md"}); len(matches) != 1 || !strings.HasPrefix(matches[0], "docs/notes.md") {
		t.Fatalf("glob matches: %v", matches)
	}
	if _, _, err := GrepFiles(".", GrepOptions{Query: "(", Regex: true}); err == nil {
		t.Fatal("expected an invalid regex to fail")
	}
}

func TestReadFileLines(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	os.WriteFile("f.txt", []byte("1\n2\n3\n4\n5\n"), 0o644)

	text, first, last, total, err := ReadFileLines("f.txt", 2, 3)
	if err != nil || text != "2\n3\n4" || first != 2 || last != 4 || total != 5 {
		t.Fatalf("got %q %d-%d of %d (%v)", text, first, last, total, err)
	}
	if text, _, _, _, _ := ReadFileLines("f.txt", 4, 0); text != "4\n5" {
		t.Fatalf("to the end: %q", text)
	}
	if _, _, _, _, err := ReadFileLines("f.txt", 9, 1); err == nil {
		t.Fatal("expected an offset past the end to fail")
	}
	if _, _, _, _, err := ReadFileLines(".env", 1, 1); err == nil {
		t.Fatal("expected secret files to stay closed")
	}
}

func TestTreeDirReturnsRecursiveTree(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	if err := os.MkdirAll(filepath.Join(root, "pkg", "nested"), 0755); err != nil {
		t.Fatalf("create directories: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main"), 0644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "nested", "worker.go"), []byte("package nested"), 0644); err != nil {
		t.Fatalf("seed worker.go: %v", err)
	}

	lines, truncated, err := TreeDir(".", 20)
	if err != nil {
		t.Fatalf("tree dir: %v", err)
	}
	if truncated {
		t.Fatal("did not expect tree output to be truncated")
	}

	tree := strings.Join(lines, "\n")
	if !strings.Contains(tree, "./") || !strings.Contains(tree, "main.go") || !strings.Contains(tree, "pkg/") || !strings.Contains(tree, "worker.go") {
		t.Fatalf("unexpected tree output %q", tree)
	}
}

func TestTreeDirSkipsInternalDirectories(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	if err := os.MkdirAll(filepath.Join(root, ".git"), 0755); err != nil {
		t.Fatalf("create .git: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".goat"), 0755); err != nil {
		t.Fatalf("create .goat: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "hidden.txt"), []byte("hidden"), 0644); err != nil {
		t.Fatalf("seed .git file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".goat", "history.jsonl"), []byte("hidden"), 0644); err != nil {
		t.Fatalf("seed .goat file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "visible.txt"), []byte("visible"), 0644); err != nil {
		t.Fatalf("seed visible file: %v", err)
	}

	lines, _, err := TreeDir(".", 20)
	if err != nil {
		t.Fatalf("tree dir: %v", err)
	}

	tree := strings.Join(lines, "\n")
	if strings.Contains(tree, ".git") || strings.Contains(tree, ".goat") {
		t.Fatalf("expected internal directories to be skipped, got %q", tree)
	}
	if !strings.Contains(tree, "visible.txt") {
		t.Fatalf("expected visible file to appear, got %q", tree)
	}
}

func TestFindFilesReturnsRelativeMatches(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	if err := os.MkdirAll(filepath.Join(root, "pkg", "nested"), 0755); err != nil {
		t.Fatalf("create directories: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main"), 0644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "nested", "worker.go"), []byte("package nested"), 0644); err != nil {
		t.Fatalf("seed worker.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello"), 0644); err != nil {
		t.Fatalf("seed readme: %v", err)
	}

	matches, truncated, err := findFiles(".", "*.go", 10)
	if err != nil {
		t.Fatalf("find files: %v", err)
	}
	if truncated {
		t.Fatal("did not expect results to be truncated")
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d (%v)", len(matches), matches)
	}
	if matches[0] != "main.go" {
		t.Fatalf("expected first match to be main.go, got %q", matches[0])
	}
	if matches[1] != "pkg/nested/worker.go" {
		t.Fatalf("expected nested match, got %q", matches[1])
	}
}

func TestFindFilesAndGrepFilesSkipInternalDirectories(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	if err := os.MkdirAll(filepath.Join(root, ".git"), 0755); err != nil {
		t.Fatalf("create .git: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".goat"), 0755); err != nil {
		t.Fatalf("create .goat: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "hidden.txt"), []byte("secret needle\n"), 0644); err != nil {
		t.Fatalf("seed .git file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".goat", "hidden.txt"), []byte("secret needle\n"), 0644); err != nil {
		t.Fatalf("seed .goat file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "visible.txt"), []byte("public needle\n"), 0644); err != nil {
		t.Fatalf("seed visible file: %v", err)
	}

	files, _, err := findFiles(".", "*.txt", 10)
	if err != nil {
		t.Fatalf("find files: %v", err)
	}
	if len(files) != 1 || files[0] != "visible.txt" {
		t.Fatalf("expected only visible file, got %v", files)
	}

	matches, _, err := grepFiles(".", "needle", false, 10)
	if err != nil {
		t.Fatalf("grep files: %v", err)
	}
	if len(matches) != 1 || !strings.Contains(matches[0], "visible.txt:1:public needle") {
		t.Fatalf("expected only visible grep match, got %v", matches)
	}
}

func TestGrepFilesFindsMatchesRecursively(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0755); err != nil {
		t.Fatalf("create directories: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n// magic needle\n"), 0644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "worker.go"), []byte("package pkg\nconst note = \"Needle inside\"\n"), 0644); err != nil {
		t.Fatalf("seed worker.go: %v", err)
	}

	matches, truncated, err := grepFiles(".", "needle", false, 10)
	if err != nil {
		t.Fatalf("grep files: %v", err)
	}
	if truncated {
		t.Fatal("did not expect grep results to be truncated")
	}
	if len(matches) != 2 {
		t.Fatalf("expected 2 matches, got %d (%v)", len(matches), matches)
	}
	if !strings.Contains(matches[0], "main.go:2:// magic needle") {
		t.Fatalf("expected main.go match, got %q", matches[0])
	}
	if !strings.Contains(matches[1], "pkg/worker.go:2:const note = \"Needle inside\"") {
		t.Fatalf("expected worker.go match, got %q", matches[1])
	}
}
