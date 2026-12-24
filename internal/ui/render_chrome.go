package ui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
)

// The application chrome: the welcome banner, the prompt frame and footer, the
// run_bash approval card and command listings. Everything here returns strings, so it
// can be tested; callers decide where they go. Plain mode (style.Enabled() false) gets
// plain text with no escapes.

const maxBannerWidth = 70

// renderRule is a dim horizontal line width cells wide.
func renderRule(width int) string {
	if width < 1 {
		width = 1
	}
	return style.Subtle.Render(strings.Repeat(style.Glyphs().HLine, width))
}

// RenderBanner is the welcome box shown at startup. In plain mode it is the two lines
// goat always printed.
func RenderBanner(model, effort, cwd, git string, width int) string {
	if !style.Enabled() {
		return fmt.Sprintf("Welcome to G.O.A.T 🐐 agent\nModel: %s (effort %s). Type /help for commands.", model, effort)
	}
	g := style.Glyphs()
	if width > maxBannerWidth {
		width = maxBannerWidth
	}
	if width < 20 {
		width = 20
	}
	inner := width - 4 // "│ " and " │"

	row := func(content string) string {
		return style.Accent.Render(g.VLine) + " " + style.PadRight(content, inner) + " " + style.Accent.Render(g.VLine)
	}
	dimRow := func(text string) string { return row(style.Muted.Render(style.TruncateToWidth(text, inner))) }

	title := style.TruncateToWidth("✻ Welcome to G.O.A.T 🐐", inner)
	lines := []string{
		style.Accent.Render(g.TopLeft + strings.Repeat(g.HLine, width-2) + g.TopRight),
		row(style.Title.Render(title)),
		row(""),
		dimRow("model  " + modelEffortText(model, effort)),
		dimRow("cwd    " + cwd),
	}
	if git != "" {
		lines = append(lines, dimRow("git    "+git))
	}
	lines = append(lines,
		row(""),
		dimRow("/ commands "+g.Dot+" ? shortcuts "+g.Dot+" tab completes paths "+g.Dot+" ctrl-c interrupts"),
		style.Accent.Render(g.BottomLeft+strings.Repeat(g.HLine, width-2)+g.BottomRight),
	)
	return strings.Join(lines, "\n")
}

// modelEffortText is the banner's model row: "anthropic:claude-opus-5-5 · effort high".
func modelEffortText(model, effort string) string {
	return model + " " + style.Glyphs().Dot + " effort " + effort
}

// RenderModelLine restates the banner's model row after the model or effort changes,
// since the banner itself stays in the scrollback as it was printed. It is for color
// mode, where there is a banner box to echo.
func RenderModelLine(model, effort string, width int) string {
	return style.Muted.Render(style.TruncateToWidth("  model  "+modelEffortText(model, effort), width-1))
}

// RenderFooter joins the status parts under the prompt with dots, into one dim line
// that fits in width-1 cells; the last column is left free so the cursor never wraps.
// Parts are in order of importance: when they do not fit, the last ones are left out
// rather than cut.
func RenderFooter(parts []string, width int) string {
	join := func(parts []string) string { return "  " + strings.Join(parts, " "+style.Glyphs().Dot+" ") }
	for len(parts) > 1 && style.VisibleWidth(join(parts)) > width-1 {
		parts = parts[:len(parts)-1]
	}
	return style.Subtle.Render(style.TruncateToWidth(join(parts), width-1))
}

// shortcut is one key binding shown by "?" and /help.
type shortcut struct{ keys, action string }

var promptShortcuts = []shortcut{
	{"/", "commands"},
	{"!", "run a shell command"},
	{"tab", "complete command or path"},
	{"↑ ↓", "history, or lines"},
	{"ctrl-j", "new line (or \\ enter)"},
	{"esc", "close a menu"},
	{"ctrl-c", "interrupt; twice to exit"},
	{"alt-← →", "move by word"},
	{"ctrl-u k w", "delete line start, end, word"},
	{"enter", "while goat works: queue"},
	{"ctrl-v", "attach the clipboard image"},
	{"ctrl-g", "subagents (/agents)"},
	{"/output", "full tool output"},
}

// RenderShortcuts lays the shortcuts out in as many columns as fit in width.
func RenderShortcuts(width int) []string {
	keyWidth, cell := 0, 0
	for _, s := range promptShortcuts {
		keyWidth = max(keyWidth, style.VisibleWidth(s.keys))
	}
	for _, s := range promptShortcuts {
		cell = max(cell, keyWidth+2+style.VisibleWidth(s.action))
	}
	columns := max(1, (width-3)/(cell+3))
	rows := (len(promptShortcuts) + columns - 1) / columns
	lines := make([]string, rows)
	for i, s := range promptShortcuts {
		row, column := i%rows, i/rows
		entry := style.Muted.Render(style.PadRight(s.keys, keyWidth)) + "  " + style.Subtle.Render(s.action)
		if column < columns-1 && i+rows < len(promptShortcuts) {
			entry = style.PadRight(entry, cell+3)
		}
		lines[row] += entry
	}
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return lines
}

// promptPrefix is what the interactive prompt line starts with.
func promptPrefix() string {
	return style.Prompt.Render(style.Glyphs().Prompt) + " "
}

// RenderPromptFrame draws the rule, the empty prompt line, a second rule and the
// footer, then moves the cursor back up to the end of the prompt prefix. The footer
// is printed first and the cursor moved afterwards so it works at the bottom of the
// screen, where printing scrolls.
func RenderPromptFrame(footer string, width int) string {
	col := style.VisibleWidth(promptPrefix()) + 1
	return renderRule(width-1) + "\n" + promptPrefix() + "\n" + renderRule(width-1) + "\n" + footer +
		fmt.Sprintf("\x1b[2A\x1b[%dG", col)
}

// inputRows is how many terminal rows prefix and the typed text took up.
func inputRows(prefixWidth int, text string, width int) int {
	if width < 1 {
		width = 1
	}
	cells := prefixWidth + echoedWidth(text)
	rows := (cells + width - 1) / width
	if rows < 1 {
		rows = 1
	}
	return rows
}

// echoedWidth is how many cells the terminal used to echo text as it was typed. A
// control character such as the ESC an arrow key sends echoes as "^[", two cells.
func echoedWidth(text string) int {
	cells := 0
	for _, r := range text {
		if r != '\t' && unicode.IsControl(r) {
			cells += 2
		} else {
			cells++
		}
	}
	return cells
}

// RenderPromptCleanup moves the cursor from just below the echoed input back up to the
// rule above the prompt line and clears everything from there down: the rule, the
// input, and the rule and footer under it.
func RenderPromptCleanup(text string, width int) string {
	rows := inputRows(style.VisibleWidth(promptPrefix()), text, width)
	return fmt.Sprintf("\x1b[%dA\r\x1b[J", rows+1)
}

// RenderUserMessage is the submitted prompt as it stays in the transcript. Control
// characters (an arrow key typed at the prompt sends ESC sequences) are made visible
// so re-showing the line cannot move the cursor.
func RenderUserMessage(text string, width int) string {
	text = textfmt.EscapeControls(text)
	if !style.Enabled() {
		return style.Glyphs().Prompt + " " + text
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		prefix := "  "
		if i == 0 {
			prefix = style.Glyphs().Prompt + " "
		}
		// The highlighted pad space is dropped when the line already ends exactly at
		// the right edge, where it would wrap onto a row of its own.
		pad := " "
		if width > 0 && (style.VisibleWidth(prefix)+style.VisibleWidth(line))%width == 0 {
			pad = ""
		}
		lines[i] = style.UserMarker.Render(prefix) + style.UserMessage.Render(line+pad)
	}
	return strings.Join(lines, "\n")
}

// RenderWorked is the summary under a finished turn; details, such as its cost, follow
// the time.
func RenderWorked(elapsed time.Duration, details ...string) string {
	line := "✻ Worked for " + textfmt.Elapsed(elapsed.Truncate(time.Second))
	for _, detail := range details {
		if detail != "" {
			line += " " + style.Glyphs().Dot + " " + detail
		}
	}
	return style.Subtle.Render(line)
}

// RenderKeyValues aligns rows of key and value; keys are dim.
func RenderKeyValues(rows [][2]string) string {
	width := 0
	for _, row := range rows {
		if w := style.VisibleWidth(row[0]); w > width {
			width = w
		}
	}
	lines := make([]string, len(rows))
	for i, row := range rows {
		key := style.PadRight(style.Muted.Render(row[0]), width) + " "
		if !style.Enabled() {
			lines[i] = key + row[1]
			continue
		}
		// Long values wrap under themselves rather than under the keys.
		lines[i] = style.Wrap(row[1], TerminalWidth()-1, key, strings.Repeat(" ", width+1))
	}
	return strings.Join(lines, "\n")
}

// renderShellHint replaces the footer while a "!" line is typed.
func renderShellHint(width int) string {
	return style.Muted.Render(style.TruncateToWidth("  ! runs this in the workspace shell "+style.Glyphs().Dot+" its output goes to goat with your next message", width-1))
}
