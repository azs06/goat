package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/azs06/goat/internal/gitinfo"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
)

// runInteractive is the prompt loop: it reads a prompt or command, runs it, and
// repeats until the user exits.
func runInteractive(cfg *config) {
	gap := true
	var lastInterrupt time.Time
	for {
		// Background agents that finished since the last turn are shown, and their
		// reports go with the next message; commands they asked to run are asked about.
		collectAgentNotices(cfg)
		serveIdleApprovals(cfg)
		// Messages queued during the last turn run before the prompt comes back.
		var err error
		text, queued := nextQueuedInput()
		if queued {
			fmt.Println("\n" + renderUserMessage(text, terminalWidth()))
		} else {
			text, err = readPrompt(cfg, gap)
		}
		gap = true
		if errors.Is(err, errUIEvent) {
			// A subagent asked or finished while the prompt waited: dealt with at the top
			// of the loop, then the prompt comes back with what was typed.
			gap = false
			continue
		}
		openedAgents := errors.Is(err, errOpenAgents)
		if openedAgents {
			text, err = agentsCommandLine, nil
		}
		if errors.Is(err, context.Canceled) {
			if time.Since(lastInterrupt) < exitConfirmWindow {
				sayGoodbye()
				return
			}
			lastInterrupt = time.Now()
			fmt.Println(formatNotice("Press Ctrl-C again to exit."))
			continue
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				fmt.Fprintf(os.Stderr, "Error reading input: %v\n", err)
			}
			sayGoodbye()
			return
		}
		if strings.TrimSpace(text) == "" {
			gap = false
			continue
		}

		err = handleInput(cfg, text)
		stopSpinner()
		if openedAgents {
			// The prompt left no line behind for Ctrl-G, so none goes above the next.
			gap = false
		}
		if err != nil {
			// Nothing queued is sent after a turn that was interrupted or failed; it
			// waits in the prompt instead.
			returnQueueToPrompt(cfg.input)
		}
		switch {
		case err == nil:
		case errors.Is(err, errExitRequested):
			sayGoodbye()
			return
		case errors.Is(err, context.Canceled):
			if style.Enabled() {
				fmt.Println("\n" + formatWarning("Interrupted "+style.Glyphs().Dot+" tell goat what to do instead"))
			} else {
				fmt.Println("\nInterrupted.")
			}
		default:
			fmt.Println(formatError(err.Error()))
		}
	}
}

// handleInput runs one command or prompt. Ctrl-C cancels it instead of killing the goat.
func handleInput(cfg *config, text string) error {
	ctx, stop := notifyInterrupt(context.Background())
	defer stop()

	shellCommand, afterShell, isShell := shellEscapeText(cfg, text)
	if isShell && afterShell != "" {
		// Only the first line is the command; the rest run after it.
		requeueLines(afterShell)
	}
	var cmd *cliCommand
	var args []string
	if !isShell {
		var err error
		if cmd, args, err = lookupCommand(text); err != nil {
			return err
		}
	}

	// On an interactive color terminal, what is typed while the work runs is queued.
	queueing := cfg.interactive && style.Enabled()
	started := time.Now()
	before, _ := history.Load()
	err := runWithInputGuard(queueing, func() error {
		if queueing {
			fmt.Print(bracketedPasteOn)
			defer fmt.Print(bracketedPasteOff)
			setTurnFooter(turnFooterParts(cfg, !isShell && cmd == nil))
			startKeyCapture(ctx, cfg.input)
			defer stopKeyCapture()
		}
		switch {
		case isShell:
			return runShellEscape(ctx, cfg, shellCommand)
		case cmd != nil:
			cfg.commandText = text
			// A command can change the model or modes the agents take from main.
			defer cfg.agents.sync(cfg)
			return cmd.callback(ctx, cfg, args)
		}
		return runPrompt(ctx, cfg, text)
	})
	if cmd == nil && !isShell && err == nil && style.Enabled() {
		if elapsed := time.Since(started); elapsed >= time.Second {
			stopSpinner()
			cost, cache := history.TurnUsageText(before)
			fmt.Fprintln(activityOut, "\n"+renderWorked(elapsed, cost, cache))
		}
	}
	return err
}

// readPrompt shows the prompt and reads one line. On an interactive color terminal the
// prompt sits between two rules with a status footer below, and once submitted the
// frame is replaced by the highlighted message. There the line is typed in the prompt
// editor, which completes slash commands. gap puts a blank line above the prompt.
// On an interactive terminal Ctrl-C returns context.Canceled instead of killing goat.
func readPrompt(cfg *config, gap bool) (string, error) {
	ctx := context.Background()
	if cfg.interactive {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
	}

	fancy := cfg.interactive && style.Enabled()
	if !fancy {
		fmt.Print("G.O.A.T > ")
		text, err := cfg.input.ReadLine(ctx)
		if err != nil {
			fmt.Println()
		}
		return text, err
	}

	width := terminalWidth()
	if gap {
		fmt.Println()
	}
	parts := footerParts(cfg)
	drawFooter := func() string { return renderFooter(liveFooterParts(parts), width) }
	footer := drawFooter()
	if text, ok, err := editPrompt(ctx, cfg.input, cfg.promptHistory, footer, width, sessionImages{cfg}, cfg.agents.promptEvents(drawFooter)); ok {
		if err == nil && strings.TrimSpace(text) != "" {
			cfg.promptHistory = rememberPrompt(cfg.promptHistory, text)
			fmt.Println(renderUserMessage(text, width))
		}
		return text, err
	}

	// The terminal could not be put in cbreak mode: read a whole line with the
	// terminal echoing it.
	fmt.Print(renderPromptFrame(footer, width))
	text, err := cfg.input.ReadLine(ctx)
	if err != nil {
		// The cursor is still on the prompt line: clear from the rule above it down.
		fmt.Print("\r\x1b[1A\x1b[J")
		return text, err
	}
	if !cfg.input.lastTerminated {
		// Ended with Ctrl-D rather than Enter: nothing moved the cursor below the input
		// yet, which the cleanup expects.
		fmt.Print("\r\n")
	}
	fmt.Print(renderPromptCleanup(text, width))
	if strings.TrimSpace(text) != "" {
		fmt.Println(renderUserMessage(text, width))
	}
	return text, nil
}

// sayGoodbye stops what goat left running in the background and says goodbye.
func sayGoodbye() {
	stopBackgroundOnExit(os.Stdout)
	showHeldWarnings()
	fmt.Println("Closing the Goat... Goodbye!")
}

// exitConfirmWindow is how soon a second Ctrl-C at the prompt has to follow the first
// to exit.
const exitConfirmWindow = 2 * time.Second

// printBanner shows the welcome box with the current model, effort, directory and branch.
func printBanner(cfg *config) {
	cwd, _ := os.Getwd()
	git := ""
	if state, ok := gitinfo.Read(); ok {
		git = state.FooterText()
	}
	fmt.Println(renderBanner(cfg.model.String(), string(cfg.reasoningEffort), textfmt.DisplayPath(cwd), git, terminalWidth()))
}

// printModelLine restates the banner's model row after the model or effort changed, so
// the current values are on screen next to the change. Plain output has no banner box
// and already names the change, so it gets nothing.
func printModelLine(cfg *config) {
	if style.Enabled() {
		fmt.Println(renderModelLine(cfg.model.String(), string(cfg.reasoningEffort), terminalWidth()))
	}
}

// printWelcome shows the banner and the notices about the restored state.
func printWelcome(cfg *config) {
	printBanner(cfg)
	switch {
	case !cfg.conversation.conversation.IsEmpty():
		fmt.Println(formatNotice("Continuing the saved conversation."))
	case cfg.keptPrevious:
		fmt.Println(formatNotice("New conversation; /resume brings back the previous one."))
	}
	if sources := projectInstructionSources(); len(sources) > 0 {
		fmt.Println(formatNotice("Project instructions: " + strings.Join(sources, ", ") + " (sent with each new conversation)."))
	}
	if cfg.approver.autoApprove.Load() {
		message := "run_bash commands are auto-approved (GOAT_AUTO_APPROVE_BASH)."
		if style.Enabled() {
			message = formatWarning(message)
		}
		fmt.Println(message)
	}
}

// footerParts is the status shown under the interactive prompt.
func footerParts(cfg *config) []string {
	parts := []string{cfg.model.String(), "effort " + string(cfg.reasoningEffort)}
	if cfg.planMode {
		parts = append(parts, "plan mode")
	}
	if cfg.codeMode {
		parts = append(parts, "code mode")
	}
	if running := backgroundFooterPart(); running != "" {
		parts = append(parts, running)
	}
	if pending := pendingShellFooterPart(cfg); pending != "" {
		parts = append(parts, pending)
	}
	if state, ok := gitinfo.Read(); ok {
		parts = append(parts, state.FooterText())
	}
	var cache string
	if !cfg.conversation.conversation.IsEmpty() {
		if entries, err := history.Load(); err == nil {
			parts = append(parts, "~"+textfmt.TokenCount(estimateConversationTokens(entries))+" ctx")
			cache = history.ConversationCacheUsage(entries).HitText()
		}
	}
	if cfg.approver != nil && cfg.approver.autoApprove.Load() {
		parts = append(parts, "auto-approve on")
	}
	// The cache hit rate comes after the parts that matter more on a narrow terminal.
	if cache != "" {
		parts = append(parts, cache)
	}
	return append(parts, shortcutsFooterPart)
}

// turnFooterParts is the footer under the input while a turn runs: the prompt's,
// without the shortcuts hint, since "?" is just text there. A prompt's turn also leaves
// out the ! output waiting, which it is about to send or has sent.
func turnFooterParts(cfg *config, prompt bool) []string {
	pending := pendingShellFooterPart(cfg)
	var parts []string
	for _, part := range footerParts(cfg) {
		if (prompt && part == pending) || part == shortcutsFooterPart {
			continue
		}
		parts = append(parts, part)
	}
	return parts
}

const shortcutsFooterPart = "? for shortcuts"
