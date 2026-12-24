package workspace

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const maxReadFileSize = 1 << 20

func readFile(filePath string) (string, error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return "", err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ReadFileForModel reads a file for read_file, refusing files too large to be useful
// once the output is truncated for the model.
func ReadFileForModel(filePath string) (string, error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return "", err
	}

	info, err := os.Stat(resolvedPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory; use read_dir or tree_dir", filepath.Clean(filePath))
	}
	if info.Size() > maxReadFileSize {
		return "", fmt.Errorf("%s is %d bytes, over the %d byte read_file limit; use grep_files or run_bash (for example sed -n '1,200p') to read part of it", filepath.Clean(filePath), info.Size(), maxReadFileSize)
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func readFileIfExists(filePath string) (string, bool, error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return "", false, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}

	return string(data), true, nil
}

func readFileBytes(filePath string) ([]byte, error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func readFileBytesIfExists(filePath string) ([]byte, bool, error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return nil, false, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}

	return data, true, nil
}

func rawWriteFile(filePath, content string) error {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(resolvedPath), 0755); err != nil {
		return err
	}

	return writeFileAtomic(resolvedPath, []byte(content), 0644)
}

// WriteFile creates or replaces a workspace file, creating its parent directories,
// and records the change for undo.
func WriteFile(filePath, content string) error {
	if strings.TrimSpace(filePath) == "" {
		return fmt.Errorf("missing path")
	}

	if resolvedPath, _, err := ResolvePath(filePath); err != nil {
		return err
	} else if info, err := os.Stat(resolvedPath); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a directory", filepath.Clean(filePath))
	}

	return withRecordedMutation("write_file", []string{filePath}, func() error {
		return rawWriteFile(filePath, content)
	})
}

// PreviewWriteFile describes what WriteFile would do, as a diff, without changing
// anything.
func PreviewWriteFile(filePath, content string) (string, error) {
	existingContent, exists, err := readFileIfExists(filePath)
	if err != nil {
		return "", err
	}

	cleanPath := filepath.ToSlash(filepath.Clean(filePath))
	oldLabel := "/dev/null"
	if exists {
		oldLabel = cleanPath
	}

	return fmt.Sprintf("Preview for write_file on %s:\n%s", cleanPath, buildTextDiff(oldLabel, cleanPath, existingContent, content)), nil
}

func applyEdit(content, oldText, newText string, replaceAll bool) (string, int, error) {
	if oldText == "" {
		return "", 0, fmt.Errorf("old_text must not be empty")
	}

	matchCount := strings.Count(content, oldText)
	if matchCount == 0 {
		return "", 0, fmt.Errorf("old_text not found")
	}
	if matchCount > 1 && !replaceAll {
		return "", 0, fmt.Errorf("old_text matched %d times; set replace_all to true to replace every match", matchCount)
	}

	updatedContent := content
	replaced := 1
	if replaceAll {
		updatedContent = strings.ReplaceAll(content, oldText, newText)
		replaced = matchCount
	} else {
		updatedContent = strings.Replace(content, oldText, newText, 1)
	}

	return updatedContent, replaced, nil
}

// EditFile replaces oldText with newText in a workspace file and returns how many
// replacements it made. Unless replaceAll is set, oldText must match exactly once.
func EditFile(filePath, oldText, newText string, replaceAll bool) (int, error) {
	if strings.TrimSpace(filePath) == "" {
		return 0, fmt.Errorf("missing path")
	}

	content, err := readFile(filePath)
	if err != nil {
		return 0, err
	}

	updatedContent, replaced, err := applyEdit(content, oldText, newText, replaceAll)
	if err != nil {
		if strings.Contains(err.Error(), "old_text not found") {
			return 0, fmt.Errorf("old_text not found in %s", filepath.Clean(filePath))
		}
		if strings.Contains(err.Error(), "old_text matched") {
			return 0, fmt.Errorf("%s in %s", err.Error(), filepath.Clean(filePath))
		}
		return 0, err
	}

	if err := withRecordedMutation("edit_file", []string{filePath}, func() error {
		return rawWriteFile(filePath, updatedContent)
	}); err != nil {
		return 0, err
	}

	return replaced, nil
}

// PreviewEditFile shows the diff EditFile would make without changing anything.
func PreviewEditFile(filePath, oldText, newText string, replaceAll bool) (string, error) {
	if strings.TrimSpace(filePath) == "" {
		return "", fmt.Errorf("missing path")
	}

	content, err := readFile(filePath)
	if err != nil {
		return "", err
	}

	updatedContent, replaced, err := applyEdit(content, oldText, newText, replaceAll)
	if err != nil {
		if strings.Contains(err.Error(), "old_text not found") {
			return "", fmt.Errorf("old_text not found in %s", filepath.Clean(filePath))
		}
		if strings.Contains(err.Error(), "old_text matched") {
			return "", fmt.Errorf("%s in %s", err.Error(), filepath.Clean(filePath))
		}
		return "", err
	}

	cleanPath := filepath.ToSlash(filepath.Clean(filePath))
	preview := buildTextDiff(cleanPath, cleanPath, content, updatedContent)
	return fmt.Sprintf("Preview for edit_file on %s:\nReplacements: %d\n%s", cleanPath, replaced, preview), nil
}

func ensureRegularFile(filePath string) (os.FileInfo, error) {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Clean(filePath))
	}
	return info, nil
}

func destinationPathAvailable(filePath string, overwrite bool) error {
	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return err
	}

	info, err := os.Stat(resolvedPath)
	if err == nil {
		if info.IsDir() {
			return fmt.Errorf("destination %s is a directory", filepath.Clean(filePath))
		}
		if !overwrite {
			return fmt.Errorf("destination %s already exists", filepath.Clean(filePath))
		}
		return nil
	}
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func rawCopyFile(sourcePath, destinationPath string) error {
	info, err := ensureRegularFile(sourcePath)
	if err != nil {
		return err
	}

	data, err := readFileBytes(sourcePath)
	if err != nil {
		return err
	}

	resolvedDestination, _, err := ResolvePath(destinationPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(resolvedDestination), 0755); err != nil {
		return err
	}

	return os.WriteFile(resolvedDestination, data, info.Mode().Perm())
}

// distinctTransferPaths rejects a source and destination that are the same directory
// entry spelled differently, such as a.txt and A.txt on a case-insensitive filesystem.
// Overwriting the destination would otherwise delete the source. Distinct hard links and
// symlinks are separate entries and are allowed.
func distinctTransferPaths(sourcePath, destinationPath string) error {
	if filepath.Clean(sourcePath) == filepath.Clean(destinationPath) {
		return fmt.Errorf("source and destination must be different")
	}

	resolvedSource, _, err := ResolvePath(sourcePath)
	if err != nil {
		return err
	}
	resolvedDestination, _, err := ResolvePath(destinationPath)
	if err != nil {
		return err
	}
	if sameDirectoryEntry(resolvedSource, resolvedDestination) {
		return fmt.Errorf("source %s and destination %s are the same file", filepath.Clean(sourcePath), filepath.Clean(destinationPath))
	}
	return nil
}

func sameDirectoryEntry(firstResolvedPath, secondResolvedPath string) bool {
	if !sameExistingFile(firstResolvedPath, secondResolvedPath) {
		return false
	}
	for _, candidate := range []string{firstResolvedPath, secondResolvedPath} {
		if info, err := os.Lstat(candidate); err != nil || info.Mode()&fs.ModeSymlink != 0 {
			return false
		}
	}
	normalize := func(name string) string { return strings.TrimRight(name, ". ") }
	return sameExistingFile(filepath.Dir(firstResolvedPath), filepath.Dir(secondResolvedPath)) &&
		strings.EqualFold(normalize(filepath.Base(firstResolvedPath)), normalize(filepath.Base(secondResolvedPath)))
}

// CopyFile copies a workspace file, refusing to replace an existing destination unless
// overwrite is set, and records the change for undo.
func CopyFile(sourcePath, destinationPath string, overwrite bool) error {
	if err := distinctTransferPaths(sourcePath, destinationPath); err != nil {
		return err
	}

	if _, err := ensureRegularFile(sourcePath); err != nil {
		return err
	}
	if err := destinationPathAvailable(destinationPath, overwrite); err != nil {
		return err
	}

	return withRecordedMutation("copy_file", []string{destinationPath}, func() error {
		return rawCopyFile(sourcePath, destinationPath)
	})
}

// PreviewCopyFile describes what CopyFile would do without changing anything.
func PreviewCopyFile(sourcePath, destinationPath string, overwrite bool) (string, error) {
	if err := distinctTransferPaths(sourcePath, destinationPath); err != nil {
		return "", err
	}

	if _, err := ensureRegularFile(sourcePath); err != nil {
		return "", err
	}
	if err := destinationPathAvailable(destinationPath, overwrite); err != nil {
		return "", err
	}

	sourceData, err := readFileBytes(sourcePath)
	if err != nil {
		return "", err
	}
	destinationData, exists, err := readFileBytesIfExists(destinationPath)
	if err != nil {
		return "", err
	}

	destinationLabel := filepath.ToSlash(filepath.Clean(destinationPath))
	oldLabel := "/dev/null"
	if exists {
		oldLabel = destinationLabel
	}

	preview := previewDataChange(oldLabel, destinationLabel, destinationData, sourceData)
	return fmt.Sprintf("Preview for copy_file from %s to %s:\n%s", filepath.ToSlash(filepath.Clean(sourcePath)), destinationLabel, preview), nil
}

// MoveFile moves or renames a workspace file, refusing to replace an existing
// destination unless overwrite is set, and records the change for undo.
func MoveFile(sourcePath, destinationPath string, overwrite bool) error {
	if err := distinctTransferPaths(sourcePath, destinationPath); err != nil {
		return err
	}

	if _, err := ensureRegularFile(sourcePath); err != nil {
		return err
	}
	if err := destinationPathAvailable(destinationPath, overwrite); err != nil {
		return err
	}

	resolvedSource, _, err := ResolvePath(sourcePath)
	if err != nil {
		return err
	}
	resolvedDestination, _, err := ResolvePath(destinationPath)
	if err != nil {
		return err
	}

	return withRecordedMutation("move_file", []string{sourcePath, destinationPath}, func() error {
		if err := os.MkdirAll(filepath.Dir(resolvedDestination), 0755); err != nil {
			return err
		}
		if overwrite {
			if err := os.Remove(resolvedDestination); err != nil && !os.IsNotExist(err) {
				return err
			}
		}

		if err := os.Rename(resolvedSource, resolvedDestination); err == nil {
			return nil
		}

		if err := rawCopyFile(sourcePath, destinationPath); err != nil {
			return err
		}
		return os.Remove(resolvedSource)
	})
}

// PreviewMoveFile describes what MoveFile would do without changing anything.
func PreviewMoveFile(sourcePath, destinationPath string, overwrite bool) (string, error) {
	if err := distinctTransferPaths(sourcePath, destinationPath); err != nil {
		return "", err
	}

	if _, err := ensureRegularFile(sourcePath); err != nil {
		return "", err
	}
	if err := destinationPathAvailable(destinationPath, overwrite); err != nil {
		return "", err
	}

	sourceData, err := readFileBytes(sourcePath)
	if err != nil {
		return "", err
	}
	destinationData, exists, err := readFileBytesIfExists(destinationPath)
	if err != nil {
		return "", err
	}

	destinationLabel := filepath.ToSlash(filepath.Clean(destinationPath))
	oldLabel := "/dev/null"
	if exists {
		oldLabel = destinationLabel
	}

	preview := previewDataChange(oldLabel, destinationLabel, destinationData, sourceData)
	return fmt.Sprintf("Preview for move_file from %s to %s:\n%s\nSource file %s would be removed after the move.", filepath.ToSlash(filepath.Clean(sourcePath)), destinationLabel, preview, filepath.ToSlash(filepath.Clean(sourcePath))), nil
}

// DeleteFile removes a workspace file and records the change for undo.
func DeleteFile(filePath string) error {
	if _, err := ensureRegularFile(filePath); err != nil {
		return err
	}

	resolvedPath, _, err := ResolvePath(filePath)
	if err != nil {
		return err
	}

	return withRecordedMutation("delete_file", []string{filePath}, func() error {
		return os.Remove(resolvedPath)
	})
}

// PreviewDeleteFile describes what DeleteFile would remove without changing anything.
func PreviewDeleteFile(filePath string) (string, error) {
	if _, err := ensureRegularFile(filePath); err != nil {
		return "", err
	}

	data, err := readFileBytes(filePath)
	if err != nil {
		return "", err
	}

	cleanPath := filepath.ToSlash(filepath.Clean(filePath))
	preview := previewDataChange(cleanPath, "/dev/null", data, nil)
	return fmt.Sprintf("Preview for delete_file on %s:\n%s", cleanPath, preview), nil
}
