package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/ui"
)

// applyCompactedConversation switches to the conversation seeded from summary. Only a
// /compact keeps the full conversation for /resume: one compacted automatically was too
// big to go on with and would only be compacted again, one compacted to recover was
// refused by the API, and either would push out the conversation session.prev.json holds.
func applyCompactedConversation(cfg *config, next provider.Conversation, summary, mode string) {
	recordCompactionSummary(cfg, summary, mode)
	// The conversation goes on under a new id; its agents still report to it.
	defer cfg.agents.carryLineage(history.ActiveConversationID)
	cfg.agents.forgetDelivered()
	// Steered messages and agents' reports a failed request carried still owe the model;
	// the reports are already marked delivered, so they would not come again.
	carried := agent.State{Conversation: next, PendingText: cfg.conversation.PendingText}
	if mode == "manual" {
		replaceConversation(cfg, carried)
	} else {
		startConversation(cfg, carried)
	}
	recordCompactionSeed(cfg, next, summary)
}

// recordCompactionSummary logs the summary under the conversation it summarizes, before
// the switch, so the new conversation does not count it twice.
func recordCompactionSummary(cfg *config, summary, mode string) {
	history.Record(history.Entry{Type: "compact", Content: summary, Status: mode, Provider: cfg.model.Provider})
}

// recordCompactionSeed logs the start of the new conversation: a reset, then the seed
// exchange it begins with.
func recordCompactionSeed(cfg *config, next provider.Conversation, summary string) {
	providerName := cfg.model.Provider
	history.Record(history.Entry{Type: "reset", Provider: providerName})
	history.Record(history.Entry{Type: "user", Content: provider.SeedPrompt(summary), Provider: providerName})
	history.Record(history.Entry{Type: "assistant", Content: "Context loaded from compacted session summary.", ResponseID: next.ResponseID, Provider: providerName})
}

// autoCompactThreshold is agent.CompactThreshold for the session's model.
func autoCompactThreshold(cfg *config) (int64, string) {
	return agent.CompactThreshold(cfg.autoCompactTokens, cfg.model.Provider, modelLimits(cfg))
}

// modelLimits returns the current model's limits, without asking the network.
func modelLimits(cfg *config) provider.Limits {
	if p, err := cfg.currentProvider(); err == nil {
		return provider.ModelLimits(p, cfg.model.ID)
	}
	limits := provider.KnownLimitsFor(cfg.model.Provider, cfg.model.ID)
	if limits.ContextWindow <= 0 {
		limits.ContextWindow = provider.DefaultContextWindow
	}
	return limits
}

// maybeAutoCompactConversation compacts the conversation once it has grown past the
// threshold or was built with another prompt. focus, when set, tells the summary what
// to keep.
//
// pending is text about to be sent that the history does not hold yet, such as the
// prompt that starts a turn; it counts toward the size.
func maybeAutoCompactConversation(ctx context.Context, cfg *config, focus, pending string) (bool, error) {
	if cfg == nil || cfg.conversation.Conversation.IsEmpty() {
		return false, nil
	}

	reason := ""
	if cfg.staleConversation {
		reason = "goat's prompt or tools changed since this conversation was saved"
	} else {
		entries, err := history.Load()
		if err != nil {
			return false, err
		}
		threshold, thresholdWhy := autoCompactThreshold(cfg)
		// A big prompt brings compaction forward, but at most halfway: a summary cannot
		// shrink the prompt itself.
		shouldCompact, why := agent.ShouldCompact(entries, max(threshold-agent.EstimateTokens(pending), threshold/2))
		if !shouldCompact {
			return false, nil
		}
		reason = fmt.Sprintf("%s; it compacts at %d, %s", why, threshold, thresholdWhy)
	}

	provider, err := cfg.currentProvider()
	if err != nil {
		return false, err
	}
	next, summary, err := agent.Compact(ctx, provider, cfg.model.ID, focus)
	if err != nil {
		return false, fmt.Errorf("auto compact conversation: %w", err)
	}

	applyCompactedConversation(cfg, next, summary, "auto")
	// A -p run keeps stdout for the reply.
	fmt.Fprintln(ui.ActivityOut, ui.FormatNotice(fmt.Sprintf("Conversation auto-compacted (%s).", reason)))
	return true, nil
}

func commandCompact(ctx context.Context, c *config, args []string) error {
	provider, err := c.currentProvider()
	if err != nil {
		return err
	}

	next, summary, err := agent.Compact(ctx, provider, c.model.ID, strings.Join(args, " "))
	if err != nil {
		return err
	}

	applyCompactedConversation(c, next, summary, "manual")
	fmt.Println(ui.FormatSuccess("Conversation context compacted."))
	return nil
}
