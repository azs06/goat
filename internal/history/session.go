package history

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/workspace"
)

// Session is what survives a restart: the model, the effort, and where the
// conversation continues from.
type Session struct {
	Version            int                   `json:"version"`
	ConversationID     string                `json:"conversation_id,omitempty"`
	Model              string                `json:"model"`
	Effort             string                `json:"effort,omitempty"`
	Conversation       provider.Conversation `json:"conversation"`
	PendingToolResults []provider.ToolResult `json:"pending_tool_results,omitempty"`
	// PromptFingerprint identifies the system prompt and tools the conversation was
	// built with. Anthropic only accepts replayed thinking blocks under the same ones.
	PromptFingerprint string `json:"prompt_fingerprint,omitempty"`
	SavedAt           string `json:"saved_at"`
}

// The session files: the conversation goat is in, and the one /resume brings back.
const (
	SessionPath         = workspace.StateDirName + "/session.json"
	PreviousSessionPath = workspace.StateDirName + "/session.prev.json"
)

// sessionVersion is the format of the session files; others are set aside.
const sessionVersion = 1

// WriteSession saves a session in the workspace's state, readable only by the user.
func WriteSession(path string, session Session) error {
	session.Version = sessionVersion
	resolvedPath, _, err := workspace.ResolveStatePath(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(resolvedPath), 0700); err != nil {
		return err
	}

	encoded, err := json.MarshalIndent(session, "", "  ")
	if err != nil {
		return fmt.Errorf("encode session: %w", err)
	}

	// Write a temporary file and rename it so a crash never leaves a truncated session.
	tempFile, err := os.CreateTemp(filepath.Dir(resolvedPath), "session-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tempFile.Name())
	if err := tempFile.Chmod(0600); err != nil {
		tempFile.Close()
		return err
	}
	if _, err := tempFile.Write(append(encoded, '\n')); err != nil {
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

// LoadSession reads a session file, returning nil when there is none. An unreadable file
// is set aside with a warning so it cannot block startup.
func LoadSession(path string) (*Session, error) {
	resolvedPath, _, err := workspace.ResolveStatePath(path)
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

	var session Session
	decodeErr := json.Unmarshal(data, &session)
	if decodeErr == nil && session.Version != sessionVersion {
		decodeErr = fmt.Errorf("unsupported session version %d", session.Version)
	}
	if decodeErr != nil {
		corruptPath := fmt.Sprintf("%s.corrupt-%d", resolvedPath, time.Now().UnixNano())
		if renameErr := os.Rename(resolvedPath, corruptPath); renameErr != nil {
			return nil, fmt.Errorf("read %s: %w", path, decodeErr)
		}
		Warnf("%s was unreadable (%v); moved it to %s", textfmt.DisplayPath(resolvedPath), decodeErr, textfmt.DisplayPath(corruptPath))
		return nil, nil
	}
	return &session, nil
}
