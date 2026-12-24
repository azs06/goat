package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

// The subagents files join internal/subagent to the turn loop. A subagent's turn is an
// ordinary agent.RunTurn on its own goroutine, with options that keep it off the terminal:
// its work goes to the agent's event ring through ringSink, its run_bash approvals go
// to the broker for main to ask about, and it never reads stdin. Only main, on its own
// goroutine, prints what agents do and asks the user about their commands.
//
//	subagents.go            the host, and how a subagent's turn runs
//	subagents_tools.go      the tools main starts, messages and waits for agents with
//	subagents_group.go      several foreground agents started by one response
//	subagents_events.go     what an agent's turn records, and how main shows it
//	subagents_reports.go    getting finished agents' reports to the right conversation
//	subagents_approvals.go  asking the user about agents' commands
//	subagents_command.go    /agents, its picker and log, and the footer's badge
//	subagents_attach.go     the attach view: watching one agent and sending it messages

// childSettings is what a subagent's turns run with, taken from main when it is spawned.
type childSettings struct {
	model    provider.Model
	effort   provider.Effort
	codeMode bool
	vision   bool
}

// childBox is the conversation this package keeps in a subagent (Agent.SetConv). Each
// save stores a new box, so a reader never sees one half written.
type childBox struct {
	settings childSettings
	conv     agent.State
}

// agentHost runs the subagent tools for the main agent on top of a subagent.Manager.
// Its tool methods run on main, inside a tool call; runChild runs on turn goroutines.
type agentHost struct {
	m   *subagent.Manager
	cfg *config

	// interactive is set when main can ask the user about a subagent's command.
	interactive bool
	// mainPlanMode is main's plan mode, which general subagents follow call by call.
	mainPlanMode atomic.Bool
	// convSeq numbers the subagents' conversation ids.
	convSeq atomic.Uint64

	mu sync.Mutex
	// settings is main's current model and modes, refreshed by sync.
	settings childSettings
	// pending holds the settings of agents whose first turn has not taken them yet,
	// by conversation id.
	pending map[string]childSettings
	// lineage holds the earlier ids of main's current conversation: compaction and a
	// model switch carry it on under a new id, and the agents it spawned before still
	// report to it. /clear and /resume start another one and empty it.
	lineage map[string]bool
	// adopted holds the agents of an earlier conversation that main's current one sent
	// a message to: their reports go to it too. Emptied with lineage.
	adopted map[string]bool
	// groups holds the members of spawn groups whose calls have not run yet, by call
	// ID (PrestartSpawns).
	groups map[string]*groupMember
	// shownAway holds, by agent, the last event the attach view showed during the
	// latest of main's pauses (serveMidTurn), for main's follow to go on after it.
	shownAway map[string]uint64
}

// runningAgents is the session's host, for stopping its agents on every way out.
var runningAgents atomic.Pointer[agentHost]

// newAgentHost returns a host whose agents run within limits; zero limits take the
// defaults.
func newAgentHost(cfg *config, limits subagent.Config, interactive bool) *agentHost {
	h := &agentHost{cfg: cfg, interactive: interactive, pending: map[string]childSettings{}, lineage: map[string]bool{}}
	h.m = subagent.NewManager(limits, func(ctx context.Context, a *subagent.Agent, prompt string) (string, error) {
		report, err := h.runChild(ctx, a, prompt)
		return report, hideEndpointPathsInError(err)
	})
	h.sync(cfg)
	return h
}

// startAgents creates the session's subagent host. Called on main once cfg is set up.
func startAgents(cfg *config, oneShot bool) {
	cfg.agents = newAgentHost(cfg, subagent.DefaultConfig(), cfg.interactive && !oneShot)
	runningAgents.Store(cfg.agents)
}

// sync takes main's current model and modes, for the agents spawned next and for
// general agents' plan mode. Called on main, before each turn and after each command.
func (h *agentHost) sync(cfg *config) {
	if h == nil {
		return
	}
	h.mainPlanMode.Store(cfg.planMode)
	h.mu.Lock()
	h.settings = childSettings{model: cfg.model, effort: cfg.reasoningEffort, codeMode: cfg.codeMode, vision: provider.AcceptsImages(cfg.model)}
	h.mu.Unlock()
}

// endpointHiddenError is an error whose text has the user's base URLs shortened, the
// way goat shows every error. A subagent's error reaches the parent model (in its
// report, its notice and agent_status), and a base URL can carry a credential.
type endpointHiddenError struct{ err error }

func (e endpointHiddenError) Error() string { return provider.HideEndpointPaths(e.err.Error()) }
func (e endpointHiddenError) Unwrap() error { return e.err }

func hideEndpointPathsInError(err error) error {
	if err == nil {
		return nil
	}
	return endpointHiddenError{err}
}

// runChild is the subagent.Runner: one turn of a's conversation.
func (h *agentHost) runChild(ctx context.Context, a *subagent.Agent, prompt string) (string, error) {
	var settings childSettings
	var conv agent.State
	box, ok := a.Conv().(*childBox)
	if ok && box != nil {
		settings, conv = box.settings, box.conv
	} else {
		h.mu.Lock()
		settings, ok = h.pending[a.ConvID]
		delete(h.pending, a.ConvID)
		h.mu.Unlock()
		if ok {
			// Kept at once: a first turn that fails before it saves the conversation,
			// such as on a provider that cannot be set up, must not leave every later
			// turn without a model.
			a.SetConv(&childBox{settings: settings})
		}
	}
	if settings.model.IsZero() {
		return "", errors.New("no model is selected for the subagent")
	}
	p, err := h.cfg.provider(settings.model.Provider)
	if err != nil {
		return "", err
	}

	sink := &ringSink{a: a}
	explore := a.Mode != tools.AgentModeGeneral
	planMode := func() bool { return explore || h.mainPlanMode.Load() }
	opts := agent.Options{
		Model:          settings.model.ID,
		Effort:         settings.effort,
		CodeMode:       settings.codeMode,
		Vision:         settings.vision,
		PlanMode:       planMode(),
		LivePlanMode:   planMode,
		ConversationID: a.ConvID,
		ParentID:       a.ParentConv,
		Sink:           sink,
		InputWait:      &a.InputWait,
		Subagent:       true,
		ApproveBash:    h.childApprover(a),
		TakeSteering: func() string {
			return strings.Join(a.TakeInbox(), "\n\n")
		},
		Checkpoint: func(state agent.State) {
			a.SetConv(&childBox{settings: settings, conv: state})
		},
	}
	next, err := agent.RunTurn(ctx, p, prompt, conv, opts)
	a.SetConv(&childBox{settings: settings, conv: next})
	return sink.report(), err
}

// agentMode is the mode of a live agent, for agent.Options.AgentMode.
func (h *agentHost) agentMode(id string) (string, bool) {
	a, err := h.m.Get(id)
	if err != nil {
		return "", false
	}
	return a.Mode, true
}

// busyWriters are the general agents that may still change the workspace: running,
// winding down after a stop, or holding messages that start a turn once a slot frees.
func (h *agentHost) busyWriters() []string {
	if h == nil {
		return nil
	}
	var ids []string
	for _, info := range h.m.List() {
		if !info.Evicted && info.Active && info.Mode == tools.AgentModeGeneral {
			ids = append(ids, info.ID)
		}
	}
	return ids
}

// deferVerify wraps main's end-of-turn verify. While a general agent still runs, the
// workspace is still changing, so the check is skipped with a notice and pending is
// set: the next turn runs it when it ends, whether or not it changes anything.
func (h *agentHost) deferVerify(verify func(context.Context) (string, error), pending *bool) func(context.Context) (string, error) {
	if h == nil || verify == nil {
		return verify
	}
	return func(ctx context.Context) (string, error) {
		if ids := h.busyWriters(); len(ids) > 0 {
			*pending = true
			fmt.Fprintln(ui.ActivityOut, ui.FormatNotice("Not verifying yet: "+strings.Join(ids, ", ")+" may still change the workspace. The verify command runs when the next turn ends; /verify run runs it now."))
			return "", nil
		}
		*pending = false
		return verify(ctx)
	}
}

// refuseWhileAgentsRun refuses commands that change what running agents depend on,
// such as the keys and the conversation. A stopped agent whose turn has not ended yet,
// and a message waiting to start a turn, count as running: either runs a turn later.
func (c *config) refuseWhileAgentsRun() error {
	if c.agents == nil {
		return nil
	}
	if active := c.agents.m.Active(); active > 0 {
		return fmt.Errorf("%s running; stop agents first (/agents stop all)", textfmt.Plural(active, "subagent"))
	}
	return nil
}

// stopAgentsOnExit stops the session's agents as goat exits, waiting a little for
// their turns to end.
func stopAgentsOnExit(out io.Writer) {
	h := runningAgents.Load()
	if h == nil {
		return
	}
	if running, _, _ := h.m.Counts(); running > 0 {
		fmt.Fprintln(out, ui.FormatNotice("Stopping "+textfmt.Plural(running, "subagent")+"."))
	}
	if stragglers := h.m.StopAll(h.m.Config().StopTimeout); len(stragglers) > 0 {
		fmt.Fprintln(out, ui.FormatWarning("Subagents still running at exit: "+strings.Join(stragglers, ", ")))
	}
}
