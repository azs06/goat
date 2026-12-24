package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultOperationsPath = StateDirName + "/operations.json"
)

// maxRecordedOperations is how many operations stay undoable; older snapshots are
// deleted. It is a variable so tests can raise it.
var maxRecordedOperations = 100

// opsMu serializes changes to the operation log and the snapshot cleanup that follows
// them, since subagents can record mutations and undo at the same time.
var opsMu sync.Mutex

// operationSeq tells apart operations created in the same nanosecond.
var operationSeq atomic.Uint64

type operationRecord struct {
	ID        string   `json:"id"`
	Timestamp string   `json:"timestamp"`
	Kind      string   `json:"kind"`
	Paths     []string `json:"paths"`
	// CreatedParents maps a path to the topmost parent directory the operation had to
	// create for it, so undo can remove those directories again.
	CreatedParents map[string]string `json:"created_parents,omitempty"`
	// FileIdentities records which file each regular-file path named, so undo only
	// rewrites a file in place when that same file is still there.
	FileIdentities map[string]string `json:"file_identities,omitempty"`
	UndoneAt       string            `json:"undone_at,omitempty"`
	// Skipped marks an operation that undo gave up on without restoring it.
	Skipped bool `json:"skipped,omitempty"`
}

func normalizeOperationPaths(paths []string) ([]string, error) {
	seen := map[string]struct{}{}
	var normalized []string

	for _, candidate := range paths {
		if strings.TrimSpace(candidate) == "" {
			return nil, fmt.Errorf("path is required")
		}

		_, relPath, err := ResolvePath(candidate)
		if err != nil {
			return nil, err
		}
		if relPath == "." {
			return nil, fmt.Errorf("refusing to operate on the workspace root")
		}

		relPath = filepath.ToSlash(relPath)
		if _, ok := seen[relPath]; ok {
			continue
		}
		seen[relPath] = struct{}{}
		normalized = append(normalized, relPath)
	}

	sort.Strings(normalized)
	return normalized, nil
}

var operationIDPattern = regexp.MustCompile(`^[0-9]+$`)

func newOperationRecord(kind string, paths []string) (operationRecord, error) {
	normalizedPaths, err := normalizeOperationPaths(paths)
	if err != nil {
		return operationRecord{}, err
	}

	createdParents := map[string]string{}
	fileIdentities := map[string]string{}
	for _, relPath := range normalizedPaths {
		top, err := topmostMissingParent(relPath)
		if err != nil {
			return operationRecord{}, err
		}
		if top != "" {
			createdParents[relPath] = top
		}
		if identity := regularFileIdentity(relPath); identity != "" {
			fileIdentities[relPath] = identity
		}
	}
	if len(createdParents) == 0 {
		createdParents = nil
	}
	if len(fileIdentities) == 0 {
		fileIdentities = nil
	}

	// A fixed-width counter suffix keeps IDs numeric and unique within this process.
	id := fmt.Sprintf("%d%06d", time.Now().UTC().UnixNano(), operationSeq.Add(1)%1000000)
	return operationRecord{
		ID:             id,
		Timestamp:      time.Now().UTC().Format(time.RFC3339Nano),
		Kind:           kind,
		Paths:          normalizedPaths,
		CreatedParents: createdParents,
		FileIdentities: fileIdentities,
	}, nil
}

func withRecordedMutation(kind string, paths []string, mutate func() error) error {
	record, err := newOperationRecord(kind, paths)
	if err != nil {
		return err
	}
	if err := createOperationSnapshot(record); err != nil {
		cleanupOperationSnapshot(record)
		return fmt.Errorf("snapshot before %s: %w", kind, err)
	}

	if err := mutate(); err != nil {
		// Most failures happen before anything changes; leave those paths untouched.
		if workspaceMatchesSnapshot(record) {
			cleanupOperationSnapshot(record)
			return err
		}
		// Otherwise put the snapshot back. If that fails too, keep the record so undo
		// can retry once the cause is fixed.
		if restoreErr := restoreOperationSnapshot(record); restoreErr != nil {
			if appendErr := appendOperationRecord(record); appendErr != nil {
				// No record points at the snapshot now, and it may hold the only copy of
				// what was there. Keep it from being collected and say where it is.
				location := keepOperationSnapshot(record)
				return fmt.Errorf("%w (restoring the previous state failed: %v; recording it for undo failed: %v; the previous state is saved in %s)", err, restoreErr, appendErr, location)
			}
			return fmt.Errorf("%w (restoring the previous state failed: %v; undo_last_change can retry)", err, restoreErr)
		}
		cleanupOperationSnapshot(record)
		return err
	}

	if err := appendOperationRecord(record); err != nil {
		// The change was made; it just cannot be undone.
		cleanupOperationSnapshot(record)
		Warnf("%s succeeded but could not be recorded for undo: %v", kind, err)
	}

	return nil
}

func stateKeyWithinPaths(key string, paths []string) bool {
	for _, candidate := range paths {
		if key == candidate || strings.HasPrefix(key, candidate+"/") {
			return true
		}
	}
	return false
}

// loadOperationRecords reads the operation log. When the log cannot be decoded and
// setAsideCorrupt is set, it is renamed out of the way and an empty log is returned so
// recording and undo keep working; read-only callers get the error instead.
func loadOperationRecords(setAsideCorrupt bool) ([]operationRecord, error) {
	resolvedPath, _, err := ResolveStatePath(defaultOperationsPath)
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}

	var records []operationRecord
	if err := json.Unmarshal(data, &records); err != nil {
		if !setAsideCorrupt {
			return nil, fmt.Errorf("decode operations: %w", err)
		}
		corruptPath := fmt.Sprintf("%s.corrupt-%d", resolvedPath, time.Now().UnixNano())
		if renameErr := os.Rename(resolvedPath, corruptPath); renameErr != nil {
			return nil, fmt.Errorf("decode operations: %w", err)
		}
		Warnf("%s was unreadable (%v); moved it to %s and started a new operation log", resolvedPath, err, corruptPath)
		return nil, nil
	}

	return records, nil
}

func saveOperationRecords(records []operationRecord) error {
	resolvedPath, _, err := ResolveStatePath(defaultOperationsPath)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(resolvedPath), 0700); err != nil {
		return err
	}

	encoded, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encode operations: %w", err)
	}
	encoded = append(encoded, '\n')

	// Write a temporary file and rename it so an interrupted save never truncates the log.
	tempFile, err := os.CreateTemp(filepath.Dir(resolvedPath), "operations-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tempFile.Name())
	if _, err := tempFile.Write(encoded); err != nil {
		tempFile.Close()
		return err
	}
	if err := tempFile.Sync(); err != nil {
		tempFile.Close()
		return err
	}
	if err := tempFile.Close(); err != nil {
		return err
	}
	return os.Rename(tempFile.Name(), resolvedPath)
}

func appendOperationRecord(record operationRecord) error {
	opsMu.Lock()
	defer opsMu.Unlock()

	records, err := loadOperationRecords(true)
	if err != nil {
		return err
	}

	records = append(records, record)
	var expired []operationRecord
	if excess := len(records) - maxRecordedOperations; excess > 0 {
		expired = records[:excess]
		records = append([]operationRecord(nil), records[excess:]...)
	}
	if err := saveOperationRecords(records); err != nil {
		return err
	}

	// Expired snapshots are deleted only once the saved log no longer refers to them.
	for _, record := range expired {
		cleanupOperationSnapshot(record)
	}
	removeUnreferencedSnapshots(records)
	return nil
}

func latestUndoableOperationRecord(setAsideCorrupt bool) (operationRecord, int, []operationRecord, error) {
	records, err := loadOperationRecords(setAsideCorrupt)
	if err != nil {
		return operationRecord{}, -1, nil, err
	}

	for index := len(records) - 1; index >= 0; index-- {
		if strings.TrimSpace(records[index].UndoneAt) != "" {
			continue
		}
		return records[index], index, records, nil
	}

	return operationRecord{}, -1, records, nil
}

// PreviewUndoLastChange describes what UndoLastChange would restore without changing
// anything.
func PreviewUndoLastChange() (string, error) {
	opsMu.Lock()
	defer opsMu.Unlock()

	record, index, _, err := latestUndoableOperationRecord(false)
	if err != nil {
		return "", err
	}
	if index < 0 {
		return "No recorded operations available to undo.", nil
	}

	if !operationSnapshotExists(record) {
		return fmt.Sprintf("The undo snapshot for %s on %s is missing, so it cannot be restored; undo_last_change will skip it.", record.Kind, strings.Join(record.Paths, ", ")), nil
	}

	currentState, err := captureWorkspaceState(record.Paths)
	if err != nil {
		return "", err
	}
	snapshotState, err := captureSnapshotState(record)
	if err != nil {
		return "", err
	}
	// The snapshot also holds each path's parent directories, which undo leaves alone.
	previousState := map[string]capturedPathState{}
	for key, entry := range snapshotState {
		if stateKeyWithinPaths(key, record.Paths) {
			previousState[key] = entry
		}
	}

	return fmt.Sprintf("Preview for undo_last_change on %s (%s):\n%s", record.Kind, strings.Join(record.Paths, ", "), renderStateDiff(currentState, previousState)), nil
}

// UndoLastChange restores the workspace to how it was before the most recent recorded
// change and returns a description of what it restored.
func UndoLastChange() (string, error) {
	opsMu.Lock()
	defer opsMu.Unlock()

	record, index, records, err := latestUndoableOperationRecord(true)
	if err != nil {
		return "", err
	}
	if index < 0 {
		return "No recorded operations available to undo.", nil
	}

	if err := restoreOperationSnapshot(record); err != nil {
		if !errors.Is(err, errSnapshotMissing) {
			return "", fmt.Errorf("%w (the user can run /undo skip to give up on this operation and undo earlier ones)", err)
		}
		// Nothing can ever restore this operation; mark it so undo moves on to earlier ones.
		if _, skipErr := markOperationSkipped(records, index); skipErr != nil {
			return "", fmt.Errorf("%w (marking it skipped failed: %v)", err, skipErr)
		}
		return "", fmt.Errorf("%w; skipped it, so undo again to undo the operation before it", err)
	}

	records[index].UndoneAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := saveOperationRecords(records); err != nil {
		return "", err
	}

	return fmt.Sprintf("Undid %s for %s.", record.Kind, strings.Join(record.Paths, ", ")), nil
}

func markOperationSkipped(records []operationRecord, index int) (operationRecord, error) {
	records[index].UndoneAt = time.Now().UTC().Format(time.RFC3339Nano)
	records[index].Skipped = true
	return records[index], saveOperationRecords(records)
}

// SkipLastChange gives up on the latest undoable operation without restoring anything,
// so undo can reach earlier operations.
func SkipLastChange() (string, error) {
	opsMu.Lock()
	defer opsMu.Unlock()

	_, index, records, err := latestUndoableOperationRecord(true)
	if err != nil {
		return "", err
	}
	if index < 0 {
		return "No recorded operations available to skip.", nil
	}

	record, err := markOperationSkipped(records, index)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Skipped %s for %s without restoring it; undo now reaches the operation before it.", record.Kind, strings.Join(record.Paths, ", ")), nil
}
