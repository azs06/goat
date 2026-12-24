package subagent

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// testHookTurnReturned, when set by a test, runs on a turn goroutine once its last turn
// has ended, before the goroutine winds down.
var testHookTurnReturned func()

// startTurnLocked starts a turn of a on a new goroutine. Callers hold m.mu and a.mu.
func (m *Manager) startTurnLocked(a *Agent, prompt string) error {
	if m.closed {
		return ErrClosed
	}
	if a.goroutines > 0 {
		// A stopped turn whose runner has not returned yet: two runners must never
		// share one conversation. kick starts the agent once it has gone.
		return ErrBusy
	}
	select {
	case m.sem <- struct{}{}:
	default:
		return ErrLimit
	}
	a.gen++
	gen := a.gen
	a.delivered = false
	a.kicked = false
	a.state = Running
	a.activity = ""
	a.updated = time.Now()
	a.turnDone = make(chan struct{})
	turnCtx, cancel := context.WithCancelCause(a.ctx)
	a.turnCancel = cancel
	a.goroutines++
	m.wg.Add(1)
	go m.runTurns(a, gen, turnCtx, cancel, prompt)
	return nil
}

// runTurns is a turn goroutine. It keeps going while messages arrive in the inbox
// just as a turn ends, so a send that races the end is never lost.
func (m *Manager) runTurns(a *Agent, gen uint64, ctx context.Context, cancel context.CancelCauseFunc, prompt string) {
	defer m.wg.Done()
	// The turn gives its slot back when it ends (finishTurn), before it is announced, so
	// a spawn that follows the announcement finds the slot free. A turn the agent moved
	// on from (it was stopped) gives it back here instead, as its runner returns.
	released := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				_, _, released = m.finishTurn(a, gen, ctx, "", fmt.Errorf("subagent panic: %v", r), false)
			}
		}()
		for {
			reply, err := m.run(ctx, a, prompt)
			next, more, freed := m.finishTurn(a, gen, ctx, reply, err, true)
			if !more {
				released = freed
				return
			}
			prompt = next
		}
	}()
	if testHookTurnReturned != nil {
		testHookTurnReturned()
	}
	if !released {
		<-m.sem
	}
	cancel(nil)
	m.mu.Lock()
	a.mu.Lock()
	a.goroutines--
	a.mu.Unlock()
	if !released {
		// The slot of a stopped turn frees only now: whoever waits for one, such as
		// a spawn group's waiting member, looks again.
		m.broadcastTurnEnd()
	}
	m.kickLocked()
	m.mu.Unlock()
}

// finishTurn records the end of turn gen and returns the next prompt when the inbox
// has messages for the same goroutine to carry on with. A turn the agent has moved on
// from (it was stopped) is ignored. released reports whether the turn gave its running
// slot back: a turn that ends does, before TurnDone is closed.
func (m *Manager) finishTurn(a *Agent, gen uint64, ctx context.Context, reply string, err error, mayContinue bool) (next string, more, released bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if gen != a.gen || !a.state.Busy() {
		return "", false, false
	}
	a.report = CapReport(a.ID, reply, m.cfg.ReportCap)
	a.delivered = false
	a.err = err
	a.turns++
	a.updated = time.Now()
	if mayContinue && len(a.inbox) > 0 && ctx.Err() == nil && !m.closed {
		if a.held > 0 {
			// Main follows this turn: it ends here for main, which takes this result,
			// and the messages go on in a turn of their own.
			state := Idle
			if err != nil {
				state = Failed
			}
			a.recordResultLocked(state)
			close(a.turnDone)
			a.turnDone = make(chan struct{})
		} else if a.owed {
			// The report the model is owed is given now: the turn the inbox starts
			// makes a new one, and only a message from the model makes that one owed.
			m.addNoticeLocked(a, true)
		}
		a.owed = hasModelMessage(a.inbox)
		next := joinMessages(a.inbox)
		a.echoUserLocked(a.inbox)
		a.inbox = nil
		a.state = Running
		a.activity = ""
		m.nudge()
		return next, true, false
	}
	switch {
	case a.ctx.Err() != nil:
		a.state = Stopped
	case ctx.Err() != nil:
		a.state = Idle
		if errors.Is(a.err, context.Canceled) {
			a.err = context.Cause(ctx)
		}
	case err != nil:
		a.state = Failed
	default:
		a.state = Idle
	}
	a.activity = ""
	a.turnCancel = nil
	// The slot is free before anyone hears the turn ended. The goroutine still counts in
	// a.goroutines until it returns, so the agent's own next turn waits for it (ErrBusy)
	// and is kicked then.
	<-m.sem
	a.recordTurnEndLocked()
	close(a.turnDone)
	// A background turn is announced; so is a turn the model is owed that started from
	// the inbox once a slot freed, since nobody follows it the way a foreground spawn or
	// send is followed.
	if a.state != Stopped && (a.Background && (a.owed || a.ID != m.attached) || a.kicked && a.owed) {
		m.addNoticeLocked(a, a.owed)
	}
	// A message from the model still waiting starts a turn it is owed the report of.
	a.owed = hasModelMessage(a.inbox)
	m.broadcastTurnEnd()
	m.nudge()
	return "", false, true
}

// kickLocked starts the oldest agents that are waiting with messages in their inbox,
// while there are free slots. Callers hold m.mu.
func (m *Manager) kickLocked() {
	for _, id := range m.order {
		a := m.agents[id]
		a.mu.Lock()
		var err error
		if !a.state.Busy() && a.state != Stopped && len(a.inbox) > 0 {
			inbox := a.inbox
			a.inbox = nil
			if err = m.startTurnLocked(a, joinMessages(inbox)); err != nil {
				a.inbox = inbox
			} else {
				a.kicked = true
				a.echoUserLocked(inbox)
				m.nudge()
			}
		}
		a.mu.Unlock()
		if errors.Is(err, ErrLimit) || errors.Is(err, ErrClosed) {
			return
		}
	}
}

// runningLocked reports whether a has a turn in flight, or messages waiting for a slot
// that start one. Callers hold a.mu.
func (a *Agent) runningLocked() bool {
	return a.state.Busy() || a.state != Stopped && len(a.inbox) > 0
}
