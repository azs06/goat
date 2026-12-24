package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/images"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

const (
	maxCompactionHistoryItems = 200
	maxCompactionSourceChars  = 60000
	maxCompactionEntryChars   = 2000

	// The default cost limits: the conversation size, in tokens as the API reports them,
	// at which goat compacts, since every request sends the whole conversation again.
	// They are set by how cheap a cached conversation is: DeepSeek's cache hits cost a
	// fraction of a cent per million tokens and Claude's a tenth of the input price or
	// less, so those conversations may grow longer than others before it pays to
	// compact. GOAT_AUTO_COMPACT_TOKENS replaces them; lower it when the account's
	// tokens-per-minute limit is small.
	defaultAutoCompactTokens         = 60000
	defaultClaudeAutoCompactTokens   = 120000
	defaultDeepSeekAutoCompactTokens = 200000

	// maxContextReserve is the most of a model's window kept free for the reply and for
	// the error in the size estimate; a smaller window keeps a quarter of itself free. It
	// covers the 128Ki tokens goat asks DeepSeek for at effort max, since DeepSeek's
	// window counts the reply too.
	maxContextReserve = 160000

	// charsPerTokenEstimate sizes history recorded without token usage.
	charsPerTokenEstimate = 4
)

// Compact summarizes the local history with p and starts a new conversation from the
// summary, which it also returns. focus, when set, tells the summary what to keep.
func Compact(ctx context.Context, p provider.Provider, model, focus string) (provider.Conversation, string, error) {
	entries, err := history.Load()
	if err != nil {
		return provider.Conversation{}, "", err
	}

	source := CompactionSource(entries)
	if strings.TrimSpace(source) == "" {
		return provider.Conversation{}, "", fmt.Errorf("no saved conversation history is available to compact")
	}

	summaryPrompt := "Summarize this coding session into a compact handoff for a fresh conversation. Include the current goal, files changed, concrete implementation state, unresolved issues, and the next recommended step. Keep it concise and factual. No markdown headings."
	if focus = strings.TrimSpace(focus); focus != "" {
		summaryPrompt += " Pay particular attention to: " + focus
	}
	ui.StartSpinner("Compacting conversation")
	defer ui.StopSpinner()
	summary, err := completeWithRetry(ctx, p, model, "You produce concise session handoff summaries for coding work.", summaryPrompt+"\n\nSession history:\n"+source)
	if err != nil {
		return provider.Conversation{}, "", err
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return provider.Conversation{}, "", fmt.Errorf("compaction summary was empty")
	}

	// The new conversation starts from the summary, so it carries the project
	// instructions a new conversation would get.
	seed := summary
	if ProjectInstructions != nil {
		if instructions := ProjectInstructions(); instructions != "" {
			seed = instructions + "\n" + summary
		}
	}
	next, err := p.Seed(ctx, model, seed)
	if err != nil {
		return provider.Conversation{}, "", err
	}
	return next, summary, nil
}

// completeWithRetry retries transient failures the way turns do.
func completeWithRetry(ctx context.Context, p provider.Provider, model, system, prompt string) (string, error) {
	for attempt := 0; ; attempt++ {
		text, err := p.Complete(ctx, model, system, prompt)
		if err == nil {
			return text, nil
		}
		delay, retryable := p.RetryDelay(err, attempt)
		if !retryable || attempt == maxStreamRateLimitRetries || ctx.Err() != nil {
			return "", err
		}
		ui.StopSpinner()
		ui.Warnf("%v; retrying in %s (%d/%d)", textfmt.ShortError(err), delay.Round(time.Millisecond), attempt+1, maxStreamRateLimitRetries)
		if err := streamRetrySleeper(ctx, delay); err != nil {
			return "", err
		}
	}
}

// MidTurnFocus is the focus of a summary made partway through a turn: the work in
// flight, which the turn continues from.
const MidTurnFocus = "the task in progress and what was about to be done next"

// CompactionSource is the current conversation as text, cut to what a summary is made
// from.
func CompactionSource(entries []history.Entry) string {
	entries = history.ActiveEntries(entries)
	if len(entries) > maxCompactionHistoryItems {
		entries = entries[len(entries)-maxCompactionHistoryItems:]
	}

	blocks := make([]string, 0, len(entries))
	for _, entry := range entries {
		block := historyEntryCompactionText(entry)
		if strings.TrimSpace(block) == "" {
			continue
		}
		block = textfmt.OmitMiddle(block, maxCompactionEntryChars)
		blocks = append(blocks, block)
	}

	return textfmt.OmitMiddle(strings.Join(blocks, "\n\n"), maxCompactionSourceChars)
}

func historyEntryCompactionText(entry history.Entry) string {
	text := historyEntryCompactionBody(entry)
	if entry.Images > 0 && text != "" {
		// The summary is text; it can only say that images were there.
		text += fmt.Sprintf(" [%d image(s) attached]", entry.Images)
	}
	return text
}

func historyEntryCompactionBody(entry history.Entry) string {
	switch entry.Type {
	case "user":
		return fmt.Sprintf("User: %s", strings.TrimSpace(entry.Content))
	case "assistant":
		return fmt.Sprintf("Assistant: %s", strings.TrimSpace(entry.Content))
	case "tool_call":
		if entry.Status == "user" {
			return fmt.Sprintf("User ran a shell command (%s): %s", entry.ToolName, strings.TrimSpace(entry.Arguments))
		}
		return fmt.Sprintf("Tool call %s: %s", entry.ToolName, strings.TrimSpace(entry.Arguments))
	case "tool_output":
		status := entry.Status
		if status == "" {
			status = "ok"
		}
		return fmt.Sprintf("Tool output %s (%s): %s", entry.ToolName, status, ToolOutputForModel(entry.ToolName, strings.TrimSpace(entry.Content)))
	case "error":
		return fmt.Sprintf("Error: %s", strings.TrimSpace(entry.Content))
	case "compact":
		return fmt.Sprintf("Compact summary: %s", strings.TrimSpace(entry.Content))
	default:
		return ""
	}
}

// ShouldCompact reports whether the conversation has grown to tokenThreshold, and its
// size in words for the user.
func ShouldCompact(entries []history.Entry, tokenThreshold int64) (bool, string) {
	if tokenThreshold <= 0 {
		tokenThreshold = defaultAutoCompactTokens
	}

	if estimate := EstimateConversationTokens(entries); estimate >= tokenThreshold {
		return true, fmt.Sprintf("context reached about %d tokens", estimate)
	}
	return false, ""
}

// EstimateConversationTokens starts from the latest token usage the API reported and
// adds a character-based estimate for everything recorded after it, such as tool
// output from a turn that failed or was interrupted before another response arrived.
func EstimateConversationTokens(entries []history.Entry) int64 {
	entries = history.ActiveEntries(entries)

	latestUsage := -1
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].ContextTokens > 0 {
			latestUsage = i
			break
		}
	}

	if latestUsage == -1 {
		return int64(currentConversationCharCount(entries)) / charsPerTokenEstimate
	}

	// A response's entries are recorded together. Its usage already covers its own
	// output (entries that carry the usage), but not the tool outputs recorded with it.
	usage := entries[latestUsage]
	first := latestUsage
	for usage.ResponseID != "" && first > 0 && entries[first-1].ResponseID == usage.ResponseID {
		first--
	}

	var unreported []history.Entry
	for _, entry := range entries[first:] {
		if entry.ContextTokens > 0 && entry.ResponseID == usage.ResponseID {
			continue
		}
		unreported = append(unreported, entry)
	}
	return usage.ContextTokens + int64(currentConversationCharCount(unreported))/charsPerTokenEstimate
}

func currentConversationCharCount(entries []history.Entry) int {
	charCount := 0
	for _, entry := range entries {
		charCount += len([]rune(historyEntryCompactionText(entry)))
		// An image costs about as much as this much text.
		charCount += entry.Images * images.EstimatedTokens * charsPerTokenEstimate
	}
	return charCount
}

// EstimateTokens is about how many tokens a text takes.
func EstimateTokens(text string) int64 {
	return int64(len([]rune(text))) / charsPerTokenEstimate
}

// CompactThreshold is the conversation size that triggers compaction, and what set it.
// It is the cost limit, lowered to stay under a size past which the model costs more,
// and under the model's context window less a reserve. configured is the size set with
// GOAT_AUTO_COMPACT_TOKENS, if any: it replaces the cost limit and also the price step,
// since the user chose the size.
func CompactThreshold(configured int64, providerName string, limits provider.Limits) (int64, string) {
	threshold, why := configured, "the configured limit"
	if threshold <= 0 {
		threshold, why = defaultCostLimit(providerName), "the cost limit"
	}

	if step := limits.PriceStep; step > 0 && configured <= 0 && step-step/10 < threshold {
		threshold, why = step-step/10, fmt.Sprintf("below the %d-token price step", step)
	}
	if budget := ContextBudget(limits); budget < threshold {
		threshold, why = budget, fmt.Sprintf("short of the %d-token context window", limits.ContextWindow)
	}
	return threshold, why
}

// ContextBudget is the most a conversation may hold before a request: the model's window
// less the reserve for the reply.
func ContextBudget(limits provider.Limits) int64 {
	return limits.ContextWindow - min(limits.ContextWindow/4, maxContextReserve)
}

// defaultCostLimit is the cost limit for a provider's models.
func defaultCostLimit(providerName string) int64 {
	switch providerName {
	case provider.DeepSeek:
		return defaultDeepSeekAutoCompactTokens
	case provider.Anthropic:
		return defaultClaudeAutoCompactTokens
	}
	return defaultAutoCompactTokens
}

// continueAfterCompactionNote goes to the model, followed by the latest tool results,
// after the conversation was compacted partway through a turn.
const continueAfterCompactionNote = "[The conversation was compacted partway through this task. The results of your latest tool calls follow. Carry on with the task from where you left off.]"

// compactedToolResultsText carries tool results over to a conversation compacted
// partway through a turn. They answer calls the new conversation does not have, so they
// go as text, in full: the summary keeps only part of each.
func compactedToolResultsText(results []provider.ToolResult) string {
	var b strings.Builder
	b.WriteString(continueAfterCompactionNote)
	for _, result := range results {
		status := "ok"
		if result.IsError {
			status = "error"
		}
		fmt.Fprintf(&b, "\n\nResult of %s (%s):\n%s", result.Name, status, result.Output)
	}
	return b.String()
}

// continueAfterRecoveryNote goes to the model, followed by any tool results it was
// owed, when a turn that had already started is retried in a compacted conversation.
const continueAfterRecoveryNote = "[The conversation was compacted partway through this task because it could not be continued as it was. Carry on with the task from where you left off.]"

// RecoveryPrompt is what a retry in a compacted conversation sends: the prompt again when
// the model never saw it, or a note and the owed tool results when the turn was already
// underway.
func RecoveryPrompt(prompt string, moved bool, owed []provider.ToolResult) string {
	if !moved {
		return prompt
	}
	text := compactedToolResultsText(owed)
	return continueAfterRecoveryNote + strings.TrimPrefix(text, continueAfterCompactionNote)
}
