// Package history keeps the record of what happened in a workspace: the log of every
// prompt, reply and tool call, the conversation to continue at the next start, and what
// the responses cost.
package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/workspace"
)

// Path is the history log, one JSON entry per line, in the workspace's state.
const Path = workspace.StateDirName + "/history.jsonl"

// MaxFieldChars caps the text saved per history field. The model only ever sees
// truncated tool output, so the full text of a large file or command output is not kept.
const MaxFieldChars = 32000

// Entry is one line of the history log.
type Entry struct {
	Timestamp  string `json:"timestamp"`
	Type       string `json:"type"`
	Content    string `json:"content,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	Arguments  string `json:"arguments,omitempty"`
	ResponseID string `json:"response_id,omitempty"`
	Status     string `json:"status,omitempty"`
	// ContextTokens is the total token usage of the response this entry came from.
	ContextTokens int64 `json:"context_tokens,omitempty"`
	// PromptTokens is the response's whole input, of which CacheReadTokens were read from
	// the provider's prompt cache and CacheWriteTokens written to it.
	PromptTokens     int64 `json:"prompt_tokens,omitempty"`
	CacheReadTokens  int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
	// Model is the model that produced the response, for pricing.
	Model string `json:"model,omitempty"`
	// Provider is the API the entry belongs to; empty for entries from before goat
	// supported more than one.
	Provider string `json:"provider,omitempty"`
	// ConversationID ties the entry to one conversation, so a conversation brought back
	// with /resume finds its own history again. Empty for older entries.
	ConversationID string `json:"conversation_id,omitempty"`
	// ParentID is the conversation that started a subagent's conversation; empty for
	// the main conversation.
	ParentID string `json:"parent_id,omitempty"`
	// Subagent marks a subagent's entry even when its parent conversation has no ID,
	// as a continued older OpenAI conversation may not.
	Subagent bool `json:"subagent,omitempty"`
	// Images counts the images that went with a prompt or came back from a tool.
	Images int `json:"images,omitempty"`
}

// cache keeps the parsed history log between reads. The log only grows, so a
// read parses just the lines appended since the last one; a different or shorter file
// is read again from the start.
var cache struct {
	sync.Mutex
	path    string
	info    os.FileInfo
	offset  int64
	entries []Entry
}

// WarnFunc reports a problem that does not fail the operation. Main warns on the
// terminal with Warnf; a subagent's turn passes one that keeps the warning in its
// events, since only main may write to the terminal.
type WarnFunc func(format string, args ...any)

// Warnf is how the functions only main calls warn. The CLI replaces it to route
// warnings through its own styling.
var Warnf WarnFunc = func(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[warn] "+format+"\n", args...)
}

// Load returns the workspace's whole history, which the caller must not modify. It skips
// lines it cannot decode, such as one cut short by a crash, so that a bad line does not
// make the rest unreadable. It warns on the terminal, so only main calls it.
func Load() ([]Entry, error) {
	return load(Warnf)
}

// load is Load reporting skipped lines to warn.
func load(warn WarnFunc) ([]Entry, error) {
	resolvedPath, _, err := workspace.ResolveStatePath(Path)
	if err != nil {
		return nil, err
	}

	file, err := os.Open(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("open history file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("read history file: %w", err)
	}

	cache.Lock()
	defer cache.Unlock()
	if cache.path != resolvedPath || cache.info == nil || !os.SameFile(cache.info, info) || info.Size() < cache.offset {
		cache.path, cache.offset, cache.entries = resolvedPath, 0, nil
	}
	cache.info = info
	if info.Size() == cache.offset {
		return cache.entries[:len(cache.entries):len(cache.entries)], nil
	}
	if _, err := file.Seek(cache.offset, io.SeekStart); err != nil {
		return nil, fmt.Errorf("read history file: %w", err)
	}

	reader := bufio.NewReader(file)
	skipped := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, fmt.Errorf("read history file: %w", readErr)
		}
		// A last line without its newline may still be being written; it is read
		// next time, unless it is the end of a file that stopped growing.
		if readErr != nil && len(line) > 0 && !json.Valid(bytes.TrimSpace(line)) {
			break
		}
		cache.offset += int64(len(line))
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var entry Entry
			if err := json.Unmarshal(trimmed, &entry); err != nil {
				skipped++
			} else {
				cache.entries = append(cache.entries, entry)
			}
		}
		if readErr != nil {
			break
		}
	}
	if skipped > 0 {
		warn("skipped %d unreadable line(s) in %s", skipped, textfmt.DisplayPath(resolvedPath))
	}

	return cache.entries[:len(cache.entries):len(cache.entries)], nil
}

// appendEntry writes entry at the end of the log.
func appendEntry(entry Entry) error {
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}

	resolvedPath, _, err := workspace.ResolveStatePath(Path)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(resolvedPath), 0700); err != nil {
		return fmt.Errorf("create history directory: %w", err)
	}

	encoded, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal history entry: %w", err)
	}
	encoded = append(encoded, '\n')

	file, err := os.OpenFile(resolvedPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open history file: %w", err)
	}
	defer file.Close()

	if _, err := file.Write(encoded); err != nil {
		return fmt.Errorf("write history entry: %w", err)
	}

	return nil
}

// appendMu serializes appends to the history log. Subagents append from their
// own goroutines, and a long entry is not written in one atomic write.
var appendMu sync.Mutex

// Record appends entry, warning on the terminal when it cannot, so only main calls it.
// Turns, which may be a subagent's, use RecordWarn.
func Record(entry Entry) {
	RecordWarn(entry, Warnf)
}

// RecordWarn appends entry, reporting a failure to warn.
func RecordWarn(entry Entry, warn WarnFunc) {
	appendMu.Lock()
	defer appendMu.Unlock()
	recordLocked(entry, warn)
}

// RecordOutput records a tool output and returns the number read_output knows it by, or
// false when the history cannot be read. No other entry is appended in between, so the
// number is this output's. Problems are reported to warn.
func RecordOutput(entry Entry, warn WarnFunc) (n int, ok bool) {
	appendMu.Lock()
	defer appendMu.Unlock()
	recordLocked(entry, warn)
	return latestNumber(warn)
}

// recordLocked appends entry; the caller holds appendMu.
func recordLocked(entry Entry, warn WarnFunc) {
	if entry.ConversationID == "" {
		entry.ConversationID = ActiveConversationID
	}
	entry.Content = textfmt.OmitMiddle(provider.HideEndpointPaths(entry.Content), MaxFieldChars)
	entry.Arguments = textfmt.OmitMiddle(entry.Arguments, MaxFieldChars)
	if err := appendEntry(entry); err != nil {
		warn("failed to save history: %v", err)
	}
}
