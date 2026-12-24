package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/subagent"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

// showEvents prints the events after cursor of the turn done is for, indented, and
// names the agent's activity on the spinner.
func (h *agentHost) showEvents(a *subagent.Agent, ring *subagent.EventRing, cursor *uint64, done <-chan struct{}) {
	if ring == nil {
		return
	}
	events := turnEvents(a, ring, *cursor, done)
	if len(events) > 0 {
		*cursor = events[len(events)-1].Seq
		var b strings.Builder
		for _, e := range events {
			b.WriteString(renderAgentEvent(e))
		}
		showAgentActivity(b.String())
	}
	activity := a.Info().Activity
	if activity == "" {
		activity = "working"
	}
	ui.RelabelSpinner(a.ID + " " + style.Glyphs().Dot + " " + activity)
}

// turnEvents returns the agent's events after cursor that belong to the turn done is
// for. Read before done is checked, the events of a turn that ends meanwhile are cut
// where it ended: a user's message may already have started the next one.
func turnEvents(a *subagent.Agent, ring *subagent.EventRing, cursor uint64, done <-chan struct{}) []subagent.Event {
	events := ring.Since(cursor)
	select {
	case <-done:
		end := a.LastResult().EndSeq
		for i, e := range events {
			if e.Seq > end {
				return events[:i]
			}
		}
	default:
	}
	return events
}

// showAgentActivity prints text where tool calls are shown, above the spinner.
func showAgentActivity(text string) {
	if ui.ActivityOut != os.Stdout {
		fmt.Fprint(ui.ActivityOut, text)
		return
	}
	ui.PrintAboveSpinner(text)
}

// renderAgentEvent draws one event of a subagent's turn, indented under the tool call
// that runs it. Event text is already free of control characters.
func renderAgentEvent(e subagent.Event) string {
	return renderAgentEventAs(e, "")
}

// renderAgentEventAs is renderAgentEvent with every line labeled with id, for agents
// that run side by side under one response's tool calls; "" labels nothing.
func renderAgentEventAs(e subagent.Event, id string) string {
	indent := ui.NestedIndent
	if id != "" {
		indent += id + " "
	}
	width := ui.ToolRenderWidth() - len(indent)
	call := provider.ToolCall{Name: e.Tool, Arguments: e.Args}
	switch e.Kind {
	case subagent.EventText:
		return textfmt.Indent(strings.TrimRight(e.Text, "\n"), indent) + "\n"
	case subagent.EventToolStart:
		return textfmt.Indent(ui.RenderToolHeader(call, width), indent) + "\n"
	case subagent.EventToolResult:
		var err error
		if e.Err != "" {
			err = errors.New(e.Err)
		}
		first, _, _ := strings.Cut(ui.RenderToolResult(call, e.Output, err, e.Elapsed, width), "\n")
		return indent + first + "\n"
	case subagent.EventUser:
		return textfmt.Indent(style.Glyphs().Prompt+" "+e.Text, indent) + "\n"
	case subagent.EventNotice:
		return textfmt.Indent(ui.FormatNotice(e.Text), indent) + "\n"
	}
	return ""
}

// ringSink keeps a subagent's turn in its event ring, and never touches the terminal.
// Streamed text becomes one event per response; the last response's text is the
// agent's report.
type ringSink struct {
	a *subagent.Agent

	mu   sync.Mutex
	buf  strings.Builder
	last string
}

func (s *ringSink) append(e subagent.Event) {
	if ring := s.a.Ring(); ring != nil {
		ring.Append(e)
	}
}

func (s *ringSink) Text(text string) {
	s.mu.Lock()
	first := s.buf.Len() == 0
	s.buf.WriteString(strings.ReplaceAll(text, "\r", ""))
	s.mu.Unlock()
	if first {
		s.a.SetActivity("Writing")
	}
}

// EndText ends one streamed response, whether or not any text came.
func (s *ringSink) EndText() {
	s.mu.Lock()
	text := s.buf.String()
	s.buf.Reset()
	s.last = text
	s.mu.Unlock()
	if strings.TrimSpace(text) != "" {
		s.append(subagent.Event{Kind: subagent.EventText, Text: textfmt.EscapeControls(text)})
	}
}

func (s *ringSink) ToolStart(c provider.ToolCall) {
	s.append(subagent.Event{Kind: subagent.EventToolStart, Tool: c.Name, Args: textfmt.EscapeControls(c.Arguments)})
	s.a.SetActivity(ui.ToolDisplayName(c.Name))
}

func (s *ringSink) ToolResult(c provider.ToolCall, out string, err error, elapsed time.Duration) {
	e := subagent.Event{Kind: subagent.EventToolResult, Tool: c.Name, Args: textfmt.EscapeControls(c.Arguments), Output: textfmt.EscapeControls(out), Elapsed: elapsed}
	if err != nil {
		e.Err = textfmt.EscapeControls(err.Error())
	}
	s.append(e)
}

func (s *ringSink) User(text string) {
	s.append(subagent.Event{Kind: subagent.EventUser, Text: textfmt.EscapeControls(text)})
}

func (s *ringSink) Notice(text string) {
	s.append(subagent.Event{Kind: subagent.EventNotice, Text: textfmt.EscapeControls(text)})
}

// Status("") clears the activity.
func (s *ringSink) Status(label string) {
	s.a.SetActivity(label)
}

// report is the text of the turn's last response.
func (s *ringSink) report() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.last)
}
