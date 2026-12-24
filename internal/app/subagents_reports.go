package app

import (
	"fmt"
	"strings"
	"sync"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

// heldWarnings are workspace warnings given while agents may be running: a subagent's
// file change runs on its own goroutine, which must never write to the terminal over
// the prompt or the attach view. Main shows them where it shows agents' notices.
var heldWarnings struct {
	sync.Mutex
	lines []string
}

// workspaceWarnf is workspace.Warnf: a warning, held for main while any agent may still
// be changing files. Main's own warnings in that window wait until its next tool round.
func workspaceWarnf(format string, args ...any) {
	if h := runningAgents.Load(); h != nil && h.m.Active() > 0 {
		heldWarnings.Lock()
		heldWarnings.lines = append(heldWarnings.lines, fmt.Sprintf(format, args...))
		heldWarnings.Unlock()
		return
	}
	ui.Warnf(format, args...)
}

// showHeldWarnings shows the warnings held for main. Called on main.
func showHeldWarnings() {
	heldWarnings.Lock()
	lines := heldWarnings.lines
	heldWarnings.lines = nil
	heldWarnings.Unlock()
	for _, line := range lines {
		ui.Warnf("%s", line)
	}
}

// noticeHeader introduces a background agent's report to the model.
func noticeHeader(id string) string {
	return fmt.Sprintf("[automated: subagent %s finished — not from the user]", id)
}

// takeNotices takes the reports of background agents that finished, shows a line for
// each, and returns those of the active conversation's agents in one text for the
// model, which then has them. Reports of another conversation's agents, and of turns
// only the user asked for, are only shown.
func (h *agentHost) takeNotices(show func(string)) []string {
	if h == nil {
		return nil
	}
	var texts []string
	for _, n := range h.m.TakeNotices("") {
		show(h.noticeLine(n))
		if n.ForModel && (h.inMainLineage(n.ParentConv) || h.isAdopted(n.AgentID)) {
			texts = append(texts, noticeHeader(n.AgentID)+"\n"+n.Text)
			h.m.MarkNoticeDelivered(n)
		}
	}
	return texts
}

// inMainLineage reports whether conv is main's current conversation, or an earlier id
// of it from before a compaction.
func (h *agentHost) inMainLineage(conv string) bool {
	if conv == history.ActiveConversationID {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lineage[conv]
}

// isAdopted reports whether main's current conversation took over agent id's reports
// by sending it a message (Send).
func (h *agentHost) isAdopted(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.adopted[id]
}

// carryLineage records that main's conversation went on from previous under a new id,
// so the agents spawned under previous keep reporting to it. Called on main.
func (h *agentHost) carryLineage(previous string) {
	if h == nil || previous == "" || previous == history.ActiveConversationID {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lineage == nil {
		h.lineage = map[string]bool{}
	}
	h.lineage[previous] = true
}

// forgetDelivered is a compaction, model switch, /clear or /resume: the conversation
// main goes on with may not hold the reports already delivered, so a wait on those
// agents gives them again.
func (h *agentHost) forgetDelivered() {
	if h != nil {
		h.m.ForgetDelivered()
	}
}

// leaveLineage is a switch to another conversation, such as /clear or /resume: the
// agents of the one before only show their reports from now on.
func (h *agentHost) leaveLineage() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	clear(h.lineage)
	clear(h.adopted)
}

// noticeLine is the line shown when a background agent finishes.
func (h *agentHost) noticeLine(n subagent.Notice) string {
	g := style.Glyphs()
	label, verb, mark := "", "finished", g.OK
	if a, err := h.m.Get(n.AgentID); err == nil {
		label = " " + textfmt.EscapeControls(textfmt.OneLine(a.Label))
		if a.State() == subagent.Failed {
			verb, mark = "failed", g.Fail
		}
	}
	return fmt.Sprintf("%s %s%s %s %s /agents %s", mark, n.AgentID, label, verb, g.Dot, n.AgentID)
}

// turnNotices is the takeNotices hook of a main turn: finished agents' reports go to
// the model with the next tool results.
func (h *agentHost) turnNotices() string {
	showHeldWarnings()
	return strings.Join(h.takeNotices(func(line string) {
		showAgentActivity(ui.FormatNotice(line) + "\n")
	}), "\n\n")
}

// collectAgentNotices, between turns, shows the agents that finished and keeps their
// reports for the next message.
func collectAgentNotices(cfg *config) {
	showHeldWarnings()
	taken := cfg.agents.takeNotices(func(line string) {
		fmt.Fprintln(ui.ActivityOut, ui.FormatNotice(line))
	})
	if len(taken) == 0 {
		return
	}
	// The reports go before the next prompt; the history keeps them too, once however
	// often that prompt is tried, so a summary of the conversation, or its export, has
	// what the model acted on.
	history.Record(history.Entry{Type: "user", Content: strings.Join(taken, "\n\n"), Provider: cfg.model.Provider})
	cfg.agentNotices = append(cfg.agentNotices, taken...)
}

// agentNoticesNote goes before the next prompt with the reports of the background
// agents that finished between turns.
func agentNoticesNote(notices []string) string {
	if len(notices) == 0 {
		return ""
	}
	return strings.Join(notices, "\n\n") + "\n\n"
}
