package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

func init() {
	ui.LiveFooterParts = func(parts []string) []string { return withAgentsPart(parts, agentsFooterPart()) }
}

// agentsFooterPart is the footer's subagents badge, such as "2 agents running · 1 needs
// approval (/agents)", or "" when none runs. It only counts, so it is cheap enough for
// every redraw of the frame under the spinner.
func agentsFooterPart() string {
	return runningAgents.Load().footerPart()
}

func (h *agentHost) footerPart() string {
	if h == nil {
		return ""
	}
	running, waiting, _ := h.m.Counts()
	if running == 0 {
		return ""
	}
	text := textfmt.Plural(running, "agent") + " running"
	if waiting > 0 {
		text += " " + style.Glyphs().Dot + fmt.Sprintf(" %d needs approval", waiting)
	}
	return text + " (/agents)"
}

// withAgentsPart puts the subagents badge in the footer parts, after the model and the
// modes, where it is not the first thing left out on a narrow terminal. A badge the
// parts already have is replaced.
func withAgentsPart(parts []string, part string) []string {
	kept := make([]string, 0, len(parts)+1)
	for _, p := range parts {
		if !strings.HasSuffix(p, "(/agents)") {
			kept = append(kept, p)
		}
	}
	if part == "" {
		return kept
	}
	at := min(2, len(kept))
	for at < len(kept) && (kept[at] == "plan mode" || kept[at] == "code mode") {
		at++
	}
	return slices.Insert(kept, at, part)
}

// promptEvents wakes the idle prompt when an agent changes. The prompt gives way when
// an agent finished or, with nothing typed, when one asks to run a command; otherwise
// it only redraws the footer.
func (h *agentHost) promptEvents(footer func() string) *ui.PromptEvents {
	if h == nil {
		return nil
	}
	return &ui.PromptEvents{
		Changed: h.m.Changed(),
		Pending: h.m.Broker.Pending(),
		Interrupt: func(empty bool) bool {
			return h.m.NoticeCount() > 0 || (empty && h.m.Broker.Len() > 0)
		},
		Footer: footer,
	}
}

// agentStateGlyph marks an agent's state: ▶ running, ◌ needs approval, · idle,
// ✗ failed, ■ stopped; ASCII in plain output.
func agentStateGlyph(state subagent.State) string {
	glyphs := map[subagent.State][2]string{
		subagent.Running:         {"▶", ">"},
		subagent.WaitingApproval: {"◌", "o"},
		subagent.Idle:            {"·", "-"},
		subagent.Failed:          {"✗", "x"},
		subagent.Stopped:         {"■", "#"},
	}
	g, ok := glyphs[state]
	if !ok {
		return "?"
	}
	if style.Enabled() {
		return g[0]
	}
	return g[1]
}

// agentElapsed is how long an agent has existed, up to its last change once it is
// done.
func agentElapsed(info subagent.Info, now time.Time) time.Duration {
	end := now
	if !info.State.Busy() {
		end = info.Updated
	}
	return max(end.Sub(info.Started), 0)
}

// agentDetail is what an agent is doing, or else the start of its report or error.
func agentDetail(info subagent.Info, width int) string {
	detail := info.Activity
	switch {
	case info.State.Busy() && detail == "":
		detail = "working"
	case info.State.Busy():
	case info.Err != "":
		detail = info.Err
	default:
		detail = info.ReportHead
	}
	return textfmt.Truncate(textfmt.EscapeControls(textfmt.OneLine(detail)), width)
}

// agentStateText names a state for listings.
func agentStateText(info subagent.Info) string {
	text := info.State.String()
	if info.State == subagent.WaitingApproval {
		text = "needs approval"
	}
	if info.Evicted {
		text += ", dismissed"
	}
	return text
}

// agentGroup is the picker heading an agent is listed under.
func agentGroup(info subagent.Info) string {
	switch {
	case info.State == subagent.WaitingApproval:
		return "Needs approval"
	case info.State == subagent.Running:
		return "Running"
	}
	return "Finished"
}

// agentPickerOptions are the rows of the /agents picker: main first, then the agents
// grouped as running, needing approval and finished. ids holds each row's agent id,
// "" for main.
func agentPickerOptions(infos []subagent.Info, now time.Time) (options []ui.Option, ids []string) {
	options = append(options, ui.Option{Label: "main", Hint: "the main conversation", Current: true})
	ids = append(ids, "")
	dot := " " + style.Glyphs().Dot + " "
	for _, group := range []string{"Running", "Needs approval", "Finished"} {
		for _, info := range infos {
			if agentGroup(info) != group {
				continue
			}
			hint := agentStateGlyph(info.State) + " " + agentStateText(info) + dot + textfmt.Elapsed(agentElapsed(info, now))
			if detail := agentDetail(info, 60); detail != "" {
				hint += dot + detail
			}
			options = append(options, ui.Option{Label: info.ID + "  " + textfmt.EscapeControls(textfmt.OneLine(info.Label)), Hint: hint, Group: group})
			ids = append(ids, info.ID)
		}
	}
	return options, ids
}

// renderAgentsTable lists the agents in plain text: id, state, time, label and what
// each is doing or reported.
func renderAgentsTable(infos []subagent.Info, now time.Time) string {
	if len(infos) == 0 {
		return "No subagents yet; the model starts them with spawn_agent."
	}
	rows := make([][]string, 0, len(infos))
	for _, info := range infos {
		rows = append(rows, []string{info.ID, agentStateGlyph(info.State) + " " + agentStateText(info), textfmt.Elapsed(agentElapsed(info, now)), info.Mode, textfmt.EscapeControls(textfmt.OneLine(info.Label)), agentDetail(info, 60)})
	}
	widths := make([]int, 5)
	for _, row := range rows {
		for i := range widths {
			widths[i] = max(widths[i], style.VisibleWidth(row[i]))
		}
	}
	var b strings.Builder
	b.WriteString("Subagents:")
	for _, row := range rows {
		for i := range widths {
			row[i] = style.PadRight(row[i], widths[i])
		}
		b.WriteString("\n  " + strings.TrimRight(strings.Join(row, "  "), " "))
	}
	return b.String()
}

// commandAgents is /agents: the picker, or with arguments attach, log, stop and
// dismiss.
func commandAgents(ctx context.Context, c *config, args []string) error {
	h := c.agents
	if h == nil {
		return errors.New("subagents are not available here")
	}
	if len(args) == 0 {
		infos := h.m.List()
		if len(infos) == 0 {
			fmt.Println(ui.FormatNotice("No subagents yet; the model starts them with spawn_agent."))
			return nil
		}
		options, ids := agentPickerOptions(infos, time.Now())
		chosen, err := ui.Select(ctx, c.keys(), "Subagents", options)
		switch {
		case errors.Is(err, ui.ErrSelectorUnavailable):
			fmt.Println(renderAgentsTable(infos, time.Now()))
			fmt.Println("/agents <id> shows an agent's work and sends it messages; /agents log <id> shows its whole transcript.")
			return nil
		case err != nil:
			return err
		case chosen <= 0:
			return nil
		}
		return h.attachOrLog(ctx, c, ids[chosen])
	}
	switch strings.ToLower(args[0]) {
	case "log":
		if len(args) != 2 {
			return errors.New("use /agents log <id>")
		}
		text, err := h.logText(args[1])
		if err != nil {
			return err
		}
		return ui.ShowLong(ctx, c.keys(), text)
	case "stop":
		if len(args) != 2 {
			return errors.New("use /agents stop <id> or /agents stop all")
		}
		return h.stopFromUser(args[1])
	case "dismiss":
		if len(args) != 2 {
			return errors.New("use /agents dismiss <id> or /agents dismiss finished")
		}
		return h.dismissFromUser(args[1])
	}
	if len(args) > 1 {
		return errors.New("use /agents, /agents <id>, /agents log <id>, /agents stop <id|all> or /agents dismiss <id|finished>")
	}
	return h.attachOrLog(ctx, c, args[0])
}

// attachOrLog attaches to a live agent, and shows the transcript of a dismissed one.
func (h *agentHost) attachOrLog(ctx context.Context, c *config, id string) error {
	a, err := h.m.Get(id)
	if err == nil {
		return h.attach(ctx, c, a)
	}
	if _, ok := h.info(id); ok {
		text, err := h.logText(id)
		if err != nil {
			return err
		}
		return ui.ShowLong(ctx, c.keys(), text)
	}
	return err
}

// info finds an agent, live or dismissed.
func (h *agentHost) info(id string) (subagent.Info, bool) {
	for _, info := range h.m.List() {
		if info.ID == id {
			return info, true
		}
	}
	return subagent.Info{}, false
}

func (h *agentHost) stopFromUser(target string) error {
	if strings.EqualFold(target, "all") {
		var stopped []string
		for _, info := range h.m.List() {
			// An idle agent with messages waiting for a slot starts once one frees, so
			// it is stopped too.
			if info.Evicted || !info.State.Busy() && info.Inbox == 0 {
				continue
			}
			if err := h.m.Stop(info.ID); err == nil {
				stopped = append(stopped, info.ID)
			}
		}
		if len(stopped) == 0 {
			fmt.Println(ui.FormatNotice("No subagent is running."))
			return nil
		}
		fmt.Println(ui.FormatSuccess("Stopped " + strings.Join(stopped, ", ") + "."))
		return nil
	}
	if err := h.m.Stop(target); err != nil {
		return err
	}
	fmt.Println(ui.FormatSuccess("Stopped " + target + "; /agents " + target + " can still send it a message."))
	return nil
}

func (h *agentHost) dismissFromUser(target string) error {
	if strings.EqualFold(target, "finished") {
		ids := h.m.DismissFinished()
		if len(ids) == 0 {
			fmt.Println(ui.FormatNotice("No finished subagent to dismiss."))
			return nil
		}
		fmt.Println(ui.FormatSuccess("Dismissed " + strings.Join(ids, ", ") + "; /agents log <id> still shows their transcripts."))
		return nil
	}
	if err := h.m.Dismiss(target); err != nil {
		if errors.Is(err, subagent.ErrBusy) {
			return fmt.Errorf("%s is running, or has messages or a report not yet delivered; stop it or wait first", target)
		}
		return err
	}
	fmt.Println(ui.FormatSuccess("Dismissed " + target + "; /agents log " + target + " still shows its transcript."))
	return nil
}

// logText is an agent's whole transcript, from history, so it works for dismissed
// agents too.
func (h *agentHost) logText(id string) (string, error) {
	info, ok := h.info(id)
	if !ok {
		_, err := h.m.Get(id)
		return "", err
	}
	entries, err := history.Load()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(agentDivider(info, "transcript"))
	b.WriteString("\n")
	shown := 0
	for _, entry := range entries {
		if entry.ConversationID != info.ConvID {
			continue
		}
		if text := renderAgentLogEntry(entry); text != "" {
			b.WriteString(text)
			shown++
		}
	}
	if shown == 0 {
		b.WriteString("(nothing recorded yet)\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// renderAgentLogEntry draws one history entry of an agent's transcript.
func renderAgentLogEntry(entry history.Entry) string {
	call := provider.ToolCall{Name: entry.ToolName, Arguments: entry.Arguments}
	switch entry.Type {
	case "user":
		return renderAgentEvent(subagent.Event{Kind: subagent.EventUser, Text: textfmt.EscapeControls(strings.TrimSpace(entry.Content))})
	case "assistant":
		if strings.TrimSpace(entry.Content) == "" {
			return ""
		}
		return renderAgentEvent(subagent.Event{Kind: subagent.EventText, Text: textfmt.EscapeControls(entry.Content)})
	case "tool_call":
		return textfmt.Indent(ui.RenderToolHeader(call, ui.ToolRenderWidth()-len(ui.NestedIndent)), ui.NestedIndent) + "\n"
	case "tool_output":
		var err error
		if entry.Status != "" && entry.Status != "ok" {
			err = errors.New(entry.Status)
		}
		return textfmt.Indent(ui.RenderToolResult(call, textfmt.EscapeControls(entry.Content), err, 0, ui.ToolRenderWidth()-len(ui.NestedIndent)), ui.NestedIndent) + "\n"
	case "error":
		return textfmt.Indent(ui.FormatError(textfmt.EscapeControls(entry.Content)), ui.NestedIndent) + "\n"
	}
	return ""
}

// agentCompletions offers the agents' ids and the subcommands after "/agents ".
func agentCompletions(c *config, add func(value, description string)) {
	if c.agents != nil {
		for _, info := range c.agents.m.List() {
			add(info.ID, agentStateText(info)+" "+style.Glyphs().Dot+" "+textfmt.EscapeControls(textfmt.OneLine(info.Label)))
		}
	}
	add("log", "an agent's whole transcript")
	add("stop", "stop an agent, or all")
	add("dismiss", "forget a finished agent, or all finished")
}
