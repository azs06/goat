package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/ui"
)

func runPrompt(ctx context.Context, cfg *config, prompt string) error {
	cfg.lastPrompt = prompt
	cfg.lastImages = takePromptImages(cfg, prompt)
	return runPromptWithImages(ctx, cfg, prompt, cfg.lastImages)
}

// runPromptWithImages runs one turn for prompt with the images attached to it.
func runPromptWithImages(ctx context.Context, cfg *config, prompt string, userImages []provider.Image) error {
	cfg.agents.sync(cfg)
	// Commands subagents asked to run since the last turn are asked about first.
	cfg.agents.serveApprovals(ctx, cfg)
	collectAgentNotices(cfg)

	p, err := cfg.currentProvider()
	if err != nil {
		return err
	}

	// Compaction is tried again between tool rounds, but after a failure, or a round
	// that is still too big right after compacting, not again this turn: each attempt
	// costs a summary request.
	midTurnCompaction, justCompacted := true, false
	// The prompt goes with the turn's first request, so it counts toward the size.
	if compacted, err := maybeAutoCompactConversation(ctx, cfg, "", prompt); err != nil {
		if ctx.Err() != nil {
			return err
		}
		midTurnCompaction = false
		ui.Warnf("%v; continuing with the full conversation", err)
	} else {
		justCompacted = compacted
	}

	// turnStarted is set once the model has answered this turn's first request; lastOwed
	// are the tool results the latest round produced. Recovery needs both, and after a
	// compaction partway through the turn the conversation's shape no longer shows them.
	turnStarted, lastOwed := false, []provider.ToolResult(nil)
	opts := agent.Options{
		Model:       cfg.model.ID,
		Effort:      cfg.reasoningEffort,
		PlanMode:    cfg.planMode,
		CodeMode:    cfg.codeMode,
		Vision:      provider.AcceptsImages(cfg.model),
		Images:      userImages,
		ContextNote: shellContextNote(cfg.pendingShell) + agentNoticesNote(cfg.agentNotices),
		// Save after every tool round and whatever the outcome, so a crash or Ctrl-C
		// never loses work the model already did.
		Checkpoint: func(state agent.State) {
			turnStarted, lastOwed = true, state.PendingToolResults
			cfg.conversation = state
			cfg.pendingShell, cfg.agentNotices = nil, nil
			saveSession(cfg)
			// The footer under the input catches up with the turn: context used, commands
			// left running.
			if cfg.interactive && style.Enabled() {
				ui.SetTurnFooter(turnFooterParts(cfg, true))
			}
		},
		// A long tool loop can outgrow the threshold before the turn ends; checked after
		// each round's checkpoint, so cfg holds the round's state.
		Compact: func(ctx context.Context) (provider.Conversation, bool) {
			if !midTurnCompaction {
				return provider.Conversation{}, false
			}
			if justCompacted {
				justCompacted = false
				if entries, err := history.Load(); err == nil {
					threshold, _ := autoCompactThreshold(cfg)
					if over, _ := agent.ShouldCompact(entries, threshold); over {
						midTurnCompaction = false
						ui.Warnf("the conversation is still over the auto-compact threshold right after compacting; not compacting again this turn")
						return provider.Conversation{}, false
					}
				}
			}
			compacted, err := maybeAutoCompactConversation(ctx, cfg, agent.MidTurnFocus, "")
			if err != nil {
				midTurnCompaction = false
				if ctx.Err() == nil {
					ui.Warnf("%v; continuing with the full conversation", err)
				}
				return provider.Conversation{}, false
			}
			justCompacted = compacted
			return cfg.conversation.Conversation, compacted
		},
	}
	defer saveSession(cfg)
	if cfg.approver != nil {
		opts.ApproveBash = cfg.approver.Approve
	}
	if cfg.agents != nil {
		opts.Agents = cfg.agents
		opts.AgentMode = cfg.agents.agentMode
		opts.ServeAgents = func(ctx context.Context) {
			cfg.agents.serveApprovals(ctx, cfg)
			// A pause for the commands typed meanwhile, before the queued text steers.
			cfg.agents.serveMidTurn(ctx)
		}
		opts.TakeNotices = cfg.agents.turnNotices
		// /plan can run at the turn's pauses; the next tool call follows it.
		opts.LivePlanMode = cfg.agents.mainPlanMode.Load
	}
	// While a general subagent still works, the check waits for a later turn.
	if gate := cfg.agents.deferVerify(verifyGate(), &cfg.verifyPending); gate != nil {
		// /plan can change mode partway through the turn, so the check follows the mode
		// when the turn ends. In plan mode nothing runs, and what changed before /plan
		// turned it on is checked when a later turn ends outside plan mode.
		opts.Verify = func(ctx context.Context) (string, error) {
			if cfg.planMode {
				cfg.verifyPending = true
				return "", nil
			}
			return gate(ctx)
		}
	}
	// The retry after compacting below is the same turn. A check put off by an
	// earlier turn runs when this one ends.
	opts.Verified = &agent.VerifyState{Changed: cfg.verifyPending && opts.Verify != nil}
	// Messages queued while the turn works go to the model with the next tool results,
	// and the commands of midTurnCommands run at the turn's pauses.
	if cfg.interactive && style.Enabled() {
		opts.TakeSteering = ui.TakeQueuedText
		if cfg.agents != nil {
			defer ui.BeginMidTurn()()
		}
	}

	sent := cfg.conversation.Conversation
	next, err := agent.RunTurn(ctx, p, prompt, cfg.conversation, opts)
	cfg.conversation = next
	if err == nil || conversationMoved(sent, next.Conversation) {
		// The ! output went with this message, which the model has now seen. A request
		// that failed outright keeps it for /retry.
		cfg.pendingShell, cfg.agentNotices = nil, nil
	}
	if err == nil || !provider.IsThinkingBindingError(err) && !errors.Is(err, agent.ErrContextExceeded) {
		return err
	}

	// The API no longer accepts this conversation's thinking blocks, or it outgrew the
	// model's window. Carry it over in a summary and try once more. A turn the model had
	// already started goes on from where it was instead of starting over.
	moved := turnStarted || conversationMoved(sent, next.Conversation)
	owed := next.PendingToolResults
	if len(owed) == 0 && turnStarted {
		// A request after compacting partway through carried them as text.
		owed = lastOwed
	}
	if errors.Is(err, agent.ErrContextExceeded) && !moved && agent.EstimateTokens(prompt) >= agent.ContextBudget(modelLimits(cfg)) {
		// No summary makes room for a prompt that does not fit by itself.
		return fmt.Errorf("%w: the prompt itself is too big for this model; shorten it", err)
	}
	fmt.Fprintln(ui.ActivityOut, ui.FormatNotice("The conversation could not be continued as-is; compacting it and retrying."))
	summaryConversation, summary, compactErr := agent.Compact(ctx, p, cfg.model.ID, "")
	if compactErr != nil {
		return fmt.Errorf("%w (compacting it failed too: %v; use /clear)", err, compactErr)
	}
	// Steered messages and agents' reports the failed request carried go with the retry:
	// the compaction keeps them.
	applyCompactedConversation(cfg, summaryConversation, summary, "recovery")
	if moved {
		// The note, any ! output and the prompt's images went with the turn's first
		// request. The retry carries the owed results as text, so their images go with it.
		opts.ContextNote = ""
		opts.Images = agent.ResultImages(owed)
	}
	sent = cfg.conversation.Conversation
	next, err = agent.RunTurn(ctx, p, agent.RecoveryPrompt(prompt, moved, owed), cfg.conversation, opts)
	cfg.conversation = next
	if err == nil || conversationMoved(sent, next.Conversation) {
		cfg.pendingShell, cfg.agentNotices = nil, nil
	}
	if errors.Is(err, agent.ErrContextExceeded) {
		return fmt.Errorf("%w even after compacting; shorten the prompt, or start over with /clear", err)
	}
	return err
}

// conversationMoved reports whether a response was added to the conversation, so the
// request before it reached the model.
func conversationMoved(before, after provider.Conversation) bool {
	return after.ResponseID != before.ResponseID || len(after.Messages) != len(before.Messages)
}
