package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/ui"
)

// config is the running session: its model, its conversation and the settings that
// commands change.
type config struct {
	model             provider.Model
	reasoningEffort   provider.Effort
	autoCompactTokens int64
	conversation      agent.State
	// ephemeral is set for a -p run that does not continue the saved conversation, and
	// for a start that could not keep the saved one for /resume; its session is never
	// written.
	ephemeral bool
	// staleConversation is set when the saved conversation was built with a different
	// system prompt or tool set; it is compacted before it is used again.
	staleConversation bool
	// promptFingerprint is the fingerprint the conversation was built with.
	promptFingerprint string

	// providers holds the API clients, created on first use. providersMu guards it,
	// since turns running beside the main one look clients up too.
	providersMu sync.Mutex
	providers   map[string]provider.Provider

	input       *ui.LineReader
	interactive bool
	approver    *ui.Approver

	lastPrompt string
	// commandText is the line of the command being run, for commands that need its
	// spacing and quotes kept, such as /verify.
	commandText string
	// promptHistory holds the prompts Up brings back, oldest first.
	promptHistory []string
	// lastModelChoices are the models the last /model listing numbered.
	lastModelChoices []provider.Model
	// planMode, toggled with /plan or started with --plan, lets the agent read and
	// investigate but not change anything: tools that would change files, and run_bash,
	// are refused, and each prompt tells the model so. The tool list itself stays the
	// same, so switching costs no prompt cache.
	planMode bool
	// codeMode, toggled with /codemode or started with --codemode or GOAT_CODEMODE,
	// lets the agent run run_code scripts that call the tools from JavaScript. Like
	// plan mode it is told to the model in each prompt; the tool list stays the same.
	codeMode bool
	// pendingSaved is the saved session goat started without a model to continue it
	// on. It is left on disk untouched, and restored once /login or /model picks a model.
	pendingSaved *history.Session
	// continueSaved, set by -c, makes goat continue the saved conversation. Otherwise
	// each start begins a new one and keeps the saved one for /resume, so an old
	// conversation is not sent again, and paid for again, with every request.
	continueSaved bool
	// keptPrevious is set when this start set the saved conversation aside for /resume.
	keptPrevious bool
	// oneShot is set for a -p run, whose prompt is never a "!" command.
	oneShot bool
	// pendingShell holds the output of the "!" commands run since the last message,
	// ready for the model; it goes with the next message.
	pendingShell []string
	// promptImages are the images pasted at the prompt for the next message, and
	// imageCount numbers their labels for the session. lastImages went with lastPrompt,
	// for /retry.
	promptImages []promptImage
	imageCount   int
	lastImages   []provider.Image
	// agents runs the session's subagents; nil until main starts it.
	agents *agentHost
	// agentNotices are the reports of background subagents that finished between
	// turns, ready for the model; they go with the next message.
	agentNotices []string
	// verifyPending is set when a turn's verify was put off because a general subagent
	// was still changing the workspace; the next turn runs it.
	verifyPending bool
}

// provider returns the client for a provider, creating it the first time. Providers
// without credentials are refused.
func (c *config) provider(name string) (provider.Provider, error) {
	c.providersMu.Lock()
	defer c.providersMu.Unlock()
	if p, ok := c.providers[name]; ok {
		return p, nil
	}
	if err := provider.Unavailable(name); err != nil {
		return nil, err
	}

	var p provider.Provider
	switch name {
	case provider.OpenAI:
		p = provider.NewOpenAI()
	case provider.Anthropic:
		p = provider.NewAnthropic()
	case provider.DeepSeek:
		p = provider.NewDeepSeek()
	default:
		entry, err := provider.NewEntry(name)
		if err != nil {
			return nil, err
		}
		p = entry
	}
	if c.providers == nil {
		c.providers = map[string]provider.Provider{}
	}
	c.providers[name] = p
	return p, nil
}

// cachedProvider is the client already made for a provider, or nil.
func (c *config) cachedProvider(name string) provider.Provider {
	c.providersMu.Lock()
	defer c.providersMu.Unlock()
	return c.providers[name]
}

// forgetProviders drops the cached clients drop reports true for, so they are made
// again on next use.
func (c *config) forgetProviders(drop func(name string) bool) {
	c.providersMu.Lock()
	defer c.providersMu.Unlock()
	for name := range c.providers {
		if drop(name) {
			delete(c.providers, name)
		}
	}
}

func (c *config) currentProvider() (provider.Provider, error) {
	if c.model.IsZero() {
		return nil, fmt.Errorf("no model is selected; pick one with /model, or start goat with -m provider:model")
	}
	return c.provider(c.model.Provider)
}

// keys is where single keys are read from, or nil when goat does not run at an
// interactive terminal.
func (c *config) keys() *ui.LineReader {
	if !c.interactive {
		return nil
	}
	return c.input
}

// ask shows a question and reads one line of answer while a command runs.
func (c *config) ask(ctx context.Context, question string) (string, error) {
	if c.input == nil {
		return "", io.EOF
	}
	resume := ui.SuspendInputGuard()
	defer resume()

	fmt.Print(question)
	answer, err := c.input.ReadLine(ctx)
	if err != nil {
		fmt.Println()
	}
	return strings.TrimSpace(answer), err
}

// loadConfig builds the startup configuration from the saved session, the environment
// and the --model and --effort flags in opts.
func loadConfig(opts cliOptions) *config {
	saved, err := history.LoadSession(history.SessionPath)
	if err != nil {
		ui.Warnf("failed to load the saved session: %v", err)
	}

	model, _ := startupModel(saved, opts.model)
	autoCompactTokens, err := parseAutoCompactTokens(os.Getenv("GOAT_AUTO_COMPACT_TOKENS"))
	if err != nil {
		ui.Warnf("invalid GOAT_AUTO_COMPACT_TOKENS: %v; using the default", err)
		autoCompactTokens = 0
	}

	cfg := &config{model: model, reasoningEffort: startupEffort(saved, opts.effort), autoCompactTokens: autoCompactTokens, planMode: opts.plan, codeMode: opts.codeMode || settings.EnvFlag("GOAT_CODEMODE"), continueSaved: opts.continueSession}
	if opts.print && !opts.continueSession {
		// runOneShot gives the run a conversation of its own; the saved one is left as it is.
		history.ActiveConversationID = history.NewConversationID()
		return cfg
	}
	restoreSavedConversation(cfg, saved)
	return cfg
}

// startupModel picks the first usable model in order: the --model flag, GOAT_MODEL, the
// saved session, OPENAI_MODEL, then a default for whichever provider has credentials.
// Candidates whose provider has no API key are skipped.
func startupModel(saved *history.Session, flag string) (provider.Model, string) {
	type candidate struct{ source, raw string }
	var candidates []candidate
	if raw := strings.TrimSpace(flag); raw != "" {
		candidates = append(candidates, candidate{"--model", raw})
	}
	if raw := strings.TrimSpace(os.Getenv("GOAT_MODEL")); raw != "" {
		candidates = append(candidates, candidate{"GOAT_MODEL", raw})
	}
	if saved != nil && strings.TrimSpace(saved.Model) != "" {
		candidates = append(candidates, candidate{"saved session", saved.Model})
	}
	if settings.Startup.Model != "" {
		candidates = append(candidates, candidate{"config.json", settings.Startup.Model})
	}
	if raw := strings.TrimSpace(os.Getenv("OPENAI_MODEL")); raw != "" {
		candidates = append(candidates, candidate{"OPENAI_MODEL", "openai:" + strings.TrimPrefix(raw, "openai:")})
	}

	for _, c := range candidates {
		ref, err := provider.ResolveModel(c.raw)
		if err != nil {
			if c.source == "config.json" {
				// Its errors repeat the name, and a key may have been pasted there.
				ui.Warnf("ignoring the model in config.json: goat does not know which provider serves it; write it as provider:model")
			} else {
				ui.Warnf("ignoring the model from %s: %v", c.source, err)
			}
			continue
		}
		if unavailable := provider.Unavailable(ref.Provider); unavailable != nil {
			switch c.source {
			case "GOAT_MODEL":
				ui.Warnf("ignoring GOAT_MODEL=%s: %v", c.raw, unavailable)
			case "--model":
				ui.Warnf("ignoring --model %s: %v", c.raw, unavailable)
			case "config.json":
				ui.Warnf("ignoring the model in config.json: %v", unavailable)
			}
			continue
		}
		return ref, c.source
	}
	return provider.DefaultModel(), "default"
}

// startupEffort picks the effort in order: the --effort flag, GOAT_EFFORT, the saved
// session, OPENAI_REASONING_EFFORT, then the default.
func startupEffort(saved *history.Session, flag string) provider.Effort {
	candidates := []struct{ source, value string }{{"--effort", flag}, {"GOAT_EFFORT", os.Getenv("GOAT_EFFORT")}}
	if saved != nil {
		candidates = append(candidates, struct{ source, value string }{"saved session", saved.Effort})
	}
	candidates = append(candidates, struct{ source, value string }{"config.json", settings.Startup.Effort})
	candidates = append(candidates, struct{ source, value string }{"OPENAI_REASONING_EFFORT", os.Getenv("OPENAI_REASONING_EFFORT")})

	for _, candidate := range candidates {
		if strings.TrimSpace(candidate.value) == "" {
			continue
		}
		effort, err := provider.ParseEffort(candidate.value)
		if err != nil {
			ui.Warnf("invalid effort from %s: %v", candidate.source, err)
			continue
		}
		return effort
	}
	return provider.DefaultEffort
}

func parseAutoCompactTokens(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}

	tokens, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || tokens <= 0 {
		return 0, fmt.Errorf("expected a positive token count, got %q", raw)
	}
	return tokens, nil
}

// keylessStartFails reports a start that cannot go on without a key: a one-shot run, or
// input that is not a terminal, where nobody can type /login.
func keylessStartFails(keyless, print, stdinTerminal bool) bool {
	return keyless && (print || !stdinTerminal)
}
