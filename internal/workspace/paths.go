package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// StateDirName starts the paths of goat's own files, such as ".goat/history.jsonl",
// which ResolveStatePath maps to the workspace's state directory. Older versions kept
// them in a .goat directory in the workspace; file tools still never open one.
const StateDirName = ".goat"

// isMissing reports whether err means a path does not exist, including when one of its
// parents is now a file rather than a directory.
func isMissing(err error) bool {
	return os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)
}

func escapesRoot(relPath string) bool {
	return relPath == ".." || strings.HasPrefix(relPath, ".."+string(os.PathSeparator))
}

// IsStateDirName also matches spellings that name the same directory on
// case-insensitive filesystems and on Windows, which ignores trailing dots and spaces.
func IsStateDirName(name string) bool {
	return strings.EqualFold(strings.TrimRight(name, ". "), StateDirName)
}

func isStatePath(relPath string) bool {
	first, _, _ := strings.Cut(filepath.ToSlash(relPath), "/")
	return IsStateDirName(first)
}

// isInsideExistingDir reports whether path is dir or lies inside it, comparing file
// identity so that symlinks, case variants and short names cannot hide the match.
func isInsideExistingDir(path, dir string) bool {
	dirInfo, err := os.Stat(dir)
	if err != nil || !dirInfo.IsDir() {
		return false
	}

	for current := path; ; current = filepath.Dir(current) {
		if info, err := os.Stat(current); err == nil && os.SameFile(info, dirInfo) {
			return true
		}
		if filepath.Dir(current) == current {
			return false
		}
	}
}

// sameExistingFile reports whether both paths exist and are the same file.
func sameExistingFile(firstResolvedPath, secondResolvedPath string) bool {
	firstInfo, err := os.Stat(firstResolvedPath)
	if err != nil {
		return false
	}
	secondInfo, err := os.Stat(secondResolvedPath)
	return err == nil && os.SameFile(firstInfo, secondInfo)
}

// resolveInWorkspace resolves a path lexically inside the workspace.
func resolveInWorkspace(path string) (string, string, error) {
	if strings.TrimSpace(path) == "" {
		return "", "", fmt.Errorf("path is required")
	}
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if filepath.IsAbs(cleanPath) {
		return "", "", fmt.Errorf("path must be relative to the workspace")
	}

	workspaceRoot, err := os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("determine workspace root: %w", err)
	}

	resolvedPath := filepath.Join(workspaceRoot, cleanPath)
	relPath, err := filepath.Rel(workspaceRoot, resolvedPath)
	if err != nil {
		return "", "", fmt.Errorf("resolve path: %w", err)
	}
	if escapesRoot(relPath) {
		return "", "", fmt.Errorf("path escapes the workspace")
	}

	return resolvedPath, relPath, nil
}

// ResolvePath resolves a path the model asked for. Besides staying inside the
// workspace lexically, the path must not reach outside it, or into goat's state
// directory, through a symlink.
func ResolvePath(path string) (string, string, error) {
	resolvedPath, relPath, err := resolveInWorkspace(path)
	if err != nil {
		return "", "", err
	}
	if isStatePath(relPath) {
		return "", "", fmt.Errorf("%s is reserved for goat's internal state", StateDirName)
	}
	if isSecretFileName(filepath.Base(relPath)) {
		return "", "", errSecretFile(relPath)
	}

	workspaceRoot, err := os.Getwd()
	if err != nil {
		return "", "", fmt.Errorf("determine workspace root: %w", err)
	}
	realRelPath, err := realPathRelativeToRoot(workspaceRoot, resolvedPath)
	if err != nil {
		return "", "", err
	}
	if escapesRoot(realRelPath) {
		return "", "", fmt.Errorf("path escapes the workspace through a symlink")
	}
	if isStatePath(realRelPath) || isInsideExistingDir(resolvedPath, filepath.Join(workspaceRoot, StateDirName)) {
		return "", "", fmt.Errorf("%s is reserved for goat's internal state", StateDirName)
	}
	if isSecretFileName(filepath.Base(realRelPath)) {
		return "", "", errSecretFile(relPath)
	}
	if dir, ok := protectedDirOf(resolvedPath); ok {
		return "", "", errProtectedDir(relPath, dir)
	}

	return resolvedPath, relPath, nil
}

// realPathRelativeToRoot resolves symlinks in the longest existing prefix of
// resolvedPath and returns where the path really points, relative to the real root.
func realPathRelativeToRoot(workspaceRoot, resolvedPath string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}

	existing := resolvedPath
	var missing []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !isMissing(err) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		missing = append([]string{filepath.Base(existing)}, missing...)
		existing = parent
	}

	realExisting, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", fmt.Errorf("resolve symlinks: %w", err)
	}

	return filepath.Rel(realRoot, filepath.Join(append([]string{realExisting}, missing...)...))
}

func workspaceRelativePath(resolvedPath string) (string, error) {
	workspaceRoot, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("determine workspace root: %w", err)
	}

	relPath, err := filepath.Rel(workspaceRoot, resolvedPath)
	if err != nil {
		return "", fmt.Errorf("resolve relative path: %w", err)
	}

	return filepath.ToSlash(relPath), nil
}
