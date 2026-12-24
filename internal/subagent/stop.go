package subagent

import (
	"fmt"
	"time"
)

// Stop ends an agent: its turn is cancelled with ErrStopped and it is Stopped at
// once, without waiting for the runner to return; whatever that turn still reports
// is ignored. Its inbox is dropped.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, err := m.getLocked(id)
	if err != nil {
		return err
	}
	a.mu.Lock()
	m.stopLocked(a, ErrStopped)
	a.mu.Unlock()
	m.broadcastTurnEnd()
	m.nudge()
	return nil
}

// stopLocked marks a stopped and cancels its context. Callers hold m.mu and a.mu.
func (m *Manager) stopLocked(a *Agent, cause error) {
	a.cancel(cause)
	a.inbox = nil
	// Whatever the model asked for ended here; a turn the user resumes is the user's.
	a.owed = false
	if a.state == Stopped {
		return
	}
	if a.state.Busy() {
		a.gen++
		a.turnCancel = nil
		a.err = cause
		a.state = Stopped
		a.recordTurnEndLocked()
		close(a.turnDone)
	}
	a.state = Stopped
	a.activity = ""
	a.updated = time.Now()
}

// StopAll shuts the manager down for exit: no new turns, every agent stopped, every
// approval request answered, then up to bound for the runners to return. It returns
// the ids of agents whose runner was still going when the bound passed.
func (m *Manager) StopAll(bound time.Duration) []string {
	m.mu.Lock()
	m.closed = true
	for _, id := range m.order {
		a := m.agents[id]
		a.mu.Lock()
		m.stopLocked(a, ErrShutdown)
		a.mu.Unlock()
	}
	m.stop(ErrShutdown)
	m.broadcastTurnEnd()
	m.mu.Unlock()
	m.nudge()
	m.Broker.DrainAll(ErrShutdown)

	waited := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(waited)
	}()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	select {
	case <-waited:
		return nil
	case <-timer.C:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var stragglers []string
	for _, id := range m.order {
		a := m.agents[id]
		a.mu.Lock()
		if a.goroutines > 0 {
			stragglers = append(stragglers, id)
		}
		a.mu.Unlock()
	}
	return stragglers
}

// Dismiss evicts a finished agent, keeping only its summary. A running agent, or one
// with messages or a report not yet delivered, is refused with ErrBusy.
func (m *Manager) Dismiss(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, err := m.getLocked(id)
	if err != nil {
		return err
	}
	a.mu.Lock()
	ok := m.evictableLocked(a)
	a.mu.Unlock()
	if !ok {
		return fmt.Errorf("%s is still in use: %w", id, ErrBusy)
	}
	m.evictAgentLocked(a)
	m.nudge()
	return nil
}

// DismissFinished evicts every finished agent and returns their ids.
func (m *Manager) DismissFinished() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, id := range append([]string(nil), m.order...) {
		a := m.agents[id]
		a.mu.Lock()
		ok := m.evictableLocked(a)
		a.mu.Unlock()
		if ok {
			m.evictAgentLocked(a)
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		m.nudge()
	}
	return ids
}

// evictLocked evicts the oldest finished agents until at most keep are live, as far
// as it can. Callers hold m.mu.
func (m *Manager) evictLocked(keep int) {
	for i := 0; len(m.agents) > keep && i < len(m.order); {
		a := m.agents[m.order[i]]
		a.mu.Lock()
		ok := m.evictableLocked(a)
		a.mu.Unlock()
		if ok {
			m.evictAgentLocked(a)
			continue
		}
		i++
	}
}

// evictableLocked reports whether a has finished and holds nothing the parent has yet
// to see: no messages, no notice, and no result a follow of main has yet to take
// (Hold). Callers hold m.mu and a.mu.
func (m *Manager) evictableLocked(a *Agent) bool {
	if a.state.Busy() || a.goroutines > 0 || len(a.inbox) > 0 || a.held > 0 {
		return false
	}
	for _, n := range m.notices {
		if n.AgentID == a.ID {
			return false
		}
	}
	return true
}

// evictAgentLocked drops a, keeping a summary. Everything large is set to nil so a
// stray *Agent pointer keeps nothing alive. Callers hold m.mu.
func (m *Manager) evictAgentLocked(a *Agent) {
	a.mu.Lock()
	info := a.infoLocked()
	a.cancel(ErrEvicted)
	a.conv = nil
	a.ring = nil
	a.report = ""
	a.last.Report = ""
	a.inbox = nil
	a.turnCancel = nil
	a.mu.Unlock()
	info.Evicted = true
	delete(m.agents, a.ID)
	for i, id := range m.order {
		if id == a.ID {
			m.order = append(m.order[:i:i], m.order[i+1:]...)
			break
		}
	}
	m.evicted = append(m.evicted, info)
	if len(m.evicted) > m.cfg.MaxEvicted {
		m.evicted = append([]Info(nil), m.evicted[len(m.evicted)-m.cfg.MaxEvicted:]...)
	}
}
