package main

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

func commandHelp(ctx context.Context, c *config, args []string) error {
	width := ui.TerminalWidth()
	paragraph := func(text string) string {
		if !style.Enabled() {
			return text
		}
		return style.Wrap(style.Muted.Render(text), width-1, "", "")
	}
	fmt.Println(paragraph("Type a request and press Enter; anything that is not a command goes to the agent. Start a line with ! to run it in the shell instead, such as !git status; its output goes to the agent with your next message. Ctrl-C interrupts a turn. While a turn runs you can keep typing: text steers it, /agents, ctrl-g, /help, /ps, /tools, /output, /status, /history, /diff and /plan run at its next pause, and other commands wait for it to end."))
	fmt.Println()
	fmt.Println(renderHelpTable())
	if style.Enabled() {
		fmt.Println(style.Strong.Render("Keys"))
		fmt.Println(strings.Join(ui.RenderShortcuts(width), "\n"))
	}
	fmt.Println()
	fmt.Println(paragraph("help, exit, quit, status, compact, undo, tools, history, resume and reset also work without the slash when typed alone."))
	return nil
}

func commandTools(ctx context.Context, c *config, args []string) error {
	fmt.Println(style.Strong.Render(fmt.Sprintf("Available tools (%d)", len(tools.CodeModeSpecs)+len(tools.AgentSpecs))))
	fmt.Println()
	fmt.Println(renderToolList())
	return nil
}

// helpGroups orders the commands /help lists under each heading. Commands missing
// here are listed under "Other".
var helpGroups = []struct {
	title string
	names []string
}{
	{"Conversation", []string{"clear", "resume", "retry", "compact", "paste", "copy", "export"}},
	{"Session", []string{"agents"}},
	{"Model", []string{"model", "effort", "status"}},
	{"Workspace", []string{"plan", "codemode", "diff", "output", "undo", "ps", "approve", "verify", "tools"}},
	{"goat", []string{"theme", "history", "help", "exit"}},
}

// renderHelpTable lists the commands in two aligned columns, under the headings of
// helpGroups.
func renderHelpTable() string {
	usageWidth := 0
	for _, cmd := range ui.Commands {
		usageWidth = max(usageWidth, style.VisibleWidth(cmd.Usage))
	}
	indent := strings.Repeat(" ", 2+usageWidth+2)
	row := func(cmd ui.Command) string {
		description := cmd.Description
		if len(cmd.Aliases) > 0 {
			aliases := make([]string, len(cmd.Aliases))
			for i, alias := range cmd.Aliases {
				aliases[i] = "/" + alias
			}
			description += " (also " + strings.Join(aliases, ", ") + ")"
		}
		lead := "  " + style.PadRight(style.Accent.Render(cmd.Usage), usageWidth) + "  "
		if !style.Enabled() {
			return lead + description
		}
		return style.Wrap(style.Muted.Render(description), ui.TerminalWidth()-1, lead, indent)
	}

	var lines []string
	listed := map[string]bool{}
	for _, group := range helpGroups {
		var rows []string
		for _, name := range group.names {
			if cmd, ok := ui.Commands[name]; ok {
				rows = append(rows, row(cmd))
				listed[name] = true
			}
		}
		if len(rows) > 0 {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, style.Strong.Render(group.title))
			lines = append(lines, rows...)
		}
	}
	var others []string
	for name := range ui.Commands {
		if !listed[name] {
			others = append(others, name)
		}
	}
	sort.Strings(others)
	if len(others) > 0 {
		lines = append(lines, "", style.Strong.Render("Other"))
		for _, name := range others {
			lines = append(lines, row(ui.Commands[name]))
		}
	}
	return strings.Join(lines, "\n")
}

// renderToolList lists the tools the model can call, grouped by what plan mode does
// with them. Each tool gets its name and required arguments, then the first sentence of
// the description it is offered to the model with, on its own line so it has the full
// width.
func renderToolList() string {
	g := style.Glyphs()
	row := func(spec provider.ToolSpec) string {
		label := style.Accent.Render(spec.Name)
		if required := tools.RequiredArguments(spec); len(required) > 0 {
			label += " " + style.Subtle.Render("("+strings.Join(required, ", ")+")")
		}
		summary := textfmt.FirstSentence(spec.Description)
		if !style.Enabled() {
			return "  " + label + "\n    " + summary
		}
		return "  " + label + "\n" + style.Wrap(style.Muted.Render(summary), ui.TerminalWidth()-1, "    ", "    ")
	}

	groups := []struct {
		title, hint string
		policy      tools.PlanModePolicy
	}{
		{"Read-only", "plan mode allows these", tools.PlanModeAllowed},
		{"File changes", "plan mode runs these only as previews", tools.PlanModePreview},
		{"Shell", "blocked in plan mode", tools.PlanModeBlocked},
		{"Code mode", "runs only in code mode; plan mode checks each call it makes", tools.PlanModePerCall},
		{"Subagents", "plan mode applies to every call they make", tools.PlanModeDelegated},
	}
	var lines []string
	for _, group := range groups {
		var rows []string
		for _, spec := range slices.Concat(tools.CodeModeSpecs, tools.AgentSpecs) {
			if tools.PlanModePolicyFor(spec.Name) == group.policy {
				rows = append(rows, row(spec))
			}
		}
		if len(rows) == 0 {
			continue
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, style.Strong.Render(group.title)+" "+style.Subtle.Render(g.Dot+" "+group.hint))
		lines = append(lines, rows...)
	}
	return strings.Join(lines, "\n")
}
