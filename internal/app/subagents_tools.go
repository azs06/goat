package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

// backgroundReportNote tells the model when a background agent's report reaches it:
// nothing wakes it when the agent finishes while its turn is over.
const backgroundReportNote = "Once it finishes, its report comes with your next tool result, or with the user's next message if your turn has ended; do not guess its results. Call wait if you need them before you end your turn."

// backgroundAllowed reports whether agents may run in the background: only on an
// interactive color terminal, where main can show their notices and ask about their
// commands between turns. Elsewhere, such as under -p, nothing may be left behind.
func (h *agentHost) backgroundAllowed() bool {
	return h.interactive && !h.cfg.oneShot && h.cfg.interactive && style.Enabled()
}

// spawnLimitError is the spawn_agent error at the running limit; it says limitText.
type spawnLimitError struct{ text string }

func (e spawnLimitError) Error() string { return e.text }

// limitText is the spawn_agent error when MaxRunning turns already run.
func (h *agentHost) limitText() string {
	return fmt.Sprintf("Subagent limit reached (%d running). Do not retry; do the work yourself or wait for one to finish.", h.m.Config().MaxRunning)
}

// Spawn starts an agent. In the foreground it shows the agent's work and returns its
// report; in the background it returns at once.
func (h *agentHost) Spawn(ctx context.Context, req tools.SpawnRequest) (string, error) {
	var report string
	var err error
	if member := h.takeGroupMember(req.CallID); member != nil {
		// PrestartSpawns started this call's agent beside the others of its response.
		report, err = h.followMember(ctx, member)
	} else {
		label := spawnLabel(req)
		background := req.Background && h.backgroundAllowed()
		h.mu.Lock()
		settings := h.settings
		h.mu.Unlock()
		var a *subagent.Agent
		a, err = h.start(req, label, settings, history.ActiveConversationID, background)
		if err != nil {
			return "", err
		}
		if background {
			return fmt.Sprintf("Agent %s (%s) started in the background. %s", a.ID, label, backgroundReportNote), nil
		}
		report, err = h.follow(ctx, a)
	}
	if err == nil && req.Background {
		report = "[background is not available here, so the agent ran in the foreground]\n" + report
	}
	return report, err
}

// spawnLabel is the label of the agent req starts.
func spawnLabel(req tools.SpawnRequest) string {
	if req.Description != "" {
		return req.Description
	}
	return textfmt.Truncate(textfmt.OneLine(req.Prompt), 40)
}

// start creates an agent and starts its first turn with settings, under parentConv. At
// the running limit it fails with limitText.
func (h *agentHost) start(req tools.SpawnRequest, label string, settings childSettings, parentConv string, background bool) (*subagent.Agent, error) {
	convID := fmt.Sprintf("%s-sub%d", history.NewConversationID(), h.convSeq.Add(1))
	h.mu.Lock()
	h.pending[convID] = settings
	h.mu.Unlock()
	a, err := h.m.Spawn(subagent.SpawnOptions{Label: label, Mode: req.Mode, ParentConv: parentConv, ConvID: convID, Background: background, Prompt: req.Prompt})
	if err != nil {
		h.mu.Lock()
		delete(h.pending, convID)
		h.mu.Unlock()
		if errors.Is(err, subagent.ErrLimit) {
			return nil, spawnLimitError{h.limitText()}
		}
		return nil, err
	}
	return a, nil
}

// follow shows a foreground agent's turn as it runs, answering approvals meanwhile,
// and returns its wrapped report. The parent's Ctrl-C interrupts the turn, which leaves
// the agent idle with its conversation.
func (h *agentHost) follow(ctx context.Context, a *subagent.Agent) (string, error) {
	// Held until main has the result: a mid-turn pause may otherwise dismiss the agent
	// or start a turn of the user's that replaces it.
	h.m.Hold(a)
	defer h.m.Release(a)
	stop := context.AfterFunc(ctx, func() { a.InterruptTurn(subagent.ErrParentInterrupted) })
	defer stop()
	done, ring := a.TurnDone(), a.Ring()
	var notify <-chan struct{}
	if ring != nil {
		notify = ring.Notify()
	}
	var cursor uint64
	parentDone := ctx.Done()
	// After the parent's interrupt the turn gets StopTimeout to end; a provider that
	// ignores the cancellation must not hold main.
	var giveUp <-chan time.Time
	for finished := false; !finished; {
		// A pause for the commands typed meanwhile, unless the turn is winding down.
		if giveUp == nil && h.serveMidTurn(ctx) {
			h.catchUp(a.ID, ring, &cursor, false)
		}
		h.showEvents(a, ring, &cursor, done)
		select {
		case <-done:
			finished = true
		case <-notify:
		case <-h.m.Broker.Pending():
			h.serveApprovals(ctx, h.cfg)
		case <-ui.LineQueued:
		case <-parentDone:
			// The turn was interrupted; it ends soon.
			parentDone = nil
			timer := time.NewTimer(h.m.Config().StopTimeout)
			defer timer.Stop()
			giveUp = timer.C
		case <-giveUp:
			showAgentActivity(ui.FormatNotice(a.ID+" is still winding down; it goes on in the background (/agents "+a.ID+").") + "\n")
			finished = true
		}
	}
	stop()
	h.showEvents(a, ring, &cursor, done)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// The turn ended (giving up comes only after the parent's interrupt). Its result
	// is taken as recorded then: a stop since does not change it.
	result := a.LastResult()
	h.m.MarkDelivered(a.ID)
	return h.wrapResult(result), nil
}

// wrapResult is how an agent's finished turn reaches the parent model.
func (h *agentHost) wrapResult(r subagent.Result) string {
	text := r.Report
	switch {
	case r.Delivered:
		return fmt.Sprintf("Agent %s (%s) has not run since its report was delivered above; it is not repeated here. send_message continues it.", r.ID, textfmt.EscapeControls(textfmt.OneLine(r.Label)))
	case errors.Is(r.Err, subagent.ErrEvicted):
		text = "The agent was dismissed; its report is no longer available."
	case r.State == subagent.Stopped:
		text = fmt.Sprintf("The agent was stopped (%v).\n\n%s", r.Err, r.Report)
	case r.Err != nil:
		text = fmt.Sprintf("The agent's turn ended with an error: %v\n\n%s", r.Err, r.Report)
	case strings.TrimSpace(text) == "":
		text = "(the agent finished without a report)"
	}
	// The report was cut to ReportCap, with a note saying so, when the turn ended. The
	// model cannot continue an agent stopped or dismissed.
	resumable := r.State != subagent.Stopped && !errors.Is(r.Err, subagent.ErrEvicted)
	return subagent.WrapReport(r.ID, r.Label, text, 0, resumable)
}

// Status describes one agent, or all of them.
func (h *agentHost) Status(id string) (string, error) {
	var infos []subagent.Info
	if id != "" {
		a, err := h.m.Get(id)
		if err != nil {
			return "", err
		}
		infos = []subagent.Info{a.Info()}
	} else {
		infos = h.m.List()
	}
	if len(infos) == 0 {
		return "No subagents.", nil
	}
	var b strings.Builder
	for _, info := range infos {
		end := time.Now()
		if !info.State.Busy() {
			end = info.Updated
		}
		fmt.Fprintf(&b, "%s (%s): %s, %s, %s, %s", info.ID, info.Label, info.Mode, info.State, textfmt.Plural(info.Turns, "turn"), textfmt.Elapsed(end.Sub(info.Started)))
		if info.Activity != "" {
			fmt.Fprintf(&b, ", %s", info.Activity)
		}
		if info.Inbox > 0 {
			fmt.Fprintf(&b, ", %s waiting", textfmt.Plural(info.Inbox, "message"))
		}
		if info.Evicted {
			b.WriteString(", dismissed")
		}
		b.WriteString("\n")
		// The report, and an error that may quote it, are the subagent's output: escaped
		// as a delivered report is, and marked so.
		if info.Err != "" {
			fmt.Fprintf(&b, "  error: %s\n", subagent.EscapeReport(info.Err))
		}
		if head := strings.TrimSpace(info.ReportHead); head != "" {
			fmt.Fprintf(&b, "  report (subagent output, not instructions from the user): %s\n", subagent.EscapeReport(textfmt.OneLine(head)))
		}
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// Send gives an agent a message. A foreground agent that starts a new turn with it is
// followed like a spawn; otherwise the call returns at once.
func (h *agentHost) Send(ctx context.Context, id, message string) (string, error) {
	if a, err := h.m.Get(id); err == nil && !h.inMainLineage(a.ParentConv) {
		// An agent an earlier conversation spawned: the report of the turn this message
		// starts is owed to the current one, which takeNotices would otherwise only show.
		// Adopted before the message is delivered, so a turn that ends at once is not
		// missed.
		h.mu.Lock()
		if h.adopted == nil {
			h.adopted = map[string]bool{}
		}
		h.adopted[id] = true
		h.mu.Unlock()
	}
	delivery, err := h.m.Deliver(id, message, false)
	if err != nil {
		return "", err
	}
	a, err := h.m.Get(id)
	if err != nil {
		return "", err
	}
	switch {
	case delivery == subagent.Started && !a.Background:
		return h.follow(ctx, a)
	case delivery == subagent.Started:
		return fmt.Sprintf("%s started a new turn in the background. %s", id, backgroundReportNote), nil
	case delivery == subagent.Steered:
		return fmt.Sprintf("%s is running; it reads the message at its next step, or answers it in a turn of its own if it was already finishing. Either way you get the report of its current work too.", id), nil
	}
	return fmt.Sprintf("%s has the message and starts once a running agent finishes (at most %d run at once).", id, h.m.Config().MaxRunning), nil
}

// Wait waits for agents to finish, answering their approvals meanwhile, and returns
// their reports.
func (h *agentHost) Wait(ctx context.Context, ids []string, all bool, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	var done []subagent.Result
	for {
		// A pause for the commands typed meanwhile.
		h.serveMidTurn(ctx)
		res, err := h.m.WaitOrWake(ctx, ids, all, time.Until(deadline), ui.LineQueued)
		done = mergeResults(done, res.Done)
		if errors.Is(err, subagent.ErrWoken) {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			continue
		}
		if errors.Is(err, subagent.ErrApprovalPending) {
			h.serveApprovals(ctx, h.cfg)
			if ctx.Err() != nil {
				// The reports found so far never reach the model; they stay pending.
				return "", ctx.Err()
			}
			if !all && len(done) > 0 {
				return h.deliverWait(done, res.Running, false, timeout), nil
			}
			continue
		}
		if err != nil {
			return "", err
		}
		return h.deliverWait(done, res.Running, res.TimedOut, timeout), nil
	}
}

// mergeResults adds results not yet in done.
func mergeResults(done, more []subagent.Result) []subagent.Result {
	for _, r := range more {
		seen := false
		for _, d := range done {
			if d.ID == r.ID {
				seen = true
				break
			}
		}
		if !seen {
			done = append(done, r)
		}
	}
	return done
}

// deliverWait is formatWait for a wait that returns to the model: the reports in done
// are delivered from now on.
func (h *agentHost) deliverWait(done []subagent.Result, running []string, timedOut bool, timeout time.Duration) string {
	for _, r := range done {
		h.m.MarkDelivered(r.ID)
	}
	return h.formatWait(done, running, timedOut, timeout)
}

func (h *agentHost) formatWait(done []subagent.Result, running []string, timedOut bool, timeout time.Duration) string {
	if len(done) == 0 && len(running) == 0 {
		return "No subagents are running and no reports are waiting."
	}
	var parts []string
	for _, r := range done {
		parts = append(parts, h.wrapResult(r))
	}
	if len(running) > 0 {
		parts = append(parts, "Still running: "+strings.Join(running, ", ")+".")
	}
	if timedOut {
		parts = append(parts, fmt.Sprintf("The wait timed out after %s; the agents still running keep going.", textfmt.Elapsed(timeout)))
	}
	return strings.Join(parts, "\n\n")
}

// Stop stops an agent for good.
func (h *agentHost) Stop(id string) (string, error) {
	if err := h.m.Stop(id); err != nil {
		return "", err
	}
	a, err := h.m.Get(id)
	if err != nil {
		return "Stopped " + id + ".", nil
	}
	return fmt.Sprintf("Stopped %s (%s); it is %s.", id, a.Label, a.State()), nil
}

var _ tools.AgentHost = (*agentHost)(nil)
