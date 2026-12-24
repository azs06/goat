package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/azs06/goat/internal/history"
)

// promptFingerprint identifies the system prompt and tools offered with code mode on
// or off.
func promptFingerprint(codeMode bool) string {
	system, specs := promptFor(codeMode, true)
	encoded, _ := json.Marshal(specs)
	sum := sha256.Sum256(append([]byte(system+"\x00"), encoded...))
	return hex.EncodeToString(sum[:])
}

func sessionFromConfig(cfg *config) history.Session {
	model := ""
	if !cfg.model.IsZero() {
		model = cfg.model.String()
	}
	return history.Session{
		ConversationID:     history.ActiveConversationID,
		Model:              model,
		Effort:             string(cfg.reasoningEffort),
		Conversation:       cfg.conversation.conversation,
		PendingToolResults: cfg.conversation.pendingToolResults,
		PromptFingerprint:  cfg.conversationFingerprint(),
		SavedAt:            time.Now().UTC().Format(time.RFC3339Nano),
	}
}

// sessionSaver writes the session files. It is a variable so tests can observe saves.
var sessionSaver = history.WriteSession

func saveSession(cfg *config) {
	// Without a model, as after a start with no key, the saved session is left as it is.
	if cfg.ephemeral || cfg.model.IsZero() {
		return
	}
	if err := sessionSaver(history.SessionPath, sessionFromConfig(cfg)); err != nil {
		warnf("failed to save the session: %v", err)
	}
}

// archiveSession keeps the current conversation in session.prev.json before it is
// replaced, so /resume can bring it back.
func archiveSession(cfg *config) {
	if cfg.ephemeral || cfg.conversation.conversation.IsEmpty() && len(cfg.conversation.pendingToolResults) == 0 {
		return
	}
	if err := sessionSaver(history.PreviousSessionPath, sessionFromConfig(cfg)); err != nil {
		warnf("failed to keep the previous session: %v", err)
	}
}

// replaceConversation is the one way to start a new conversation: it keeps the old one
// for /resume and saves the new state. Callers record the switch in the history log.
func replaceConversation(cfg *config, next conversationState) {
	archiveSession(cfg)
	startConversation(cfg, next)
}

// startConversation makes next the current conversation under a new ID and saves it.
func startConversation(cfg *config, next conversationState) {
	history.ActiveConversationID = history.NewConversationID()
	cfg.conversation = next
	cfg.staleConversation = false
	cfg.promptFingerprint = promptFingerprint(cfg.codeMode)
	saveSession(cfg)
}

// adoptSavedConversation continues a saved conversation, including its history ID.
func adoptSavedConversation(cfg *config, saved *history.Session) {
	history.ActiveConversationID = saved.ConversationID
	if history.ActiveConversationID == "" && saved.Conversation.IsEmpty() {
		history.ActiveConversationID = history.NewConversationID()
	}
	cfg.conversation = conversationState{conversation: saved.Conversation, pendingToolResults: saved.PendingToolResults}
	cfg.staleConversation = conversationIsStale(saved)
	cfg.promptFingerprint = saved.PromptFingerprint
	if saved.Conversation.IsEmpty() {
		// Nothing was built yet, so whatever comes next is built with the current prompt.
		cfg.promptFingerprint = promptFingerprint(cfg.codeMode)
	}
}

// conversationFingerprint is the prompt fingerprint the conversation was built with,
// so saving a stale conversation never makes it look current.
func (c *config) conversationFingerprint() string {
	if c.promptFingerprint == "" {
		return promptFingerprint(c.codeMode)
	}
	return c.promptFingerprint
}

// conversationIsStale reports a saved transcript built with a system prompt or tool set
// this goat no longer offers, with code mode on or off. Only replayed transcripts care:
// OpenAI resends both every request.
func conversationIsStale(saved *history.Session) bool {
	fingerprint := saved.PromptFingerprint
	return len(saved.Conversation.Messages) > 0 && fingerprint != "" && fingerprint != promptFingerprint(false) && fingerprint != promptFingerprint(true)
}
