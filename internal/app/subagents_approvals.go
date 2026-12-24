package app

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/ui"
)

// childApprover asks about a subagent's run_bash commands. An agent the user answered
// "always" for runs its commands, except ones touching goat's state or keys, and so do
// all agents while the user has auto-approval on (--yes, GOAT_AUTO_APPROVE_BASH or
// /approve on, but not an "always" answered to main). Without a terminal the answer is
// main's approver's: it declines, unless auto-approval is on. Otherwise the request
// waits for main to ask the user.
func (h *agentHost) childApprover(a *subagent.Agent) func(ctx context.Context, command, workdir string) error {
	return func(ctx context.Context, command, workdir string) error {
		guarded := settings.MentionsStateDir(command, workdir) || settings.MentionsConfigDir(command, workdir)
		if !guarded && (a.AutoApprove.Load() || h.sessionAutoApprove()) {
			return nil
		}
		if !h.interactive {
			if h.cfg.approver == nil {
				return fmt.Errorf("%w: approval needs an interactive terminal", ui.ErrDeclined)
			}
			// Not interactive, so it never reads stdin.
			return h.cfg.approver.Approve(ctx, command, workdir)
		}
		a.SetState(subagent.WaitingApproval)
		defer a.SetState(subagent.Running)
		return h.m.Broker.Request(ctx, &subagent.ApprovalRequest{AgentID: a.ID, Label: a.Label, Command: command, Workdir: workdir})
	}
}

// sessionAutoApprove reports whether the user has auto-approval on for the session.
func (h *agentHost) sessionAutoApprove() bool {
	return h.cfg.approver != nil && h.cfg.approver.SessionAutoApprove.Load()
}

// forgetAlways drops every agent's "always", for /approve off.
func (h *agentHost) forgetAlways() {
	if h == nil {
		return
	}
	for _, info := range h.m.List() {
		if a, err := h.m.Get(info.ID); err == nil {
			a.AutoApprove.Store(false)
		}
	}
}

// serveApprovals asks the user about the commands subagents are waiting to run, one at
// a time, on main. "always" applies to the asking agent only.
func (h *agentHost) serveApprovals(ctx context.Context, cfg *config) {
	if h == nil {
		return
	}
	for ctx.Err() == nil {
		req := h.m.Broker.Next()
		if req == nil {
			return
		}
		a, err := h.m.Get(req.AgentID)
		if err != nil {
			req.Answer(err)
			continue
		}
		guarded := settings.MentionsStateDir(req.Command, req.Workdir) || settings.MentionsConfigDir(req.Command, req.Workdir)
		if !guarded && a.AutoApprove.Load() {
			// "always" was answered to an earlier request of the same agent.
			req.Answer(nil)
			continue
		}
		if cfg.input == nil {
			req.Answer(fmt.Errorf("%w: approval needs an interactive terminal", ui.ErrDeclined))
			continue
		}
		// The question ends when the agent stops waiting, too.
		askCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(req.Ctx, cancel)
		asker := &ui.Approver{Input: cfg.input, Interactive: true, Label: ui.RenderApprovalLabel(a.ID, a.Label)}
		err = asker.Approve(askCtx, req.Command, req.Workdir)
		stop()
		cancel()
		if err == nil && asker.AutoApprove.Load() {
			a.AutoApprove.Store(true)
		}
		if err != nil && ctx.Err() != nil {
			err = fmt.Errorf("%w: the user interrupted the question", ui.ErrDeclined)
		}
		req.Answer(err)
	}
}

// serveIdleApprovals asks about the commands agents wait to run, between turns, once
// nothing is typed at the prompt: the rest of a line the user keeps typing must not
// become the answer. The prompt gives way when the line is empty, and a prompt sent
// meanwhile asks first. Ctrl-C declines rather than ending goat.
func serveIdleApprovals(cfg *config) {
	h := cfg.agents
	if h == nil || h.m.Broker.Len() == 0 || cfg.input != nil && cfg.input.Partial != "" {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := ui.RunWithInputGuard(false, func() error {
		h.serveApprovals(ctx, cfg)
		return nil
	})
	if err != nil {
		ui.Warnf("%v", err)
	}
}
