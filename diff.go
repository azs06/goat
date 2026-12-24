package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/azs06/goat/internal/gitinfo"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

// commandDiff shows the uncommitted changes: a summary, then the diff, through the
// pager when it is long. /diff staged shows what is staged instead.
func commandDiff(ctx context.Context, c *config, args []string) error {
	state, ok := gitinfo.Read()
	if !ok {
		return errors.New("the workspace is not a git repository")
	}
	if len(state.Changed) == 0 {
		fmt.Println(ui.FormatNotice("No uncommitted changes on " + state.Branch + "."))
		return nil
	}
	diff := gitinfo.Diff(len(args) > 0 && (args[0] == "staged" || args[0] == "--staged" || args[0] == "cached"))

	var b strings.Builder
	b.WriteString(style.Strong.Render(fmt.Sprintf("%s · %s", state.Branch, textfmt.Plural(len(state.Changed), "changed file"))) + "\n")
	for _, line := range state.Changed {
		b.WriteString("  " + style.Muted.Render(textfmt.EscapeControls(line)) + "\n")
	}
	if strings.TrimSpace(diff) != "" {
		b.WriteString("\n")
		for _, line := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
			b.WriteString(ui.RenderDiffLine(textfmt.EscapeControls(line)) + "\n")
		}
	}
	return ui.ShowLong(ctx, c.keys(), strings.TrimRight(b.String(), "\n"))
}
