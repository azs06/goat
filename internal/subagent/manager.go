// Package subagent runs goat's subagents: in-process conversations that do one task
// for the main agent, each turn on its own goroutine. It knows nothing about models,
// tools or the terminal; the app injects the turn itself as a Runner.
//
// Goroutines and leaks. The only goroutines this package starts are turn goroutines,
// one per running turn, each joined by the manager's WaitGroup, and the short-lived
// helper StopAll uses to wait on that group with a bound. An idle agent has no
// goroutine. Every channel a goroutine sends on is either buffered for the one value
// it carries (approval replies) or a one-slot nudge sent without blocking (Changed,
// EventRing.Notify, ApprovalBroker.Pending), so no send can block a turn forever.
// Waiters never subscribe: turn ends are broadcast by closing a channel and replacing
// it, so a waiter that leaves has nothing to clean up. A subagent's approval request
// waits on its own context too and withdraws itself when that ends. StopAll cancels
// every turn and answers every queued request, so after it returns nothing here
// outlives the runner calls themselves.
//
// Locks are taken manager first, then agent, never the other way round.
package subagent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Errors the manager returns, and the causes it cancels turns with.
var (
	ErrLimit             = errors.New("subagent limit reached")
	ErrClosed            = errors.New("subagents are shut down")
	ErrUnknownAgent      = errors.New("no such agent")
	ErrInboxFull         = errors.New("the agent's inbox is full")
	ErrStopped           = errors.New("agent stopped")
	ErrBusy              = errors.New("the agent is running")
	ErrApprovalPending   = errors.New("a subagent is waiting for approval")
	ErrWoken             = errors.New("the wait was woken")
	ErrShutdown          = errors.New("goat is exiting")
	ErrEvicted           = errors.New("agent dismissed")
	ErrParentInterrupted = errors.New("the parent agent was interrupted")
	ErrUserInterrupt     = errors.New("interrupted by the user")
)

// Runner runs one turn of a: it sends prompt to the agent's conversation, keeps the
// conversation with a.SetConv, and returns the final reply. It must return soon after
// ctx ends. It takes the agent as an argument rather than closing over one, so a
// finished conversation is never kept alive by the closure.
type Runner func(ctx context.Context, a *Agent, prompt string) (reply string, err error)

// Config holds the limits. A zero field takes its default.
type Config struct {
	MaxRunning  int           // turns running at once
	MaxLive     int           // agents kept before the oldest finished ones are evicted
	MaxEvicted  int           // summaries kept of evicted agents
	InboxCap    int           // messages waiting for one agent
	ReportCap   int           // bytes of a report kept and passed to the parent
	RingEvents  int           // events kept per agent
	RingBytes   int           // bytes of events kept per agent
	EventText   int           // bytes of each text field of one event
	StopTimeout time.Duration // how long exit waits for turns to end
}

var defaults = Config{
	MaxRunning:  3,
	MaxLive:     8,
	MaxEvicted:  20,
	InboxCap:    16,
	ReportCap:   50 << 10,
	RingEvents:  500,
	RingBytes:   256 << 10,
	EventText:   8 << 10,
	StopTimeout: 3 * time.Second,
}

// DefaultConfig is the default limits, with MaxRunning taken from
// GOAT_MAX_RUNNING_AGENTS when that is a positive number.
func DefaultConfig() Config {
	cfg := defaults
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("GOAT_MAX_RUNNING_AGENTS"))); err == nil && n > 0 {
		cfg.MaxRunning = n
	}
	return cfg
}

func (c Config) withDefaults() Config {
	fill := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	fill(&c.MaxRunning, defaults.MaxRunning)
	fill(&c.MaxLive, defaults.MaxLive)
	fill(&c.MaxEvicted, defaults.MaxEvicted)
	fill(&c.InboxCap, defaults.InboxCap)
	fill(&c.ReportCap, defaults.ReportCap)
	fill(&c.RingEvents, defaults.RingEvents)
	fill(&c.RingBytes, defaults.RingBytes)
	fill(&c.EventText, defaults.EventText)
	if c.StopTimeout <= 0 {
		c.StopTimeout = defaults.StopTimeout
	}
	return c
}

// Manager owns every subagent and the goroutines their turns run on.
type Manager struct {
	cfg Config
	run Runner

	// Broker queues the agents' approval requests for main to serve.
	Broker *ApprovalBroker

	root context.Context
	stop context.CancelCauseFunc
	sem  chan struct{}
	wg   sync.WaitGroup

	changed chan struct{}

	mu        sync.Mutex
	agents    map[string]*Agent
	order     []string
	next      int
	closed    bool
	notices   []Notice
	evicted   []Info
	turnEnded chan struct{}
	// attached is the agent the user is looking at in the attach view, if any.
	attached string
}

// NewManager returns a manager that runs turns with run, within cfg's limits.
func NewManager(cfg Config, run Runner) *Manager {
	cfg = cfg.withDefaults()
	root, stop := context.WithCancelCause(context.Background())
	return &Manager{
		cfg:       cfg,
		run:       run,
		Broker:    NewApprovalBroker(),
		root:      root,
		stop:      stop,
		sem:       make(chan struct{}, cfg.MaxRunning),
		changed:   make(chan struct{}, 1),
		agents:    map[string]*Agent{},
		turnEnded: make(chan struct{}),
	}
}

// Config is the limits the manager runs with.
func (m *Manager) Config() Config {
	return m.cfg
}

// Changed receives a value when any agent changes state or activity, or a notice
// arrives. It holds at most one, for redrawing a footer.
func (m *Manager) Changed() <-chan struct{} {
	return m.changed
}

func (m *Manager) nudge() {
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

// TurnEnded is closed when any agent's turn ends or an agent is stopped. Take it again
// after each wake, before looking at the agents, so no end is missed.
func (m *Manager) TurnEnded() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.turnEnded
}

// broadcastTurnEnd wakes every Wait. Callers hold m.mu.
func (m *Manager) broadcastTurnEnd() {
	close(m.turnEnded)
	m.turnEnded = make(chan struct{})
}

// SpawnOptions describes a new agent and its first turn.
type SpawnOptions struct {
	Label      string
	Mode       string
	ParentConv string
	ConvID     string
	Background bool
	Prompt     string
}

// Spawn creates an agent and starts its first turn. It fails fast with ErrLimit when
// MaxRunning turns are already running, and never queues: a parent waiting on a slot
// its own children hold would deadlock. A foreground caller links its tool call to
// the turn with InterruptTurn.
func (m *Manager) Spawn(opts SpawnOptions) (*Agent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	m.evictLocked(m.cfg.MaxLive - 1)
	now := time.Now()
	ctx, cancel := context.WithCancelCause(m.root)
	a := &Agent{
		ID:         fmt.Sprintf("a%d", m.next+1),
		Label:      opts.Label,
		Mode:       opts.Mode,
		ParentConv: opts.ParentConv,
		ConvID:     opts.ConvID,
		Background: opts.Background,
		m:          m,
		ctx:        ctx,
		cancel:     cancel,
		state:      Idle,
		owed:       true,
		started:    now,
		updated:    now,
		ring:       NewEventRing(m.cfg.RingEvents, m.cfg.RingBytes, m.cfg.EventText),
	}
	a.mu.Lock()
	err := m.startTurnLocked(a, opts.Prompt)
	a.mu.Unlock()
	if err != nil {
		cancel(err)
		return nil, err
	}
	m.next++
	m.agents[a.ID] = a
	m.order = append(m.order, a.ID)
	m.nudge()
	return a, nil
}

// Get returns a live agent. An unknown id's error lists the live agents.
func (m *Manager) Get(id string) (*Agent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getLocked(id)
}

func (m *Manager) getLocked(id string) (*Agent, error) {
	if a, ok := m.agents[id]; ok {
		return a, nil
	}
	if len(m.order) == 0 {
		return nil, fmt.Errorf("%w %q; there are no agents", ErrUnknownAgent, id)
	}
	live := make([]string, 0, len(m.order))
	for _, other := range m.order {
		live = append(live, fmt.Sprintf("%s (%s)", other, m.agents[other].Label))
	}
	return nil, fmt.Errorf("%w %q; the agents are: %s", ErrUnknownAgent, id, strings.Join(live, ", "))
}

// List describes every live agent in spawn order, then the evicted ones still
// remembered.
func (m *Manager) List() []Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	infos := make([]Info, 0, len(m.order)+len(m.evicted))
	for _, id := range m.order {
		infos = append(infos, m.agents[id].Info())
	}
	return append(infos, m.evicted...)
}

// Counts is how many agents are running, how many of those wait for approval, and
// how many are live.
func (m *Manager) Counts() (running, waitingApproval, total int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.agents {
		switch a.State() {
		case Running:
			running++
		case WaitingApproval:
			running++
			waitingApproval++
		}
	}
	return running, waitingApproval, len(m.agents)
}

// Active is how many agents are running a turn, have a runner that has not returned
// yet (a stopped one winding down), or hold messages that start a turn once a slot
// frees. Any of them may still start or run a turn.
func (m *Manager) Active() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, a := range m.agents {
		a.mu.Lock()
		if a.goroutines > 0 || a.state.Busy() || len(a.inbox) > 0 {
			n++
		}
		a.mu.Unlock()
	}
	return n
}
