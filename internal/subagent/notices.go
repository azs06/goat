package subagent

import "fmt"

// Notice is a finished background agent's report, waiting to be given to the
// conversation that spawned it. ForModel is false for a turn only the user asked for,
// from the attach view: that one is shown to the user and never given to the model.
type Notice struct {
	AgentID, ParentConv, Text string
	ForModel                  bool
	// turn is the agent's turn count when the report was made, so delivering the
	// agent's latest report drops its notice and leaves an earlier one still owed.
	turn int
}

// maxNotices is the least bound on the finished-agent notices nobody has taken yet;
// noticeCap raises it with the limits.
const maxNotices = 32

// noticeCap bounds the notices nobody has taken yet. Main takes them after every tool
// round and between turns, and in between an agent adds a few (a turn ending, one a
// message that raced its end continues, and one its queued message starts when a slot
// frees), while at most MaxLive agents plus the MaxRunning just spawned are live. The cap
// stays above that, so a report is never dropped, which would also leave its agent free
// to be evicted unseen; it only guards against a bug piling notices up.
func (c Config) noticeCap() int {
	return max(maxNotices, 4*(c.MaxLive+c.MaxRunning))
}

func (m *Manager) addNoticeLocked(a *Agent, forModel bool) {
	text := a.report
	if a.err != nil {
		text = fmt.Sprintf("The agent's turn ended with an error: %v\n\n%s", a.err, a.report)
	}
	m.notices = append(m.notices, Notice{
		AgentID:    a.ID,
		ParentConv: a.ParentConv,
		Text:       WrapReport(a.ID, a.Label, text, 0, true),
		ForModel:   forModel,
		turn:       a.turns,
	})
	if limit := m.cfg.noticeCap(); len(m.notices) > limit {
		m.notices = append([]Notice(nil), m.notices[len(m.notices)-limit:]...)
	}
}

// NoticeCount is how many finished background agents' reports wait to be taken.
func (m *Manager) NoticeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.notices)
}

// TakeNotices removes and returns the notices for parentConv, or every notice when it
// is empty.
func (m *Manager) TakeNotices(parentConv string) []Notice {
	m.mu.Lock()
	defer m.mu.Unlock()
	var taken, kept []Notice
	for _, n := range m.notices {
		if parentConv == "" || n.ParentConv == parentConv {
			taken = append(taken, n)
		} else {
			kept = append(kept, n)
		}
	}
	m.notices = kept
	return taken
}

// MarkDelivered records that the agent's latest report reached the model, so a wait
// on the agent says so instead of giving it again, and its notice is not given either.
func (m *Manager) MarkDelivered(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.agents[id]
	if !ok {
		return
	}
	a.mu.Lock()
	// A turn the user started since the turn main followed ended is not main's.
	current := !a.state.Busy() && (!a.kept || a.last.turn == a.turns)
	a.mu.Unlock()
	if current {
		m.consumeNoticesLocked([]Result{{ID: id}})
	}
}

// MarkNoticeDelivered records that n reached the model. Only the report n carries
// counts: when the agent has finished a newer turn since n was taken, that report and
// its notice are still owed.
func (m *Manager) MarkNoticeDelivered(n Notice) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.agents[n.AgentID]
	if !ok {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turns == n.turn {
		a.delivered = true
	}
}

// ForgetDelivered clears every agent's delivered mark, for a conversation compacted
// into a summary that may no longer hold the reports: a wait gives them again.
func (m *Manager) ForgetDelivered() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.agents {
		a.mu.Lock()
		a.delivered = false
		a.mu.Unlock()
	}
}
