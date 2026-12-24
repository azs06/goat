// Package agent runs a turn: it sends the user's prompt to the model, shows the reply as
// it streams, runs the tools the model asks for and goes on until the model is done. It
// holds what the model is told (the system prompt, the project's instructions, the notes
// goat adds to messages) and turns a conversation that grew too long into a summary.
//
// It knows nothing about sessions, commands or subagents: whoever starts a turn says in
// Options what to do with its state, who approves commands and where its work is shown.
package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

// maxStreamRateLimitRetries is how often a request that failed for now is sent again.
const maxStreamRateLimitRetries = 3

// State is where the next turn continues from.
type State struct {
	Conversation provider.Conversation
	// PendingToolResults answer tool calls of the conversation's latest response that
	// have not been sent yet, which happens when a turn is interrupted or fails partway
	// through its tool loop. Both APIs reject a follow-up that leaves those calls
	// unanswered, so they go with the next prompt.
	PendingToolResults []provider.ToolResult
	// PendingText is what a request that failed carried for the model besides the
	// prompt and the tool results: messages steered into the turn and subagents' reports
	// taken partway through it. The next request sends it first. It lives in memory only.
	PendingText string
}

// streamRetrySleeper waits before a retry. It is a variable so tests need not wait.
var streamRetrySleeper = sleepWithContext

// maxToolRounds is how many rounds of tool calls one turn may make before goat stops it,
// from GOAT_MAX_TOOL_ROUNDS (config.json's max_tool_rounds), or 0 for no limit: by
// default a turn runs until the model stops calling tools or the user interrupts it.
func maxToolRounds() int {
	if rounds, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOAT_MAX_TOOL_ROUNDS"))); err == nil && rounds > 0 {
		return rounds
	}
	return 0
}

// Options says how one turn runs and what it reports to whoever started it.
type Options struct {
	Model  string
	Effort provider.Effort
	// PlanMode refuses tools that change anything and asks the model for a plan.
	PlanMode bool
	// CodeMode lets the model run run_code scripts.
	CodeMode bool
	// TakeSteering, when set, returns what the user typed while the turn was working,
	// to be sent to the model with the next tool results.
	TakeSteering func() string
	// Checkpoint, when set, receives the state after every tool round so it can be
	// saved before the turn finishes.
	Checkpoint func(State)
	// Compact, when set, is asked after every tool round's Checkpoint whether the
	// conversation was compacted. If it was, it returns the conversation started from
	// the summary, and the turn goes on there; the round's tool results answer calls of
	// the old conversation, so they go as text.
	Compact func(ctx context.Context) (provider.Conversation, bool)
	// ApproveBash, when set, is asked before every run_bash command; a non-nil error
	// rejects the command.
	ApproveBash func(ctx context.Context, command, workdir string) error
	// ContextNote, when set, goes before the prompt in the turn's first request, such as
	// the output of the ! commands the user ran since the last message.
	ContextNote string
	// Vision is set when the model reads images: view_image works, and images reach it.
	Vision bool
	// Images go with the prompt, such as ones pasted at the prompt.
	Images []provider.Image
	// Verify, when set, checks the work when the model finishes a turn that may have
	// changed the workspace. It returns the message to send the model when the check
	// fails, which the turn then goes on with, or "" when it passed.
	Verify func(ctx context.Context) (string, error)
	// Verified, when set, holds what Verify's gate knows about the turn. A turn retried after
	// compacting passes the same one, so changes made before the retry are still
	// checked and earlier runs still count.
	Verified *VerifyState

	// ConversationID, when set, is the conversation the turn's history entries belong
	// to instead of the active one, and ParentID the conversation that started it; a
	// subagent's turn sets both.
	ConversationID string
	ParentID       string
	// Sink, when set, is where the turn shows its work instead of the terminal.
	Sink Sink
	// InputWait, when set, counts the time the turn waited on the user instead of
	// ui.InputWaitTotal, so it is not counted as tool run time.
	InputWait *atomic.Int64
	// LivePlanMode, when set, is asked before each tool call whether plan mode is on,
	// in place of PlanMode, so a change partway through the turn applies to the next call.
	LivePlanMode func() bool
	// ServeAgents, when set, is called after every tool round, such as to answer the
	// approvals subagents are waiting on.
	ServeAgents func(ctx context.Context)
	// TakeNotices, when set, returns the reports of background subagents that finished,
	// to go to the model with the next tool results. Unlike TakeSteering's text they are
	// not shown as a message from the user.
	TakeNotices func() string
	// Agents runs the subagent tools; only the top-level agent has it.
	Agents tools.AgentHost
	// AgentMode, when set, is the mode of one of those subagents, by id.
	AgentMode func(id string) (string, bool)
	// Subagent is set for a subagent's turn: it gets the subagent prompt, no subagent
	// tools, and cannot undo.
	Subagent bool
}

// record saves entry to the history as part of the turn's conversation.
func (o Options) record(entry history.Entry) {
	history.RecordWarn(o.stamp(entry), o.warnf)
}

// warnf warns about the turn through its sink: on the terminal for main, in the
// agent's events for a subagent, whose goroutine must never touch the terminal.
func (o Options) warnf(format string, args ...any) {
	if o.Sink == nil {
		ui.Warnf(format, args...)
		return
	}
	sinkWarnf(o.Sink, format, args...)
}

// stamp marks entry as part of the turn's conversation when the turn has its own.
func (o Options) stamp(entry history.Entry) history.Entry {
	if o.ConversationID != "" && entry.ConversationID == "" {
		entry.ConversationID = o.ConversationID
	}
	if o.ParentID != "" && entry.ParentID == "" {
		entry.ParentID = o.ParentID
	}
	if o.Subagent {
		entry.Subagent = true
	}
	return entry
}

// inputWaited is the total time spent waiting on the user, from counter when set or
// else ui.InputWaitTotal.
func inputWaited(counter *atomic.Int64) time.Duration {
	if counter != nil {
		return time.Duration(counter.Load())
	}
	return time.Duration(ui.InputWaitTotal.Load())
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// streamAttempt makes one provider call, showing "Thinking" until the reply streams.
// Whatever ends the call, the sink ends the response: on the terminal the spinner is
// cleared and a partial last line is printed.
func streamAttempt(ctx context.Context, p provider.Provider, req provider.Request, sink Sink) (*provider.Response, bool, error) {
	sink.Status("Thinking")
	defer sink.EndText()
	return p.Send(ctx, req, sink.Text)
}

// executeStreamedResponse sends one request, retrying transient failures as long as no
// text has been shown yet.
func executeStreamedResponse(ctx context.Context, p provider.Provider, req provider.Request, sink Sink) (*provider.Response, bool, error) {
	var lastErr error
	for attempt := 0; attempt <= maxStreamRateLimitRetries; attempt++ {
		resp, printedText, err := streamAttempt(ctx, p, req, sink)
		if err == nil {
			return resp, printedText, nil
		}

		lastErr = err
		if printedText {
			return nil, true, fmt.Errorf("assistant output was interrupted after partial text was already printed: %w", err)
		}

		delay, retryable := p.RetryDelay(err, attempt)
		if !retryable || ctx.Err() != nil {
			return nil, false, err
		}
		if attempt == maxStreamRateLimitRetries {
			break
		}

		sinkWarnf(sink, "%v; retrying in %s (%d/%d)", textfmt.ShortError(err), delay.Round(time.Millisecond), attempt+1, maxStreamRateLimitRetries)
		if err := streamRetrySleeper(ctx, delay); err != nil {
			return nil, false, err
		}
	}

	return nil, false, fmt.Errorf("request failed after %d rate-limit retry attempt(s): %w", maxStreamRateLimitRetries, lastErr)
}

// ErrContextExceeded is returned, wrapped, when the API refuses a request because the
// conversation is too long. Compacting it may let the turn go on.
var ErrContextExceeded = errors.New("the conversation no longer fits in the model's context window")

// isContextOverflowError recognises both APIs' "prompt is too long" errors, and the
// "maximum context length" wording of OpenAI-compatible servers.
func isContextOverflowError(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "context_length_exceeded") || strings.Contains(message, "prompt is too long") || strings.Contains(message, "context window") || strings.Contains(message, "maximum context length")
}

// RunTurn runs one user turn: it streams the reply and keeps executing tool calls until
// the model answers without any. It always returns the state the next turn should
// continue from, including when it also returns an error.
func RunTurn(ctx context.Context, p provider.Provider, prompt string, conv State, opts Options) (State, error) {
	providerName := p.Name()
	if opts.Sink == nil {
		opts.Sink = &terminalSink{}
	}
	opts.record(history.Entry{Type: "user", Content: prompt, Provider: providerName, Images: len(opts.Images)})

	system, specs := promptFor(opts.CodeMode, !opts.Subagent)
	req := provider.Request{
		Model:        opts.Model,
		System:       system,
		Effort:       opts.Effort,
		Tools:        specs,
		Conversation: conv.Conversation,
		ToolResults:  conv.PendingToolResults,
		UserText:     prompt,
		UserImages:   opts.Images,
	}
	// A model that cannot see gets a note in each image's place. Only the request
	// changes: the stored transcript and the results still owed keep their images, so
	// they go again after a switch back to a model that sees.
	req.TextOnly = !opts.Vision
	if conv.PendingText != "" {
		req.UserText = conv.PendingText + "\n\n" + req.UserText
	}
	// carried is the text this round's request takes that nothing else keeps: a request
	// that fails hands it back in PendingText.
	carried := conv.PendingText
	req.UserText = modelNote(opts.Model, providerName) + opts.ContextNote + req.UserText
	if opts.PlanMode {
		req.UserText = readOnlyNote(opts) + req.UserText
	}
	if conv.Conversation.IsEmpty() && len(conv.PendingToolResults) == 0 && ProjectInstructions != nil {
		if instructions := ProjectInstructions(); instructions != "" {
			req.UserText = instructions + "\n" + req.UserText
		}
	}

	verified := opts.Verified
	if verified == nil {
		verified = &VerifyState{}
	}
	for round := 1; ; round++ {
		resp, _, err := executeStreamedResponse(ctx, p, req, opts.Sink)
		if err != nil {
			opts.record(history.Entry{Type: "error", Content: err.Error(), ResponseID: req.Conversation.ResponseID, Status: "error", Provider: providerName})
			if isContextOverflowError(err) || provider.IsRequestTooLarge(err) {
				err = fmt.Errorf("%w (%v)", ErrContextExceeded, textfmt.ShortError(err))
			}
			return State{Conversation: req.Conversation, PendingToolResults: req.ToolResults, PendingText: carried}, err
		}

		if resp.Stop == provider.StopRefusal {
			// The declined output is discarded; anything this request carried is still owed.
			err := fmt.Errorf("the model declined to answer%s; rephrase the request or switch models with /model", detailSuffix(resp.RefusalDetail))
			opts.record(history.Entry{Type: "error", Content: err.Error(), ResponseID: resp.ID, Status: "refused", Provider: providerName})
			return State{Conversation: resp.Conversation, PendingToolResults: req.ToolResults, PendingText: carried}, err
		}

		var results []provider.ToolResult
		var stopErr error
		switch resp.Stop {
		case provider.StopToolUse:
			results = runToolCalls(ctx, providerName, opts, resp)
			for _, call := range resp.ToolCalls {
				verified.Changed = verified.Changed || changesWorkspace(call, opts.AgentMode)
			}
			if opts.ServeAgents != nil {
				opts.ServeAgents(ctx)
			}
		case provider.StopMaxTokens:
			stopErr = errors.New("the response was cut off at the output token limit")
		case provider.StopContextExceeded:
			stopErr = ErrContextExceeded
		case provider.StopOther:
			stopErr = fmt.Errorf("the response stopped unexpectedly%s", detailSuffix(resp.RefusalDetail))
		}
		if resp.Stop != provider.StopToolUse && len(resp.ToolCalls) > 0 {
			results = notRunResults(resp.ToolCalls, "the response was cut off before the call was complete")
		}

		next := State{Conversation: resp.Conversation, PendingToolResults: results}
		if len(results) == 0 {
			opts.record(history.WithUsage(history.Entry{Type: "assistant", Content: resp.Text, ResponseID: resp.ID, Provider: providerName}, resp.Usage, opts.Model))
			if stopErr != nil {
				opts.record(history.Entry{Type: "error", Content: stopErr.Error(), ResponseID: resp.ID, Status: "error", Provider: providerName})
				return next, stopErr
			}
			if opts.Verify == nil || !verified.Changed && !verified.failed {
				return next, nil
			}
			failure, err := verifyTurn(ctx, opts, verified, round)
			if err != nil {
				status := "error"
				if ctx.Err() != nil {
					status = "interrupted"
				}
				opts.record(history.Entry{Type: "error", Content: err.Error(), ResponseID: resp.ID, Status: status, Provider: providerName})
				return next, err
			}
			if failure == "" {
				return next, nil
			}
			// The model answers the failure in the same turn.
			if opts.Checkpoint != nil {
				opts.Checkpoint(next)
			}
			opts.record(history.Entry{Type: "user", Content: failure, Provider: providerName})
			req.Conversation = next.Conversation
			req.ToolResults = nil
			req.UserText = failure
			carried = ""
			continue
		}
		if opts.Checkpoint != nil {
			opts.Checkpoint(next)
		}

		if stopErr != nil {
			opts.record(history.Entry{Type: "error", Content: stopErr.Error(), ResponseID: resp.ID, Status: "error", Provider: providerName})
			return next, stopErr
		}
		if err := ctx.Err(); err != nil {
			opts.record(history.Entry{Type: "error", Content: "turn interrupted by the user", ResponseID: resp.ID, Status: "interrupted", Provider: providerName})
			return next, err
		}
		if limit := maxToolRounds(); limit > 0 && round >= limit {
			err := fmt.Errorf("stopped after %d tool rounds in one turn; send another message to let the agent continue, or raise max_tool_rounds", limit)
			opts.record(history.Entry{Type: "error", Content: err.Error(), ResponseID: resp.ID, Status: "error", Provider: providerName})
			return next, err
		}

		req.Conversation = next.Conversation
		req.ToolResults = next.PendingToolResults
		req.UserText = ""
		req.UserImages = nil
		carried = ""
		if opts.Compact != nil {
			if compacted, ok := opts.Compact(ctx); ok {
				req.Conversation = compacted
				req.ToolResults = nil
				req.UserText = compactedToolResultsText(next.PendingToolResults)
				// The results go as text, and their images with it.
				req.UserImages = ResultImages(next.PendingToolResults)
				opts.record(history.Entry{Type: "user", Content: req.UserText, Provider: providerName})
				// The summary's conversation has not been told the model yet.
				req.UserText = modelNote(opts.Model, providerName) + req.UserText
				if opts.PlanMode {
					req.UserText = readOnlyNote(opts) + req.UserText
				}
			}
		}
		if opts.TakeSteering != nil {
			if text := opts.TakeSteering(); text != "" {
				opts.Sink.User(text)
				opts.record(history.Entry{Type: "user", Content: text, Provider: providerName})
				carried = textfmt.JoinNonEmpty(carried, text)
				req.UserText = textfmt.JoinNonEmpty(req.UserText, text)
			}
		}
		if opts.TakeNotices != nil {
			if text := opts.TakeNotices(); text != "" {
				opts.record(history.Entry{Type: "user", Content: text, Provider: providerName})
				carried = textfmt.JoinNonEmpty(carried, text)
				req.UserText = textfmt.JoinNonEmpty(req.UserText, text)
			}
		}
	}
}

func detailSuffix(detail string) string {
	if strings.TrimSpace(detail) == "" {
		return ""
	}
	return " (" + strings.TrimSpace(detail) + ")"
}
