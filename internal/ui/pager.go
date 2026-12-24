package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/terminal"
	"github.com/azs06/goat/internal/textfmt"
)

// ShowLong prints text. When it is taller than the terminal it is paged like more:
// a screenful, then Space for the next one, Enter for one more line, G for the rest or q
// to stop. Earlier pages stay in the scrollback. Keys are read through goat's own
// reader, so no other program competes with it for the terminal; nil keys, or plain
// output, print it all.
func ShowLong(ctx context.Context, keys *LineReader, text string) error {
	lines := strings.Split(text, "\n")
	rows := terminalRows()
	if keys == nil || !style.Enabled() || len(lines) <= rows-2 {
		fmt.Println(text)
		return nil
	}
	resume := SuspendInputGuard()
	defer resume()
	restore, err := terminal.EnterCbreak()
	if err != nil {
		fmt.Println(text)
		return nil
	}
	defer restore()

	width := TerminalWidth()
	// heightOf is how many rows a line takes once the terminal wraps it.
	heightOf := func(line string) int { return max(1, (style.VisibleWidth(line)+width-1)/width) }
	shown := 0
	budget := rows - 2
	for shown < len(lines) {
		for used := 0; shown < len(lines) && (used == 0 || used+heightOf(lines[shown]) <= budget); shown++ {
			fmt.Println(lines[shown])
			used += heightOf(lines[shown])
		}
		if shown == len(lines) {
			break
		}
		fmt.Print(style.Subtle.Render(fmt.Sprintf("-- %d%% %s space next page %s enter next line %s G all %s q stop --", shown*100/len(lines), style.Glyphs().Dot, style.Glyphs().Dot, style.Glyphs().Dot, style.Glyphs().Dot)))
		key, err := keys.readKey(ctx)
		fmt.Print("\r\x1b[2K")
		switch {
		case err != nil, key == "q", key == "Q", key == "\x1b", key == "\x03":
			fmt.Println(style.Muted.Render(fmt.Sprintf("%s %s not shown", style.Glyphs().Ellipsis, textfmt.Plural(len(lines)-shown, "line"))))
			return nil
		case key == "\r", key == "\n", key == "j", key == "\x1b[B", key == "\x1bOB":
			budget = 1
		case key == "G":
			budget = len(lines) * width
		default:
			budget = rows - 2
		}
	}
	return nil
}
