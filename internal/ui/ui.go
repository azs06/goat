// Package ui is goat's terminal interface: the prompt and its editor, the spinner with
// the queue of what is typed under it, pickers and approval questions, and how tool calls
// and messages are drawn. Without a color terminal it prints plain text, never an escape
// sequence. The style engine under it is internal/style.
package ui

import (
	"fmt"
	"os"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/terminal"
)

// terminalRows is the terminal's height, or 24 when it is unknown.
func terminalRows() int {
	if rows := terminal.Rows(); rows > 0 {
		return rows
	}
	return 24
}

// TerminalWidth is the width of the terminal stdout writes to, clamped to a sensible
// range, or 80 when it cannot be determined.
func TerminalWidth() int {
	width := terminal.Columns()
	if width <= 0 {
		return 80
	}
	if width < 20 {
		return 20
	}
	return width
}

// StderrColor reports whether warnings written to stderr may be styled: color is on and
// stderr is a terminal too (or color is forced), so a redirected stderr log stays plain.
func StderrColor() bool {
	if !style.Enabled() {
		return false
	}
	if os.Getenv("GOAT_FORCE_COLOR") != "" {
		return true
	}
	info, err := os.Stderr.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// Warnf writes a warning to stderr. A spinner on the terminal is cleared first and
// redrawn afterwards, so the warning never ends up glued to the spinner line.
func Warnf(format string, args ...any) {
	resume := PauseSpinner()
	defer resume()
	// Errors in warnings, such as a failed model listing, may quote a base URL whose
	// path holds a token.
	message := provider.HideEndpointPaths(fmt.Sprintf(format, args...))
	if StderrColor() {
		fmt.Fprintln(os.Stderr, style.Warning.Render(style.Glyphs().Warn+" "+message))
		return
	}
	fmt.Fprintln(os.Stderr, "[warn] "+message)
}

// Status and notice lines share one look: a styled glyph and a message.

// FormatWarning is a line about something that may surprise the user.
func FormatWarning(message string) string {
	g := style.Glyphs()
	if !style.Enabled() {
		return "[warn] " + message
	}
	return style.Warning.Render(g.Warn + " " + message)
}

// FormatError is the line for an error that ended a command or a turn.
func FormatError(message string) string {
	message = provider.HideEndpointPaths(message)
	g := style.Glyphs()
	if !style.Enabled() {
		return "Error: " + message
	}
	return style.Error.Render(g.Fail + " " + message)
}

// FormatNotice is a line about what goat is doing, dimmed.
func FormatNotice(message string) string {
	if !style.Enabled() {
		return message
	}
	return style.Muted.Render(style.Glyphs().Dot + " " + message)
}

// FormatSuccess is the line for something that worked.
func FormatSuccess(message string) string {
	if !style.Enabled() {
		return message
	}
	return style.Success.Render(style.Glyphs().OK) + " " + message
}
