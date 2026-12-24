// Package app is goat itself: it reads the command line, keeps the session (the model, the
// conversation, the modes), runs the prompt loop and the slash commands, starts turns and
// runs the subagents. The packages below it do the work and know nothing of the session.
package app

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/skills"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/terminal"
	"github.com/azs06/goat/internal/ui"
	"github.com/azs06/goat/internal/workspace"
)

// Main runs goat until the user leaves, or a -p run is done; a run that fails ends the
// process with its exit status. version is the release this binary was built as, or "" to
// take it from what Go records in the binary.
func Main(version string) {
	// Before the flags, so --model can name a model of the user's own providers.
	envWarnings, entriesErr := settings.LoadConfig()
	opts, err := parseCLI(os.Args[1:], os.Stdout)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		if entriesErr != nil {
			// A model the broken file would have defined is not the real problem.
			err = entriesErr
		}
		for _, warning := range envWarnings {
			// Such as providers.json being unreadable, which may be why a model is unknown.
			fmt.Fprintln(os.Stderr, "[warn] "+warning)
		}
		fmt.Fprintln(os.Stderr, "goat: "+err.Error())
		os.Exit(2)
	}
	if opts.showVersion {
		fmt.Println("goat " + goatVersion(version))
		return
	}
	if entriesErr != nil {
		log.Fatal(entriesErr)
	}

	// File tools stay out of the config directory, which a workspace such as the home
	// directory contains.
	workspace.ProtectDir(settings.Dir(), "goat's config directory, which holds the user's keys")
	keyWarnings, err := settings.LoadKeys()
	if err != nil {
		log.Fatal(err)
	}
	envWarnings = append(envWarnings, keyWarnings...)
	// Nor into goat's own state, once the global .env, which can set XDG_STATE_HOME, is in.
	workspace.ProtectDir(workspace.StateHome(), "goat's state directory, with the history and undo snapshots")
	// Read at package initialization, before the files loaded.
	style.Detect()
	ui.ReducedMotion = settings.EnvFlag("GOAT_REDUCED_MOTION")
	// Without a key, an interactive session still starts, so /login can add one.
	keyless := len(provider.AvailableNames()) == 0
	if keylessStartFails(keyless, opts.print, terminal.StdinIsTerminal()) {
		// A failed key command or an unreadable global file may be why.
		for _, warning := range envWarnings {
			fmt.Fprintln(os.Stderr, "[warn] "+warning)
		}
		log.Fatal(settings.NoKeyMessage())
	}

	provider.Warnf = ui.Warnf
	history.Warnf = ui.Warnf
	workspace.Warnf = workspaceWarnf
	terminal.Warnf = ui.Warnf
	skills.UserConfigDir = settings.Dir
	ui.ApplyTheme()
	for _, warning := range append(envWarnings, settings.EndpointNotices()...) {
		ui.Warnf("%s", warning)
	}
	// Before the session is read: an older goat kept it in the workspace.
	migrateLegacyState(opts.print)
	cfg := loadConfig(opts)
	cfg.input = ui.NewLineReader(os.Stdin)
	cfg.promptHistory = ui.LoadPromptHistory()
	cfg.interactive = terminal.StdinIsTerminal()
	cfg.approver = &ui.Approver{Input: cfg.input, Interactive: cfg.interactive}
	cfg.approver.AutoApprove.Store(opts.autoApprove || settings.EnvFlag("GOAT_AUTO_APPROVE_BASH"))
	cfg.approver.SessionAutoApprove.Store(cfg.approver.AutoApprove.Load())
	ui.ArgumentCompletions = commandArgumentCompletions(cfg)
	agent.ProjectInstructions = agent.InstructionsText
	// Before the exit paths are set up, so every one of them stops the agents.
	startAgents(cfg, opts.print)
	stopBackgroundOnSignal()

	if opts.print {
		// A one-shot run never asks anything: stdin may hold the prompt itself.
		cfg.interactive = false
		cfg.approver.Interactive = false
		cfg.oneShot = true
		code := runOneShot(cfg, opts)
		stopBackgroundOnExit(os.Stderr)
		showHeldWarnings()
		os.Exit(code)
	}
	if opts.prompt != "" {
		// A prompt on the command line runs first, as if it had been queued.
		ui.Enqueue(opts.prompt)
	}

	printWelcome(cfg)
	if keyless {
		fmt.Println(ui.FormatWarning(keylessNotice()))
	}
	runInteractive(cfg)
}
