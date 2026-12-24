package history

import (
	"fmt"
	"strings"
	"time"

	"github.com/azs06/goat/internal/provider"
)

// ActiveConversationID is the conversation new history entries belong to. When it is
// empty (a conversation started before entries carried IDs) the conversation is
// everything since the last reset entry.
var ActiveConversationID string

// NewConversationID returns an ID no other conversation has.
func NewConversationID() string {
	return fmt.Sprintf("c%d", time.Now().UnixNano())
}

// ActiveEntries returns the active conversation's entries.
func ActiveEntries(entries []Entry) []Entry {
	if ActiveConversationID != "" {
		var own []Entry
		for _, entry := range entries {
			if entry.ConversationID == ActiveConversationID {
				own = append(own, entry)
			}
		}
		return own
	}

	// A conversation without an ID owns the unstamped entries since the last unstamped
	// reset; entries of conversations that have IDs are never mixed in.
	var unstamped []Entry
	for _, entry := range entries {
		if entry.ConversationID == "" {
			unstamped = append(unstamped, entry)
		}
	}
	entries = unstamped

	lastReset := -1
	for i, entry := range entries {
		if entry.Type == "reset" {
			lastReset = i
		}
	}
	if lastReset == -1 {
		return entries
	}
	return entries[lastReset+1:]
}

// LatestResumable finds the OpenAI response the history log last ended on,
// and the conversation that response belongs to, for resuming without a session file.
// Only OpenAI conversations can be resumed from a response ID alone.
func LatestResumable() (responseID, conversationID string, err error) {
	entries, err := Load()
	if err != nil {
		return "", "", err
	}

	for _, entry := range entries {
		if entry.ParentID != "" || entry.Subagent {
			// A subagent's conversation, which -c must never continue as main's.
			continue
		}
		switch entry.Type {
		case "reset":
			responseID, conversationID = "", ""
		case "assistant":
			if entry.Provider != "" && entry.Provider != provider.OpenAI {
				responseID, conversationID = "", ""
			} else if strings.TrimSpace(entry.ResponseID) != "" {
				responseID, conversationID = strings.TrimSpace(entry.ResponseID), entry.ConversationID
			}
		}
	}

	return responseID, conversationID, nil
}

// LastReply is the text of the conversation's latest assistant reply.
func LastReply(entries []Entry) string {
	entries = ActiveEntries(entries)
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Type == "assistant" && strings.TrimSpace(entries[i].Content) != "" {
			return entries[i].Content
		}
	}
	return ""
}
