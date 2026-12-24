package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
	"github.com/azs06/goat/internal/workspace"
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
		ui.Warnf("failed to save the session: %v", err)
	}
}

// archiveSession keeps the current conversation in session.prev.json before it is
// replaced, so /resume can bring it back.
func archiveSession(cfg *config) {
	if cfg.ephemeral || cfg.conversation.conversation.IsEmpty() && len(cfg.conversation.pendingToolResults) == 0 {
		return
	}
	if err := sessionSaver(history.PreviousSessionPath, sessionFromConfig(cfg)); err != nil {
		ui.Warnf("failed to keep the previous session: %v", err)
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

// restoreSavedConversation sets up the conversation a start begins with. Unless -c
// asked to continue, that is a new one, with the saved one kept for /resume.
//
// With -c the saved conversation continues when it belongs to the active model's
// provider. Otherwise the previous conversation is tried, and if neither fits a new
// conversation starts with the saved one kept for /resume. Without a session file it
// falls back to the response ID in the history log, which is how OpenAI conversations
// were resumed before.
func restoreSavedConversation(cfg *config, saved *history.Session) {
	if saved != nil && cfg.model.IsZero() {
		// Without a key there is no model yet; the session files wait for one.
		history.ActiveConversationID = history.NewConversationID()
		cfg.pendingSaved = saved
		return
	}
	if !cfg.continueSaved {
		startNewConversation(cfg, saved)
		return
	}

	if saved == nil {
		if cfg.model.Provider == provider.OpenAI {
			if responseID, conversationID, err := history.LatestResumable(); err != nil {
				ui.Warnf("failed to load saved conversation context: %v", err)
			} else if responseID != "" {
				// Continue the last OpenAI conversation in the history log, under the
				// history scope it was recorded in (none, from before sessions existed).
				history.ActiveConversationID = conversationID
				cfg.conversation.conversation = provider.Conversation{Provider: provider.OpenAI, ResponseID: responseID}
				return
			}
		}
		history.ActiveConversationID = history.NewConversationID()
		return
	}

	if saved.Conversation.IsEmpty() && len(saved.PendingToolResults) == 0 {
		// A start that sent nothing leaves an empty session behind; -c means the last
		// conversation that had something in it.
		if previous, _ := history.LoadSession(history.PreviousSessionPath); previous != nil && !previous.Conversation.IsEmpty() && previous.Conversation.Fits(cfg.model) {
			adoptSavedConversation(cfg, previous)
			saveSession(cfg)
			return
		}
	}
	if saved.Conversation.Fits(cfg.model) {
		adoptSavedConversation(cfg, saved)
		return
	}

	// The saved conversation belongs to another provider, or to another of opencode-go's
	// APIs. If the previous one fits, swap the two; otherwise start fresh and keep the
	// saved one for /resume.
	previous, _ := history.LoadSession(history.PreviousSessionPath)
	if err := sessionSaver(history.PreviousSessionPath, *saved); err != nil {
		ui.Warnf("failed to keep the saved conversation: %v", err)
		return
	}
	if previous != nil && !previous.Conversation.IsEmpty() && previous.Conversation.Fits(cfg.model) {
		adoptSavedConversation(cfg, previous)
		saveSession(cfg)
		fmt.Println(ui.FormatNotice(fmt.Sprintf("Continuing the earlier %s conversation; the %s one is kept and /resume switches to it.", previous.Model, saved.Model)))
		return
	}

	startConversation(cfg, conversationState{})
	if err := provider.Unavailable(saved.Conversation.Provider); err == nil {
		fmt.Println(ui.FormatNotice(fmt.Sprintf("The saved %s conversation does not carry over to %s; it was kept, and /resume restores it.", saved.Model, cfg.model)))
	} else {
		fmt.Println(ui.FormatNotice(fmt.Sprintf("The saved %s conversation was kept; /resume restores it once %s can be used (%v).", saved.Model, saved.Conversation.Provider, err)))
	}
}

// startNewConversation begins a new conversation at startup. A saved conversation
// with anything in it moves to session.prev.json, where /resume finds it; an empty one
// is not worth keeping and would push out the conversation before it.
func startNewConversation(cfg *config, saved *history.Session) {
	if saved == nil || (saved.Conversation.IsEmpty() && len(saved.PendingToolResults) == 0) {
		history.ActiveConversationID = history.NewConversationID()
		return
	}
	if err := sessionSaver(history.PreviousSessionPath, *saved); err != nil {
		// session.json is then the only copy; this run leaves it be, and -c continues it.
		ui.Warnf("failed to keep the saved conversation for /resume: %v; this run will not be saved, and goat -c continues the saved one", err)
		history.ActiveConversationID = history.NewConversationID()
		cfg.ephemeral = true
		return
	}
	cfg.keptPrevious = true
	startConversation(cfg, conversationState{})
	history.Record(history.Entry{Type: "reset", Provider: cfg.model.Provider})
}

// migrateLegacyState moves the .goat directory an older goat kept in the workspace to
// goat's state directory, and says so. A -p run says it on stderr, keeping stdout for
// the reply.
func migrateLegacyState(oneShot bool) {
	result, err := workspace.MigrateLegacyState()
	if err != nil {
		ui.Warnf("could not move %s out of the workspace: %v", workspace.StateDirName, err)
		return
	}
	if len(result.Moved) > 0 {
		message := fmt.Sprintf("Moved goat's files from %s to %s.", workspace.StateDirName, textfmt.DisplayPath(result.Root))
		switch {
		case !oneShot:
			fmt.Println(ui.FormatNotice(message))
		case ui.StderrColor():
			fmt.Fprintln(os.Stderr, ui.FormatNotice(message))
		default:
			fmt.Fprintln(os.Stderr, message)
		}
	}
	if len(result.Clashed) > 0 {
		ui.Warnf("%s still holds %s: %s already has files of those names, so they were left; remove them from %s once you no longer need them", workspace.StateDirName, strings.Join(result.Clashed, ", "), textfmt.DisplayPath(result.Root), workspace.StateDirName)
	}
	for _, name := range slices.Sorted(maps.Keys(result.Failed)) {
		ui.Warnf("could not move %s/%s to %s: %v", workspace.StateDirName, name, textfmt.DisplayPath(result.Root), result.Failed[name])
	}
}

func commandClear(ctx context.Context, c *config, args []string) error {
	if err := c.refuseWhileAgentsRun(); err != nil {
		return err
	}
	replaceConversation(c, conversationState{})
	c.pendingShell, c.agentNotices = nil, nil
	c.agents.leaveLineage()
	// The reports marked delivered went to the conversation left behind, or were held
	// in agentNotices just dropped: a wait from here gives them again.
	c.agents.forgetDelivered()
	history.Record(history.Entry{Type: "reset", Provider: c.model.Provider})
	fmt.Println(ui.FormatSuccess("Started a new conversation. /resume brings the previous one back."))
	// A new conversation starts under a fresh banner with the current model and effort.
	if style.Enabled() {
		fmt.Println()
		printBanner(c)
	}
	return nil
}

// commandResume swaps the current conversation with the one kept in session.prev.json.
func commandResume(ctx context.Context, c *config, args []string) error {
	if c.ephemeral {
		// Swapping would write over session.prev.json, which may hold the latest
		// conversation, while the one resumed here is never saved.
		return fmt.Errorf("/resume is not available in a run that is not saved; start goat with -c, or without -p")
	}
	previous, err := history.LoadSession(history.PreviousSessionPath)
	if err != nil {
		return err
	}
	if previous == nil || previous.Conversation.IsEmpty() {
		return fmt.Errorf("there is no previous conversation to resume")
	}

	model, err := provider.ResolveModel(previous.Model)
	if err != nil {
		return fmt.Errorf("the previous conversation names an unknown model: %w", err)
	}
	if previous.Conversation.Provider != "" && previous.Conversation.Provider != model.Provider {
		return fmt.Errorf("the previous conversation is inconsistent (model %s, conversation from %s)", model, previous.Conversation.Provider)
	}
	if !previous.Conversation.Fits(model) {
		return fmt.Errorf("the previous conversation cannot continue on %s: its api in config.json has changed since", model.Provider)
	}
	if err := provider.Unavailable(model.Provider); err != nil {
		return fmt.Errorf("the previous conversation used %s: %w", model, err)
	}

	if err := sessionSaver(history.PreviousSessionPath, sessionFromConfig(c)); err != nil {
		return err
	}
	c.model = model
	effortNote := ""
	if effort, err := provider.ParseEffort(previous.Effort); err == nil && previous.Effort != "" {
		if effort != c.reasoningEffort {
			effortNote = " at effort " + string(effort)
		}
		c.reasoningEffort = effort
	}
	adoptSavedConversation(c, previous)
	c.pendingShell, c.agentNotices = nil, nil
	c.agents.leaveLineage()
	// The reports marked delivered went to the conversation left behind, or were held
	// in agentNotices just dropped: a wait from here gives them again.
	c.agents.forgetDelivered()
	saveSession(c)

	fmt.Println(ui.FormatSuccess(fmt.Sprintf("Resumed the previous conversation on %s%s. /resume again switches back.", c.model, effortNote)))
	printModelLine(c)
	return nil
}
