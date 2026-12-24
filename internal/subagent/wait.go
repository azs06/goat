package subagent

import (
	"context"
	"time"
)

// Result is how an agent's turn ended, as Wait returns it. Delivered is set when the
// report already reached the model before this wait.
type Result struct {
	ID, Label string
	State     State
	Report    string
	Err       error
	Delivered bool
	// EndSeq is the agent's last event of the turn LastResult describes; the events
	// after it belong to later turns.
	EndSeq uint64
	// turn is the number of that turn (Agent.turns).
	turn int
}

// WaitResult is what Wait found: the agents that finished, the ones still running,
// and whether the timeout passed first.
type WaitResult struct {
	Done     []Result
	Running  []string
	TimedOut bool
}

// Wait waits for the agents ids (when empty: the running ones and those with an
// undelivered report) to finish their turns: any one of them, or all of them when
// all is set. It returns when that holds, when timeout passes (TimedOut), when ctx
// ends (with its cause), or with ErrApprovalPending as soon as an agent waits for
// approval. On ErrApprovalPending the caller serves the broker and calls Wait again
// with the time left. The reports it returns are taken from the pending notices, so
// none is delivered twice, except on ErrApprovalPending and ctx's end: the caller
// may never pass those on, so they stay pending until the caller hands them to the
// model and calls MarkDelivered.
func (m *Manager) Wait(ctx context.Context, ids []string, all bool, timeout time.Duration) (WaitResult, error) {
	return m.WaitOrWake(ctx, ids, all, timeout, nil)
}

// WaitOrWake is Wait that also returns, with ErrWoken, when wake receives a value,
// such as for the caller to run something on its own goroutine. Like
// ErrApprovalPending, ErrWoken leaves the reports found so far pending; the caller
// calls it again with the time left.
func (m *Manager) WaitOrWake(ctx context.Context, ids []string, all bool, timeout time.Duration, wake <-chan struct{}) (WaitResult, error) {
	m.mu.Lock()
	targets, err := m.waitTargetsLocked(ids)
	m.mu.Unlock()
	if err != nil || len(targets) == 0 {
		return WaitResult{}, err
	}
	timer := time.NewTimer(max(timeout, 0))
	defer timer.Stop()
	for {
		m.mu.Lock()
		res := m.collectLocked(targets)
		ended := m.turnEnded
		if len(res.Running) == 0 || (!all && len(res.Done) > 0) {
			m.consumeNoticesLocked(res.Done)
			m.mu.Unlock()
			return res, nil
		}
		m.mu.Unlock()
		if m.Broker.Len() > 0 {
			return m.partial(targets, false), ErrApprovalPending
		}
		select {
		case <-ended:
		case <-m.Broker.Pending():
		case <-wake:
			return m.partial(targets, false), ErrWoken
		case <-ctx.Done():
			return m.partial(targets, false), context.Cause(ctx)
		case <-timer.C:
			res := m.partial(targets, true)
			res.TimedOut = true
			return res, nil
		}
	}
}

// partial is what Wait returns when it stops early: the finished agents' reports,
// taken as delivered when consume is set.
func (m *Manager) partial(targets []string, consume bool) WaitResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := m.collectLocked(targets)
	if consume {
		m.consumeNoticesLocked(res.Done)
	}
	return res
}

func (m *Manager) waitTargetsLocked(ids []string) ([]string, error) {
	if len(ids) > 0 {
		for _, id := range ids {
			if _, err := m.getLocked(id); err != nil {
				return nil, err
			}
		}
		return ids, nil
	}
	var targets []string
	for _, id := range m.order {
		a := m.agents[id]
		a.mu.Lock()
		running := a.runningLocked()
		a.mu.Unlock()
		if running || m.hasModelNoticeLocked(id) {
			targets = append(targets, id)
		}
	}
	return targets, nil
}

func (m *Manager) hasModelNoticeLocked(id string) bool {
	for _, n := range m.notices {
		if n.AgentID == id && n.ForModel {
			return true
		}
	}
	return false
}

func (m *Manager) collectLocked(targets []string) WaitResult {
	var res WaitResult
	for _, id := range targets {
		a, ok := m.agents[id]
		if !ok {
			res.Done = append(res.Done, Result{ID: id, State: Stopped, Err: ErrEvicted})
			continue
		}
		a.mu.Lock()
		if a.runningLocked() {
			res.Running = append(res.Running, id)
		} else {
			res.Done = append(res.Done, Result{ID: id, Label: a.Label, State: a.state, Report: a.report, Err: a.err, Delivered: a.delivered})
		}
		a.mu.Unlock()
	}
	return res
}

// consumeNoticesLocked takes the reports in done as delivered: their notices are
// dropped and a later wait says they were given already. Only the notice of an agent's
// latest report goes; one of an earlier turn, which the model has not seen, stays.
func (m *Manager) consumeNoticesLocked(done []Result) {
	if len(done) == 0 {
		return
	}
	// latest is the turn of each live agent's report; -1 for a dismissed agent, all of
	// whose notices go.
	latest := make(map[string]int, len(done))
	for _, r := range done {
		latest[r.ID] = -1
		if a, ok := m.agents[r.ID]; ok {
			a.mu.Lock()
			a.delivered = true
			latest[r.ID] = a.turns
			a.mu.Unlock()
		}
	}
	kept := m.notices[:0:0]
	for _, n := range m.notices {
		turn, ok := latest[n.AgentID]
		if !ok || turn >= 0 && n.turn != turn {
			kept = append(kept, n)
		}
	}
	m.notices = kept
}
