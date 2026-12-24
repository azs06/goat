package workspace

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
)

const maxDiffPreviewLines = 200

// maxDiffCells bounds the LCS table behind a diff preview (about 16 MB of int32s).
const maxDiffCells = 4_000_000

// DiffLines returns a line diff of two texts. Each line starts with ' ' (unchanged),
// '-' (removed) or '+' (added) and has no trailing newline.
func DiffLines(oldText, newText string) []string {
	ops := computeDiffOps(splitDiffLines(oldText), splitDiffLines(newText))
	lines := make([]string, 0, len(ops))
	for _, op := range ops {
		lines = append(lines, string(op.kind)+strings.TrimSuffix(op.text, "\n"))
	}
	return lines
}

type diffOp struct {
	kind byte
	text string
}

func splitDiffLines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.SplitAfter(content, "\n")
}

func computeDiffOps(oldLines, newLines []string) []diffOp {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	ops := make([]diffOp, 0, len(oldLines)+len(newLines))
	for _, line := range oldLines[:prefix] {
		ops = append(ops, diffOp{kind: ' ', text: line})
	}
	ops = append(ops, computeLCSDiffOps(oldLines[prefix:len(oldLines)-suffix], newLines[prefix:len(newLines)-suffix])...)
	for _, line := range oldLines[len(oldLines)-suffix:] {
		ops = append(ops, diffOp{kind: ' ', text: line})
	}
	return ops
}

func computeLCSDiffOps(oldLines, newLines []string) []diffOp {
	var ops []diffOp
	if (len(oldLines)+1)*(len(newLines)+1) > maxDiffCells {
		// Too large for an exact diff: show the whole changed region as replaced.
		for _, line := range oldLines {
			ops = append(ops, diffOp{kind: '-', text: line})
		}
		for _, line := range newLines {
			ops = append(ops, diffOp{kind: '+', text: line})
		}
		return ops
	}

	dp := make([][]int32, len(oldLines)+1)
	for i := range dp {
		dp[i] = make([]int32, len(newLines)+1)
	}

	for i := len(oldLines) - 1; i >= 0; i-- {
		for j := len(newLines) - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	i, j := 0, 0
	for i < len(oldLines) && j < len(newLines) {
		switch {
		case oldLines[i] == newLines[j]:
			ops = append(ops, diffOp{kind: ' ', text: oldLines[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{kind: '-', text: oldLines[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', text: newLines[j]})
			j++
		}
	}
	for i < len(oldLines) {
		ops = append(ops, diffOp{kind: '-', text: oldLines[i]})
		i++
	}
	for j < len(newLines) {
		ops = append(ops, diffOp{kind: '+', text: newLines[j]})
		j++
	}

	return ops
}

func buildTextDiff(oldLabel, newLabel, oldContent, newContent string) string {
	if oldContent == newContent {
		return "(no changes)"
	}

	var builder strings.Builder
	fmt.Fprintf(&builder, "--- %s\n", oldLabel)
	fmt.Fprintf(&builder, "+++ %s\n", newLabel)

	ops := computeDiffOps(splitDiffLines(oldContent), splitDiffLines(newContent))
	changedLines := 0
	for _, op := range ops {
		if op.kind == ' ' {
			continue
		}
		changedLines++
		if changedLines > maxDiffPreviewLines {
			builder.WriteString("... diff truncated ...\n")
			break
		}

		line := strings.TrimSuffix(op.text, "\n")
		fmt.Fprintf(&builder, "%c%s\n", op.kind, line)
	}

	if changedLines == 0 {
		return "(no changes)"
	}

	return strings.TrimRight(builder.String(), "\n")
}

func isTextData(data []byte) bool {
	return bytes.IndexByte(data, 0) == -1
}

func previewDataChange(oldLabel, newLabel string, oldData, newData []byte) string {
	oldText := isTextData(oldData)
	newText := isTextData(newData)
	if oldText && newText {
		return buildTextDiff(oldLabel, newLabel, string(oldData), string(newData))
	}
	return fmt.Sprintf("Binary-safe preview only: %s (%d bytes) -> %s (%d bytes)", oldLabel, len(oldData), newLabel, len(newData))
}

const maxStateDiffEntries = 40

func renderStateDiff(oldState, newState map[string]capturedPathState) string {
	keySet := map[string]struct{}{}
	for key := range oldState {
		keySet[key] = struct{}{}
	}
	for key := range newState {
		keySet[key] = struct{}{}
	}

	keys := make([]string, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var sections []string
	changedEntries := 0
	for _, key := range keys {
		oldEntry, oldOK := oldState[key]
		newEntry, newOK := newState[key]

		switch {
		case oldOK && newOK && oldEntry.IsDir && newEntry.IsDir:
			continue
		case oldOK && newOK && !oldEntry.IsDir && !newEntry.IsDir:
			if bytes.Equal(oldEntry.Data, newEntry.Data) {
				continue
			}
			changedEntries++
			if changedEntries > maxStateDiffEntries {
				sections = append(sections, "... state diff truncated ...")
				return strings.Join(sections, "\n\n")
			}
			sections = append(sections, previewDataChange(key, key, oldEntry.Data, newEntry.Data))
		case oldOK && !newOK:
			changedEntries++
			if changedEntries > maxStateDiffEntries {
				sections = append(sections, "... state diff truncated ...")
				return strings.Join(sections, "\n\n")
			}
			if oldEntry.IsDir {
				sections = append(sections, fmt.Sprintf("- %s", formatStateLabel(key, true)))
			} else {
				sections = append(sections, previewDataChange(key, "/dev/null", oldEntry.Data, nil))
			}
		case !oldOK && newOK:
			changedEntries++
			if changedEntries > maxStateDiffEntries {
				sections = append(sections, "... state diff truncated ...")
				return strings.Join(sections, "\n\n")
			}
			if newEntry.IsDir {
				sections = append(sections, fmt.Sprintf("+ %s", formatStateLabel(key, true)))
			} else {
				sections = append(sections, previewDataChange("/dev/null", key, nil, newEntry.Data))
			}
		case oldOK && newOK:
			changedEntries++
			if changedEntries > maxStateDiffEntries {
				sections = append(sections, "... state diff truncated ...")
				return strings.Join(sections, "\n\n")
			}
			var typeChange []string
			if oldEntry.IsDir {
				typeChange = append(typeChange, fmt.Sprintf("- %s", formatStateLabel(key, true)))
			} else {
				typeChange = append(typeChange, previewDataChange(key, "/dev/null", oldEntry.Data, nil))
			}
			if newEntry.IsDir {
				typeChange = append(typeChange, fmt.Sprintf("+ %s", formatStateLabel(key, true)))
			} else {
				typeChange = append(typeChange, previewDataChange("/dev/null", key, nil, newEntry.Data))
			}
			sections = append(sections, strings.Join(typeChange, "\n\n"))
		}
	}

	if len(sections) == 0 {
		return "(no changes)"
	}

	return strings.Join(sections, "\n\n")
}

func formatStateLabel(key string, isDir bool) string {
	label := key
	if label == "." {
		label = "./"
	}
	if isDir && !strings.HasSuffix(label, "/") {
		label += "/"
	}
	return label
}
