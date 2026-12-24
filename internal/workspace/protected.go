package workspace

import (
	"fmt"
	"os"
	"path/filepath"
)

// protectedDirs are directories file tools never open or search, such as goat's config
// directory with the user's keys, which a workspace such as the home directory contains.
var protectedDirs []protectedDir

type protectedDir struct {
	path string
	// what says what the directory is, for refusals: "goat's config directory, which
	// holds the user's keys".
	what string
}

// ProtectDir keeps file tools out of dir and everything in it, including through a
// symlink or another path to it. what describes it in refusals.
func ProtectDir(dir, what string) {
	if dir == "" {
		return
	}
	if abs, err := filepath.Abs(dir); err == nil {
		protectedDirs = append(protectedDirs, protectedDir{path: abs, what: what})
	}
}

// ResetProtectedDirs forgets every protected directory, for tests.
func ResetProtectedDirs() { protectedDirs = nil }

// protectedDirOf returns the protected directory a path is inside, by name or as the
// same file.
func protectedDirOf(path string) (protectedDir, bool) {
	for _, dir := range protectedDirs {
		if rel, err := filepath.Rel(dir.path, path); err == nil && !escapesRoot(rel) {
			return dir, true
		}
		if isInsideExistingDir(path, dir.path) {
			return dir, true
		}
	}
	return protectedDir{}, false
}

func inProtectedDir(path string) bool {
	_, ok := protectedDirOf(path)
	return ok
}

// protectedDirWithin returns a protected directory inside the directory at path, which
// copying, moving or deleting path would take along.
func protectedDirWithin(path string) (protectedDir, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return protectedDir{}, false
	}
	for _, dir := range protectedDirs {
		for ancestor := dir.path; ; ancestor = filepath.Dir(ancestor) {
			if ancestorInfo, err := os.Stat(ancestor); err == nil && os.SameFile(info, ancestorInfo) {
				return dir, true
			}
			if filepath.Dir(ancestor) == ancestor {
				break
			}
		}
	}
	return protectedDir{}, false
}

func errProtectedDir(relPath string, dir protectedDir) error {
	return fmt.Errorf("%s is in %s, so file tools do not open it", filepath.ToSlash(relPath), dir.what)
}

// refuseProtectedWithin refuses a directory holding a protected one, such as goat's
// config or state directory in the home directory: copying, moving or deleting it would
// take that along.
func refuseProtectedWithin(resolvedPath, path string) error {
	if dir, ok := protectedDirWithin(resolvedPath); ok {
		return fmt.Errorf("%s holds %s, so file tools do not copy, move or delete it", filepath.ToSlash(filepath.Clean(path)), dir.what)
	}
	return nil
}
