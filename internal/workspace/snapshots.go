package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const defaultSnapshotsRoot = StateDirName + "/snapshots"

// unreferencedSnapshotGracePeriod is how old an unrecorded snapshot must be before
// it is treated as abandoned.
const unreferencedSnapshotGracePeriod = time.Hour

type capturedPathState struct {
	IsDir bool
	Mode  fs.FileMode
	Data  []byte
}

var errSnapshotMissing = errors.New("the undo snapshot is missing")

// recordSnapshotPath derives a record's snapshot directory from its ID rather than
// trusting the path stored in operations.json, which is later deleted recursively.
func recordSnapshotPath(record operationRecord) (string, error) {
	if !operationIDPattern.MatchString(record.ID) {
		return "", fmt.Errorf("invalid operation id %q", record.ID)
	}
	return operationSnapshotPath(record.ID), nil
}

func operationSnapshotPath(id string) string {
	return filepath.ToSlash(filepath.Join(defaultSnapshotsRoot, id, "before"))
}

// regularFileIdentity returns the identity of the regular file at relPath, or "".
func regularFileIdentity(relPath string) string {
	resolvedPath, _, err := ResolvePath(relPath)
	if err != nil {
		return ""
	}
	info, err := os.Lstat(resolvedPath)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return fileIdentity(info)
}

// topmostMissingParent returns the highest parent directory of relPath that does not
// exist yet, or "" when its parent already exists.
func topmostMissingParent(relPath string) (string, error) {
	top := ""
	for dir := path.Dir(relPath); dir != "."; dir = path.Dir(dir) {
		resolvedDir, _, err := ResolvePath(dir)
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(resolvedDir); err == nil {
			break
		} else if !isMissing(err) {
			return "", err
		}
		top = dir
	}
	return top, nil
}

// removeCreatedParents removes the now-empty parent directories an operation created.
func removeCreatedParents(record operationRecord) {
	for relPath, top := range record.CreatedParents {
		parent := path.Dir(relPath)
		if parent != top && !strings.HasPrefix(parent, top+"/") {
			continue
		}

		// Walk down from the topmost created directory and stop at the first entry that
		// is no longer a real directory, so nothing reached through a symlink put there
		// since is removed.
		var created []string
		dir := top
		for _, component := range append([]string{""}, strings.Split(strings.TrimPrefix(strings.TrimPrefix(parent, top), "/"), "/")...) {
			if component != "" {
				dir = path.Join(dir, component)
			}
			resolvedDir, _, err := ResolvePath(dir)
			if err != nil {
				break
			}
			if info, err := os.Lstat(resolvedDir); err != nil || !info.IsDir() {
				break
			}
			created = append(created, resolvedDir)
		}

		// os.Remove only removes empty directories, so anything added since stays.
		for i := len(created) - 1; i >= 0; i-- {
			if err := os.Remove(created[i]); err != nil && !isMissing(err) {
				break
			}
		}
	}
}

func createOperationSnapshot(record operationRecord) error {
	snapshotPath, err := recordSnapshotPath(record)
	if err != nil {
		return err
	}
	resolvedSnapshotRoot, _, err := ResolveStatePath(snapshotPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(resolvedSnapshotRoot, 0700); err != nil {
		return err
	}

	for _, filePath := range record.Paths {
		if err := snapshotWorkspacePath(filePath, resolvedSnapshotRoot); err != nil {
			return err
		}
	}

	return nil
}

func cleanupOperationSnapshot(record operationRecord) {
	snapshotPath, err := recordSnapshotPath(record)
	if err != nil {
		return
	}
	resolvedSnapshotRoot, _, err := ResolveStatePath(snapshotPath)
	if err != nil {
		return
	}
	_ = removeAllMakingWritable(filepath.Dir(resolvedSnapshotRoot))
}

func snapshotWorkspacePath(filePath, resolvedSnapshotRoot string) error {
	resolvedPath, relPath, err := ResolvePath(filePath)
	if err != nil {
		return err
	}

	info, err := os.Lstat(resolvedPath)
	if err != nil {
		if isMissing(err) {
			return nil
		}
		return err
	}

	destinationPath := filepath.Join(resolvedSnapshotRoot, filepath.FromSlash(relPath))
	return copyResolvedPath(resolvedPath, destinationPath, info)
}

func copyResolvedPath(sourceResolvedPath, destinationResolvedPath string, info fs.FileInfo) error {
	if info.IsDir() {
		return copyResolvedDirectory(sourceResolvedPath, destinationResolvedPath)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported file type at %s", filepath.Clean(sourceResolvedPath))
	}
	return copyResolvedRegularFile(sourceResolvedPath, destinationResolvedPath, info.Mode())
}

func copyResolvedRegularFile(sourceResolvedPath, destinationResolvedPath string, mode fs.FileMode) error {
	data, err := os.ReadFile(sourceResolvedPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destinationResolvedPath), 0755); err != nil {
		return err
	}
	// WriteFile reuses an existing file, keeping its name and hard links; Chmod then
	// applies the exact mode, which the umask may have narrowed for a new file.
	if err := os.WriteFile(destinationResolvedPath, data, mode.Perm()); err != nil {
		return err
	}
	return os.Chmod(destinationResolvedPath, mode.Perm())
}

// copyResolvedDirectory creates directories writable by the owner while it fills them,
// then gives them the source's mode, so read-only directories can be copied. Directories
// that already exist at the destination keep their own mode.
func copyResolvedDirectory(sourceResolvedPath, destinationResolvedPath string) error {
	type createdDir struct {
		path string
		mode fs.FileMode
	}
	var createdDirs []createdDir

	err := filepath.Walk(sourceResolvedPath, func(currentPath string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type at %s", filepath.Clean(currentPath))
		}

		relPath, err := filepath.Rel(sourceResolvedPath, currentPath)
		if err != nil {
			return err
		}
		destinationPath := destinationResolvedPath
		if relPath != "." {
			destinationPath = filepath.Join(destinationResolvedPath, relPath)
		}

		if info.IsDir() {
			if existing, err := os.Lstat(destinationPath); err == nil {
				if !existing.IsDir() {
					return fmt.Errorf("%s exists and is not a directory", filepath.Clean(destinationPath))
				}
				return nil
			} else if !os.IsNotExist(err) {
				return err
			}
			createdDirs = append(createdDirs, createdDir{path: destinationPath, mode: dirMode(info.Mode())})
			return os.MkdirAll(destinationPath, info.Mode().Perm()|0700)
		}

		return copyResolvedRegularFile(currentPath, destinationPath, info.Mode())
	})
	if err != nil {
		return err
	}

	for i := len(createdDirs) - 1; i >= 0; i-- {
		if err := os.Chmod(createdDirs[i].path, createdDirs[i].mode); err != nil {
			return err
		}
	}
	return nil
}

func removeWorkspacePathIfExists(filePath string) error {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return err
	}

	if _, err := os.Lstat(resolvedPath); err != nil {
		if isMissing(err) {
			return nil
		}
		return err
	}

	return removeAllMakingWritable(resolvedPath)
}

// dirMode keeps the permission and special bits that os.Chmod can set.
func dirMode(mode fs.FileMode) fs.FileMode {
	return mode & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)
}

// removeAllMakingWritable works like os.RemoveAll, but when read-only directories
// block the removal it makes them owner-writable and tries again. If that still fails,
// the directories that remain get their original modes back.
func removeAllMakingWritable(resolvedPath string) error {
	err := os.RemoveAll(resolvedPath)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if info, statErr := os.Lstat(resolvedPath); statErr != nil || !info.IsDir() {
		return err
	}

	type changedDir struct {
		path string
		mode fs.FileMode
	}
	var changedDirs []changedDir
	_ = filepath.WalkDir(resolvedPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.IsDir() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || info.Mode().Perm()&0700 == 0700 {
			return nil
		}
		if os.Chmod(path, dirMode(info.Mode())|0700) == nil {
			changedDirs = append(changedDirs, changedDir{path: path, mode: dirMode(info.Mode())})
		}
		return nil
	})

	if err := os.RemoveAll(resolvedPath); err != nil {
		// Restore children before parents, while the parents are still searchable.
		for i := len(changedDirs) - 1; i >= 0; i-- {
			if _, statErr := os.Lstat(changedDirs[i].path); statErr == nil {
				_ = os.Chmod(changedDirs[i].path, changedDirs[i].mode)
			}
		}
		return err
	}
	return nil
}

// workspaceMatchesSnapshot reports whether the record's paths are exactly as they were
// when its snapshot was taken.
func workspaceMatchesSnapshot(record operationRecord) bool {
	current, err := captureWorkspaceState(record.Paths)
	if err != nil {
		return false
	}
	snapshot, err := captureSnapshotState(record)
	if err != nil {
		return false
	}

	// The snapshot also holds the parent directories of each path; compare only the paths.
	compared := 0
	for key, entry := range snapshot {
		if !stateKeyWithinPaths(key, record.Paths) {
			continue
		}
		compared++
		other, ok := current[key]
		if !ok || other.IsDir != entry.IsDir || !bytes.Equal(other.Data, entry.Data) {
			return false
		}
	}
	return compared == len(current)
}

const keepSnapshotMarker = "KEEP"

// keepOperationSnapshot marks a snapshot that no record refers to as one to keep, and
// returns its location for the user.
func keepOperationSnapshot(record operationRecord) string {
	snapshotPath, err := recordSnapshotPath(record)
	if err != nil {
		return "(unknown)"
	}
	resolvedSnapshotRoot, relPath, err := ResolveStatePath(snapshotPath)
	if err != nil {
		return "(unknown)"
	}
	_ = os.WriteFile(filepath.Join(filepath.Dir(resolvedSnapshotRoot), keepSnapshotMarker), nil, 0600)
	return filepath.ToSlash(relPath)
}

// removeUnreferencedSnapshots deletes snapshot directories that no record points to,
// such as those left by a log that was set aside or by an interrupted operation. Recent
// directories are kept, since another goat process may still be in the middle of the
// mutation that created them.
func removeUnreferencedSnapshots(records []operationRecord) {
	resolvedRoot, _, err := ResolveStatePath(defaultSnapshotsRoot)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(resolvedRoot)
	if err != nil {
		return
	}

	referenced := make(map[string]struct{}, len(records))
	for _, record := range records {
		referenced[record.ID] = struct{}{}
	}
	for _, entry := range entries {
		if _, ok := referenced[entry.Name()]; ok {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < unreferencedSnapshotGracePeriod {
			continue
		}
		if _, err := os.Lstat(filepath.Join(resolvedRoot, entry.Name(), keepSnapshotMarker)); err == nil {
			continue
		}
		_ = removeAllMakingWritable(filepath.Join(resolvedRoot, entry.Name()))
	}
}

func operationSnapshotExists(record operationRecord) bool {
	snapshotPath, err := recordSnapshotPath(record)
	if err != nil {
		return false
	}
	resolvedSnapshotRoot, _, err := ResolveStatePath(snapshotPath)
	if err != nil {
		return false
	}
	info, err := os.Stat(resolvedSnapshotRoot)
	return err == nil && info.IsDir()
}

func restoreOperationSnapshot(record operationRecord) error {
	// Validate the recorded paths again: operations.json lives on disk and could be edited.
	paths, err := normalizeOperationPaths(record.Paths)
	if err != nil {
		return fmt.Errorf("invalid operation record: %w", err)
	}

	// Every record gets a snapshot directory, even when its paths did not exist yet.
	// Check it is there before deleting anything it is meant to replace.
	snapshotPath, err := recordSnapshotPath(record)
	if err != nil {
		return err
	}
	resolvedSnapshotRoot, _, err := ResolveStatePath(snapshotPath)
	if err != nil {
		return err
	}
	if !operationSnapshotExists(record) {
		return fmt.Errorf("%w for %s on %s; nothing was restored", errSnapshotMissing, record.Kind, strings.Join(record.Paths, ", "))
	}

	sort.Slice(paths, func(i, j int) bool {
		return len(paths[i]) > len(paths[j])
	})
	for _, filePath := range paths {
		// A file that is still the same file is rewritten in place below, which keeps its
		// on-disk name (case included) and its hard links. Any other file now at the path
		// is replaced, so its other hard links are never written to.
		if restoreInPlace(record, resolvedSnapshotRoot, filePath) {
			continue
		}
		if err := removeWorkspacePathIfExists(filePath); err != nil {
			return err
		}
	}

	// Copy back only each recorded path's own subtree, never its parent directories.
	// Each destination is validated right before it is written, because restoring one
	// path can change where a symlink in another path's parents leads.
	for i := len(paths) - 1; i >= 0; i-- {
		sourcePath := filepath.Join(resolvedSnapshotRoot, filepath.FromSlash(paths[i]))
		info, err := os.Lstat(sourcePath)
		if os.IsNotExist(err) {
			continue // the path did not exist before the operation
		} else if err != nil {
			return err
		}

		destinationPath, _, err := ResolvePath(paths[i])
		if err != nil {
			return fmt.Errorf("restore %s: %w", paths[i], err)
		}
		err = copyResolvedPath(sourcePath, destinationPath, info)
		if err != nil && errors.Is(err, fs.ErrPermission) && info.Mode().IsRegular() {
			// The file kept in place may have become read-only; replace it instead.
			if removeErr := removeWorkspacePathIfExists(paths[i]); removeErr == nil {
				err = copyResolvedPath(sourcePath, destinationPath, info)
			}
		}
		if err != nil {
			return err
		}
	}

	removeCreatedParents(record)
	return nil
}

func restoreInPlace(record operationRecord, resolvedSnapshotRoot, relPath string) bool {
	recorded := record.FileIdentities[relPath]
	if recorded == "" {
		return false
	}
	snapshotInfo, err := os.Lstat(filepath.Join(resolvedSnapshotRoot, filepath.FromSlash(relPath)))
	if err != nil || !snapshotInfo.Mode().IsRegular() {
		return false
	}
	return regularFileIdentity(relPath) == recorded
}

func captureWorkspaceState(paths []string) (map[string]capturedPathState, error) {
	normalizedPaths, err := normalizeOperationPaths(paths)
	if err != nil {
		return nil, err
	}

	state := map[string]capturedPathState{}
	for _, filePath := range normalizedPaths {
		resolvedPath, relPath, err := ResolvePath(filePath)
		if err != nil {
			return nil, err
		}
		if err := collectResolvedPathState(resolvedPath, filepath.ToSlash(relPath), state); err != nil {
			return nil, err
		}
	}

	return state, nil
}

func captureSnapshotState(record operationRecord) (map[string]capturedPathState, error) {
	snapshotPath, err := recordSnapshotPath(record)
	if err != nil {
		return nil, err
	}
	resolvedSnapshotRoot, _, err := ResolveStatePath(snapshotPath)
	if err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(resolvedSnapshotRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]capturedPathState{}, nil
		}
		return nil, err
	}

	state := map[string]capturedPathState{}
	for _, entry := range entries {
		sourcePath := filepath.Join(resolvedSnapshotRoot, entry.Name())
		if err := collectResolvedPathState(sourcePath, filepath.ToSlash(entry.Name()), state); err != nil {
			return nil, err
		}
	}

	return state, nil
}

func collectResolvedPathState(resolvedPath, keyRoot string, state map[string]capturedPathState) error {
	info, err := os.Lstat(resolvedPath)
	if err != nil {
		if isMissing(err) {
			return nil
		}
		return err
	}

	if info.IsDir() {
		return filepath.Walk(resolvedPath, func(currentPath string, currentInfo os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if !currentInfo.IsDir() && !currentInfo.Mode().IsRegular() {
				return fmt.Errorf("unsupported file type at %s", filepath.Clean(currentPath))
			}

			relPath, err := filepath.Rel(resolvedPath, currentPath)
			if err != nil {
				return err
			}
			key := keyRoot
			if relPath != "." {
				key = path.Join(keyRoot, filepath.ToSlash(relPath))
			}

			entry := capturedPathState{IsDir: currentInfo.IsDir(), Mode: currentInfo.Mode()}
			if currentInfo.Mode().IsRegular() {
				data, err := os.ReadFile(currentPath)
				if err != nil {
					return err
				}
				entry.Data = data
			}
			state[key] = entry
			return nil
		})
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("unsupported file type at %s", filepath.Clean(resolvedPath))
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return err
	}
	state[keyRoot] = capturedPathState{IsDir: false, Mode: info.Mode(), Data: data}
	return nil
}

func transplantStateRoot(state map[string]capturedPathState, oldRoot, newRoot string) map[string]capturedPathState {
	oldRoot = filepath.ToSlash(filepath.Clean(oldRoot))
	newRoot = filepath.ToSlash(filepath.Clean(newRoot))

	transplanted := make(map[string]capturedPathState, len(state))
	for key, entry := range state {
		mappedKey := newRoot
		if key != oldRoot {
			suffix := strings.TrimPrefix(key, oldRoot)
			suffix = strings.TrimPrefix(suffix, "/")
			if suffix != "" {
				mappedKey = path.Join(newRoot, suffix)
			}
		}
		transplanted[mappedKey] = entry
	}

	return transplanted
}
