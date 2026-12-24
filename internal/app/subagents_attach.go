package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

// The attach view shows one agent's work as it happens and sends it messages. Like the
// rest of goat it reads stdin through one reader at a time: it takes its lines from the
// key capture of the command it runs in, the same queue a turn uses.

// agentDivider is the rule that opens an agent's view: "── a2 · fix flaky test ·
// general ── what".
func agentDivider(info subagent.Info, what string) string {
	g := style.Glyphs()
	rule := g.HLine + g.HLine
	text := rule + " " + info.ID + " " + g.Dot + " " + textfmt.EscapeControls(textfmt.OneLine(info.Label)) + " " + g.Dot + " " + info.Mode + " " + rule + " " + what
	return style.Subtle.Render(style.TruncateToWidth(text, max(ui.TerminalWidth()-1, 20)))
}

// attachReplay is how many recent events attaching shows.
const attachReplay = 60

// replayAgent is the start of the attach view: the divider, then the agent's latest
// events, after a line counting those left out. It returns the last event's Seq.
func replayAgent(a *subagent.Agent, what string) (string, uint64) {
	var b strings.Builder
	b.WriteString(agentDivider(a.Info(), what) + "\n")
	ring := a.Ring()
	if ring == nil {
		return b.String(), 0
	}
	events := ring.Since(0)
	hidden := ring.Dropped()
	if len(events) > attachReplay {
		hidden += len(events) - attachReplay
		events = events[len(events)-attachReplay:]
	}
	if hidden > 0 {
		b.WriteString(style.Subtle.Render(fmt.Sprintf("%s %s (/agents log %s)", style.Glyphs().Ellipsis, textfmt.Plural(hidden, "earlier event"), a.ID)) + "\n")
	}
	var cursor uint64
	for _, e := range events {
		b.WriteString(renderAgentEvent(e))
		cursor = e.Seq
	}
	return b.String(), cursor
}

// attachAction is what a line typed in the attach view leads to.
type attachAction int

const (
	attachStay attachAction = iota
	attachBack
	attachSwitch
)

// attachReadOnly are the commands that run in the attach view; the rest act on the
// main conversation.
var attachReadOnly = map[string]bool{"agents": true, "help": true, "ps": true, "tools": true, "output": true}

// attach shows an agent's work as it happens and sends it what the user types, until
// /back or Ctrl-C, which leave the agent running (in plain mode Ctrl-C interrupts the
// turn it shows). /agents <id> switches agents. A turn
// the user starts here is not announced when it ends while the user still looks on.
//
// Opened during main's turn (runsMidTurn), it is one of main's pauses: main's turn
// waits until the view closes, and Ctrl-C only closes the view, leaving the turn
// running.
func (h *agentHost) attach(ctx context.Context, cfg *config, a *subagent.Agent) error {
	midTurn := runsMidTurn(ctx)
	if midTurn {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		defer redirectInterrupt(cancel)()
		// What is typed here is for the agent, not commands for main's pause.
		defer ui.SetMidTurn(ui.SetMidTurn(false))
		defer ui.SetTurnStatus("")
	}
	defer h.m.SetAttached("")
	// Lines queued, and the line typed, before the view opened were meant for main:
	// they wait, and go to main as they would have once the view closes. Ctrl-C sends
	// nothing, so after it the queued lines wait in the prompt instead.
	held := ui.HoldQueuedInput()
	defer func() { ui.RestoreQueuedInput(held, ctx.Err() != nil) }()
	for {
		h.m.SetAttached(a.ID)
		next, err := h.attachOnce(ctx, cfg, a)
		if err != nil || next == "" {
			return err
		}
		other, err := h.m.Get(next)
		if err != nil {
			showAgentActivity(ui.FormatError(err.Error()) + "\n")
			continue
		}
		a = other
	}
}

// attachOnce is the attach view of one agent. It returns the id of the agent to switch
// to, or "" when the user went back to main.
func (h *agentHost) attachOnce(ctx context.Context, cfg *config, a *subagent.Agent) (string, error) {
	if !ui.CapturingKeys() || !style.Enabled() {
		return h.attachPlain(ctx, cfg, a)
	}
	ui.StopSpinner()
	dot := " " + style.Glyphs().Dot + " "
	what := "type to message" + dot + "/stop interrupts" + dot + "/back or Ctrl-C returns"
	hint := "type a message for " + a.ID + dot + "/back returns"
	if runsMidTurn(ctx) {
		// Main's turn waits on this view, on main's goroutine; the agents do not.
		what = "main's turn paused" + dot + what
		hint = "type a message for " + a.ID + dot + "/back returns to main's turn"
		ui.SetTurnStatus("attached to " + a.ID + dot + "main's turn paused")
	}
	replay, cursor := replayAgent(a, what)
	h.noteShown(a.ID, cursor)
	fmt.Print("\n" + replay)
	ui.SetQueueHint(hint)
	defer ui.SetQueueHint("")
	ui.StartSpinnerHint(attachLabel(a), "ctrl-c returns to main")
	// Lines not handled yet go back to the input, so nothing typed here reaches main.
	defer ui.ReturnQueuedLinesToEditor()
	defer ui.StopSpinner()

	ring := a.Ring()
	var notify <-chan struct{}
	if ring != nil {
		notify = ring.Notify()
	}
	for {
		h.showAttached(a, ring, &cursor)
		if ctx.Err() != nil {
			ui.StopSpinner()
			fmt.Fprintln(ui.ActivityOut, ui.FormatNotice("Back on main; "+a.ID+" keeps going (/agents "+a.ID+" returns)."))
			return "", nil
		}
		// As at the idle prompt, an approval waits while the user has text typed: the
		// rest of the line would become its answer. Emptying the line wakes this loop.
		if h.m.Broker.Len() > 0 && ui.QueueEditorEmpty() {
			h.serveApprovals(ctx, cfg)
			continue
		}
		if line, ok := ui.TakeQueuedLine(); ok {
			switch action, target := h.attachLine(ctx, cfg, a, line); action {
			case attachBack:
				ui.StopSpinner()
				fmt.Fprintln(ui.ActivityOut, ui.FormatNotice("Back on main."))
				return "", nil
			case attachSwitch:
				return target, nil
			}
			continue
		}
		select {
		case <-notify:
		case <-h.m.Broker.Pending():
		case <-ui.LineQueued:
		case <-h.m.Changed():
		case <-ctx.Done():
		}
	}
}

// attachLabel is the spinner's text in the attach view.
func attachLabel(a *subagent.Agent) string {
	info := a.Info()
	activity := info.Activity
	if !info.State.Busy() {
		activity = agentStateText(info)
	} else if activity == "" {
		activity = "working"
	}
	return a.ID + " " + style.Glyphs().Dot + " " + activity
}

// showAttached prints the agent's events after cursor and names what it does.
func (h *agentHost) showAttached(a *subagent.Agent, ring *subagent.EventRing, cursor *uint64) {
	if ring != nil {
		if events := ring.Since(*cursor); len(events) > 0 {
			*cursor = events[len(events)-1].Seq
			var b strings.Builder
			for _, e := range events {
				b.WriteString(renderAgentEvent(e))
			}
			showAgentActivity(b.String())
			h.noteShown(a.ID, *cursor)
		}
	}
	ui.RelabelSpinner(attachLabel(a))
}

// attachLine handles one line typed in the attach view: text goes to the agent, /back
// returns, /stop interrupts its turn, and read-only commands run; other commands act
// on main and are refused here.
func (h *agentHost) attachLine(ctx context.Context, cfg *config, a *subagent.Agent, line string) (attachAction, string) {
	say := func(text string) { showAgentActivity(text + "\n") }
	text := strings.TrimSpace(line)
	switch strings.ToLower(text) {
	case "":
		return attachStay, ""
	case "/back":
		return attachBack, ""
	case "/stop":
		if !a.State().Busy() {
			say(ui.FormatNotice(a.ID + " is not running."))
			return attachStay, ""
		}
		a.InterruptTurn(subagent.ErrUserInterrupt)
		say(ui.FormatNotice("Interrupting " + a.ID + "; it keeps its conversation."))
		return attachStay, ""
	}
	if strings.HasPrefix(text, "!") {
		say(ui.FormatNotice("commands act on the main conversation; /back first"))
		return attachStay, ""
	}
	if strings.HasPrefix(text, "/") {
		cmd, args, err := lookupCommand(text)
		if err != nil {
			say(ui.FormatError(err.Error()))
			return attachStay, ""
		}
		if cmd != nil {
			if cmd.Name == "agents" && len(args) == 0 {
				say(renderAgentsTable(h.m.List(), time.Now()))
				return attachStay, ""
			}
			if cmd.Name == "agents" && len(args) == 1 {
				if args[0] == a.ID {
					return attachStay, ""
				}
				if _, err := h.m.Get(args[0]); err == nil {
					return attachSwitch, args[0]
				}
			}
			if !attachReadOnly[cmd.Name] {
				say(ui.FormatNotice("commands act on the main conversation; /back first"))
				return attachStay, ""
			}
			resume := ui.PauseSpinner()
			if err := cmd.callback(ctx, cfg, args); err != nil {
				fmt.Println(ui.FormatError(err.Error()))
			}
			resume()
			return attachStay, ""
		}
	}
	note, err := h.sendFromUser(a, text)
	switch {
	case err != nil:
		say(ui.FormatError(err.Error()))
	case note != "":
		say(ui.FormatNotice(note))
	}
	return attachStay, ""
}

// sendFromUser gives an agent the user's message. It starts a new turn of an agent
// that is not running, the user's to resume even when stopped; a running agent reads
// it at its next step. Either way the message shows in the agent's events once, when
// a turn takes it, and the note says what became of it.
func (h *agentHost) sendFromUser(a *subagent.Agent, text string) (string, error) {
	delivery, err := h.m.Deliver(a.ID, text, true)
	if err != nil {
		return "", err
	}
	switch delivery {
	case subagent.Started:
		return "", nil
	case subagent.Steered:
		return a.ID + " reads it at its next step.", nil
	case subagent.AfterTask:
		return a.ID + " answers once it finishes the task main is waiting on.", nil
	}
	running, _, _ := h.m.Counts()
	return fmt.Sprintf("%s running; message kept in %s's inbox until one finishes.", textfmt.Plural(running, "agent"), a.ID), nil
}

// attachPlain is the attach view without the live input line: plain output, or no
// key capture. It asks for one message at a time and shows the turn it starts.
func (h *agentHost) attachPlain(ctx context.Context, cfg *config, a *subagent.Agent) (string, error) {
	replay, cursor := replayAgent(a, "type a message; an empty line returns")
	fmt.Print(replay)
	ring := a.Ring()
	h.followPlain(ctx, cfg, a, ring, &cursor)
	for ctx.Err() == nil {
		answer, err := cfg.ask(ctx, "message for "+a.ID+" (empty returns): ")
		if err != nil || answer == "" {
			return "", nil
		}
		switch action, target := h.attachLine(ctx, cfg, a, answer); action {
		case attachBack:
			return "", nil
		case attachSwitch:
			return target, nil
		}
		h.followPlain(ctx, cfg, a, ring, &cursor)
	}
	return "", nil
}

// followPlain shows the agent's events until its turn ends, answering approvals. Where
// nothing may run in the background, Ctrl-C interrupts the turn as it does a followed
// spawn's: the plain prompt main goes back to would not serve its approvals.
func (h *agentHost) followPlain(ctx context.Context, cfg *config, a *subagent.Agent, ring *subagent.EventRing, cursor *uint64) {
	var notify <-chan struct{}
	if ring != nil {
		notify = ring.Notify()
	}
	for {
		h.showAttached(a, ring, cursor)
		if !a.State().Busy() {
			return
		}
		if ctx.Err() != nil {
			if !h.backgroundAllowed() {
				// As follow does, give the turn StopTimeout to end before the prompt.
				a.InterruptTurn(subagent.ErrUserInterrupt)
				timer := time.NewTimer(h.m.Config().StopTimeout)
				defer timer.Stop()
				select {
				case <-a.TurnDone():
				case <-timer.C:
				}
			}
			return
		}
		select {
		case <-a.TurnDone():
		case <-notify:
		case <-h.m.Broker.Pending():
			h.serveApprovals(ctx, cfg)
		case <-ctx.Done():
		}
	}
}
