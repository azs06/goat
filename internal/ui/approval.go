package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/workspace"
)

// ErrDeclined is what the model is told when the user turns a command down.
var ErrDeclined = errors.New("the user declined to run this command")

// Approver asks the user before each run_bash command unless AutoApprove is set,
// either up front or by answering "always". Without an interactive terminal there is
// nobody to ask, and reading stdin would consume the next scripted prompt, so commands
// are declined.
type Approver struct {
	Input       *LineReader
	Interactive bool
	// AutoApprove is atomic because turns running beside the main one read it.
	AutoApprove atomic.Bool
	// SessionAutoApprove is the auto-approval the user asked for in so many words: --yes,
	// GOAT_AUTO_APPROVE_BASH or /approve on|off, never an "always" answered to one of
	// main's commands. Subagents follow it, read live.
	SessionAutoApprove atomic.Bool
	// Label, when set, names who asks, such as a subagent, above the question.
	Label string
}

// Approve returns nil when command may run in workdir, asking the user when it must.
// Commands that name goat's own state or keys are asked about whatever AutoApprove says.
func (a *Approver) Approve(ctx context.Context, command, workdir string) error {
	touchesState := settings.MentionsStateDir(command, workdir)
	touchesKeys := settings.MentionsConfigDir(command, workdir)
	if a.AutoApprove.Load() && !touchesState && !touchesKeys {
		return nil
	}
	if !a.Interactive {
		if touchesState {
			return fmt.Errorf("%w: commands that touch goat's state directory, with its history and undo snapshots, always need the user's approval", ErrDeclined)
		}
		if touchesKeys {
			return fmt.Errorf("%w: commands that mention goat's config directory, which holds the user's API keys, always need the user's approval", ErrDeclined)
		}
		return fmt.Errorf("%w: approval needs an interactive terminal; set GOAT_AUTO_APPROVE_BASH=1 to allow commands", ErrDeclined)
	}
	if strings.TrimSpace(workdir) == "" {
		workdir = "."
	}

	resume := SuspendInputGuard()
	defer resume()

	if touchesState {
		fmt.Println("\n" + FormatWarning("This command may touch goat's state directory, "+textfmt.DisplayPath(workspace.StateHome())+", with the history and undo snapshots; run_bash changes are not undoable."))
	}
	if touchesKeys {
		fmt.Println("\n" + FormatWarning("This command mentions goat's config directory, where "+textfmt.DisplayPath(settings.EnvPath())+" may hold your API keys."))
	}
	if a.Label != "" {
		fmt.Print("\n" + a.Label)
	}
	if style.Enabled() {
		fmt.Print(renderApprovalCard(command, workdir, TerminalWidth()))
	} else {
		fmt.Printf("\nAllow run_bash in %s?\n%s\n[y]es / [n]o / [a]lways this session (or type feedback to decline): ", textfmt.EscapeControls(workdir), textfmt.Indent(textfmt.EscapeControls(command), "    "))
	}
	answer, err := a.Input.ReadLine(ctx)
	if err != nil {
		if style.Enabled() && errors.Is(err, context.Canceled) {
			// Redraw the prompt row to wipe the "^C" the terminal echoed onto it.
			fmt.Print("\r\x1b[K" + renderApprovalPrompt())
		}
		fmt.Println()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: input closed before approval", ErrDeclined)
		}
		return err
	}

	switch normalized := strings.ToLower(strings.TrimSpace(answer)); normalized {
	case "y", "yes":
		return nil
	case "a", "always":
		a.AutoApprove.Store(true)
		return nil
	case "", "n", "no":
		return ErrDeclined
	default:
		return fmt.Errorf("%w; their feedback: %s", ErrDeclined, strings.TrimSpace(answer))
	}
}

// renderApprovalCard is the framed run_bash approval question, ending with the input
// prompt. Only used in color mode; plain mode keeps its original text. Command lines
// are hard-wrapped, never cut, to fit width so every row keeps the bar and the whole
// command is visible before it is approved.
func renderApprovalCard(command, workdir string, width int) string {
	g := style.Glyphs()
	bar := style.Warning.Render(g.VLine) + " "
	room := width - 3 // the bar, its space, and the last column left free
	if room < 10 {
		room = 10
	}
	var b strings.Builder
	title := style.Warning.Render(g.TopLeft+g.HLine+" ") + style.ApprovalTitle.Render("Run command?")
	where := "in " + textfmt.EscapeControls(workdir)
	if style.VisibleWidth(title)+2+style.VisibleWidth(where) <= room+2 {
		b.WriteString("\n" + title + "  " + style.Muted.Render(where) + "\n")
	} else {
		b.WriteString("\n" + title + "\n")
		for _, row := range hardWrap(where, room) {
			b.WriteString(bar + style.Muted.Render(row) + "\n")
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(textfmt.EscapeControls(command), "\t", "    "), "\n") {
		for _, row := range hardWrap(line, room) {
			b.WriteString(bar + row + "\n")
		}
	}
	b.WriteString(renderApprovalPrompt())
	return b.String()
}

// RenderApprovalLabel is the line above the approval card of a subagent's command,
// naming the agent that asks: "◌ a2 · fix flaky test wants to run:".
func RenderApprovalLabel(id, label string) string {
	mark := "◌"
	if !style.Enabled() {
		mark = "o"
	}
	return style.Warning.Render(mark) + " " + style.Strong.Render(id) + " " + style.Glyphs().Dot + " " + textfmt.EscapeControls(textfmt.OneLine(label)) + " wants to run:"
}

// renderApprovalPrompt is the last row of the approval card, where the answer is typed.
func renderApprovalPrompt() string {
	g := style.Glyphs()
	return style.Warning.Render(g.BottomLeft+g.HLine+" ") +
		style.Accent.Render("[y]") + style.Muted.Render("es "+g.Dot+" ") +
		style.Accent.Render("[n]") + style.Muted.Render("o "+g.Dot+" ") +
		style.Accent.Render("[a]") + style.Muted.Render("lways "+g.Dot+" or type feedback ") +
		style.Accent.Render(g.Prompt) + " "
}

// hardWrap splits plain text into rows of at most width runes.
func hardWrap(text string, width int) []string {
	runes := []rune(text)
	if width < 1 || len(runes) <= width {
		return []string{text}
	}
	var rows []string
	for len(runes) > width {
		rows = append(rows, string(runes[:width]))
		runes = runes[width:]
	}
	return append(rows, string(runes))
}
