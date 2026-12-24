package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func ensureDirectoryPath(dirPath string) (os.FileInfo, error) {
	resolvedPath, _, err := ResolvePath(dirPath)
	if err != nil {
		return nil, err
	}
	if err := refuseProtectedWithin(resolvedPath, dirPath); err != nil {
		return nil, err
	}

	info, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", filepath.Clean(dirPath))
	}

	return info, nil
}

func destinationPathAvailableForPath(filePath string, overwrite bool) error {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return err
	}
	if err := refuseProtectedWithin(resolvedPath, filePath); err != nil {
		return err
	}

	if _, err := os.Stat(resolvedPath); err == nil {
		if !overwrite {
			return fmt.Errorf("destination %s already exists", filepath.Clean(filePath))
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	return nil
}

func pathsOverlap(firstResolvedPath, secondResolvedPath string) bool {
	if firstResolvedPath == secondResolvedPath {
		return true
	}
	// Compare file identity as well, so case variants and symlinked aliases of the
	// same directory are caught.
	if isInsideExistingDir(firstResolvedPath, secondResolvedPath) || isInsideExistingDir(secondResolvedPath, firstResolvedPath) {
		return true
	}

	relToSecond, err := filepath.Rel(firstResolvedPath, secondResolvedPath)
	if err == nil && relToSecond != ".." && !strings.HasPrefix(relToSecond, ".."+string(os.PathSeparator)) {
		return true
	}

	relToFirst, err := filepath.Rel(secondResolvedPath, firstResolvedPath)
	if err == nil && relToFirst != ".." && !strings.HasPrefix(relToFirst, ".."+string(os.PathSeparator)) {
		return true
	}

	return false
}

func validateDirectoryTransfer(sourcePath, destinationPath string, overwrite bool) (string, string, error) {
	if filepath.Clean(sourcePath) == filepath.Clean(destinationPath) {
		return "", "", fmt.Errorf("source and destination must be different")
	}
	if _, err := ensureDirectoryPath(sourcePath); err != nil {
		return "", "", err
	}
	if err := destinationPathAvailableForPath(destinationPath, overwrite); err != nil {
		return "", "", err
	}

	resolvedSourcePath, _, err := ResolvePath(sourcePath)
	if err != nil {
		return "", "", err
	}
	resolvedDestinationPath, _, err := ResolvePath(destinationPath)
	if err != nil {
		return "", "", err
	}
	if pathsOverlap(resolvedSourcePath, resolvedDestinationPath) {
		return "", "", fmt.Errorf("source and destination directories must not overlap")
	}

	return resolvedSourcePath, resolvedDestinationPath, nil
}

// CopyDir copies a directory tree within the workspace and records the change for
// undo.
func CopyDir(sourcePath, destinationPath string, overwrite bool) error {
	resolvedSourcePath, resolvedDestinationPath, err := validateDirectoryTransfer(sourcePath, destinationPath, overwrite)
	if err != nil {
		return err
	}

	return withRecordedMutation("copy_dir", []string{destinationPath}, func() error {
		if overwrite {
			if err := removeWorkspacePathIfExists(destinationPath); err != nil {
				return err
			}
		}
		return copyResolvedDirectory(resolvedSourcePath, resolvedDestinationPath)
	})
}

// PreviewCopyDir describes what CopyDir would do without changing anything.
func PreviewCopyDir(sourcePath, destinationPath string, overwrite bool) (string, error) {
	if _, _, err := validateDirectoryTransfer(sourcePath, destinationPath, overwrite); err != nil {
		return "", err
	}

	sourceState, err := captureWorkspaceState([]string{sourcePath})
	if err != nil {
		return "", err
	}
	destinationState, err := captureWorkspaceState([]string{destinationPath})
	if err != nil {
		return "", err
	}

	desiredState := transplantStateRoot(sourceState, sourcePath, destinationPath)
	return fmt.Sprintf("Preview for copy_dir from %s to %s:\n%s", filepath.ToSlash(filepath.Clean(sourcePath)), filepath.ToSlash(filepath.Clean(destinationPath)), renderStateDiff(destinationState, desiredState)), nil
}

// MoveDir moves or renames a directory within the workspace and records the change
// for undo.
func MoveDir(sourcePath, destinationPath string, overwrite bool) error {
	resolvedSourcePath, resolvedDestinationPath, err := validateDirectoryTransfer(sourcePath, destinationPath, overwrite)
	if err != nil {
		return err
	}

	return withRecordedMutation("move_dir", []string{sourcePath, destinationPath}, func() error {
		if overwrite {
			if err := removeWorkspacePathIfExists(destinationPath); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(resolvedDestinationPath), 0755); err != nil {
			return err
		}
		if err := os.Rename(resolvedSourcePath, resolvedDestinationPath); err == nil {
			return nil
		}
		if err := copyResolvedDirectory(resolvedSourcePath, resolvedDestinationPath); err != nil {
			return err
		}
		return removeWorkspacePathIfExists(sourcePath)
	})
}

// PreviewMoveDir describes what MoveDir would do without changing anything.
func PreviewMoveDir(sourcePath, destinationPath string, overwrite bool) (string, error) {
	if _, _, err := validateDirectoryTransfer(sourcePath, destinationPath, overwrite); err != nil {
		return "", err
	}

	currentState, err := captureWorkspaceState([]string{sourcePath, destinationPath})
	if err != nil {
		return "", err
	}
	sourceState, err := captureWorkspaceState([]string{sourcePath})
	if err != nil {
		return "", err
	}

	desiredState := transplantStateRoot(sourceState, sourcePath, destinationPath)
	return fmt.Sprintf("Preview for move_dir from %s to %s:\n%s", filepath.ToSlash(filepath.Clean(sourcePath)), filepath.ToSlash(filepath.Clean(destinationPath)), renderStateDiff(currentState, desiredState)), nil
}

// DeleteDir removes a directory tree and records the change for undo.
func DeleteDir(dirPath string) error {
	if _, err := ensureDirectoryPath(dirPath); err != nil {
		return err
	}

	return withRecordedMutation("delete_dir", []string{dirPath}, func() error {
		return removeWorkspacePathIfExists(dirPath)
	})
}

// PreviewDeleteDir describes what DeleteDir would remove without changing anything.
func PreviewDeleteDir(dirPath string) (string, error) {
	if _, err := ensureDirectoryPath(dirPath); err != nil {
		return "", err
	}

	currentState, err := captureWorkspaceState([]string{dirPath})
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("Preview for delete_dir on %s:\n%s", filepath.ToSlash(filepath.Clean(dirPath)), renderStateDiff(currentState, map[string]capturedPathState{})), nil
}
