package subagent

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Delivery is what became of a message Send accepted.
type Delivery int

const (
	// Started: the message began a new turn.
	Started Delivery = iota
	// Steered: the agent is running and reads the message at its next tool round.
	Steered
	// Queued: no slot is free; the message starts a turn once one frees.
	Queued
	// AfterTask: the agent works on the task main is waiting on; the user's message
	// starts a turn of its own once that ends.
	AfterTask
)

// Send gives an agent a message. A running agent finds it in its inbox at its next
// tool round. An idle or failed agent starts a new turn with it, or, when no slot is
// free, keeps it in the inbox and starts when one frees. A stopped agent refuses the
// model (fromUser false) with ErrStopped; the user resumes it. started reports
// whether a new turn began.
func (m *Manager) Send(id, text string, fromUser bool) (started bool, err error) {
	d, err := m.Deliver(id, text, fromUser)
	return err == nil && d == Started, err
}

// Deliver is Send, saying what became of the message. A message from the user that a
// turn takes as its prompt is shown in the agent's events as that turn starts, so the
// attach view shows each message once whatever the agent was doing. A message from
// the model makes the agent's next report owed to the model.
func (m *Manager) Deliver(id, text string, fromUser bool) (Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return 0, ErrClosed
	}
	a, err := m.getLocked(id)
	if err != nil {
		return 0, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.state == Stopped && !fromUser {
		return 0, fmt.Errorf("%s was stopped; only the user can resume it: %w", id, ErrStopped)
	}
	if len(a.inbox) >= m.cfg.InboxCap {
		return 0, fmt.Errorf("%s has %d messages waiting: %w", id, len(a.inbox), ErrInboxFull)
	}
	a.inbox = append(a.inbox, message{text: text, fromUser: fromUser})
	if !fromUser {
		// A running turn is owed to the model once it takes the message (TakeInbox);
		// one it leaves in the inbox starts the next turn, which is owed instead.
		if !a.state.Busy() {
			a.owed = true
		}
		// The user's "always" covered the work they saw this agent asked to do, not
		// whatever the model sends it next.
		a.AutoApprove.Store(false)
	}
	a.updated = time.Now()
	defer m.nudge()
	if a.state.Busy() {
		if !fromUser {
			// Main is single-threaded, so a turn the model steers is one nothing
			// follows (a user's turn from the attach view, or one a follow gave up
			// on): its report is announced like a kicked turn's.
			a.kicked = true
		}
		if fromUser && a.held > 0 {
			return AfterTask, nil
		}
		return Steered, nil
	}
	if a.state == Stopped {
		a.ctx, a.cancel = context.WithCancelCause(m.root)
		a.state = Idle
	}
	inbox := a.inbox
	a.inbox = nil
	switch err := m.startTurnLocked(a, joinMessages(inbox)); {
	case err == nil:
		a.echoUserLocked(inbox)
		return Started, nil
	case errors.Is(err, ErrLimit) || errors.Is(err, ErrBusy):
		a.inbox = inbox
		return Queued, nil
	default:
		a.inbox = inbox
		return 0, err
	}
}

// Attached is the agent SetAttached last recorded, "" for none.
func (m *Manager) Attached() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attached
}

// SetAttached records the agent the user is looking at in the attach view, "" for
// none. A turn of that agent the user started is not announced when it ends: the user
// saw it end.
func (m *Manager) SetAttached(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.attached = id
}

// Hold marks a as followed by main until Release: it is not evicted, and the result
// of the turn main follows is kept for LastResult, whatever turn the user starts
// meanwhile.
func (m *Manager) Hold(a *Agent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.mu.Lock()
	if a.held == 0 {
		// The turn main follows is the running one, or the one that just ended.
		a.kept = !a.state.Busy()
	}
	a.held++
	a.mu.Unlock()
}

// Release ends a Hold.
func (m *Manager) Release(a *Agent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.mu.Lock()
	if a.held > 0 {
		a.held--
	}
	if a.held == 0 && a.kept {
		// Turns the user ran meanwhile were not recorded; the latest one is now.
		a.kept = false
		if !a.state.Busy() {
			a.recordTurnEndLocked()
		}
	}
	a.mu.Unlock()
}
