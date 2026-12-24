package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/azs06/goat/internal/codemode"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/workspace"
)

// Tool calls render as Claude Code style blocks: a bulleted header naming the tool and
// its main argument, then the result hanging under a "⎿" connector. Everything here
// only formats text for the terminal; what the model sees is never styled.

const (
	toolResultPreviewLines = 5
	toolDiffPreviewLines   = 20
)

// ToolDisplayName is the friendly name shown for a tool, falling back to its raw name.
func ToolDisplayName(name string) string {
	switch name {
	case "read_file":
		return "Read"
	case "write_file":
		return "Write"
	case "edit_file", "edit_json_file":
		return "Update"
	case "run_bash":
		return "Bash"
	case "grep_files":
		return "Grep"
	case "find_files":
		return "Find"
	case "read_dir":
		return "List"
	case "tree_dir":
		return "Tree"
	case "copy_file", "copy_dir":
		return "Copy"
	case "move_file", "move_dir":
		return "Move"
	case "delete_file", "delete_dir":
		return "Delete"
	case "undo_last_change":
		return "Undo"
	case tools.RunCode:
		return "Code"
	case tools.ViewImage:
		return "View"
	case "read_output":
		return "Output"
	case tools.Skill:
		return "Skill"
	case VerifyToolName:
		return "Verify"
	case tools.RunTUI:
		return "Terminal"
	default:
		return name
	}
}

// VerifyToolName is the name the verify run is shown and recorded under, like a tool's.
const VerifyToolName = "verify"

// ToolTitle names a tool call in a list of them, such as "Bash(go test ./...)".
func ToolTitle(name, rawArgs string) string {
	summary, _ := ToolArgSummary(name, rawArgs)
	return ToolDisplayName(name) + "(" + style.TruncateToWidth(summary, 80) + ")"
}

// ToolArgSummary returns a one-line summary of a call's main arguments and its notable
// flags. Unknown tools and malformed arguments fall back to the compacted raw arguments.
func ToolArgSummary(name, rawArgs string) (string, []string) {
	var args map[string]any
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || args == nil {
		return textfmt.OneLine(rawArgs), nil
	}
	str := func(key string) string {
		value, _ := args[key].(string)
		return value
	}
	var flags []string
	flag := func(key string) {
		if value, _ := args[key].(bool); value {
			flags = append(flags, strings.ReplaceAll(key, "_", " "))
		}
	}
	limit := func() {
		if value, ok := args["limit"].(float64); ok && value > 0 {
			flags = append(flags, "limit "+strconv.FormatFloat(value, 'f', -1, 64))
		}
	}

	var summary string
	switch name {
	case "read_file", "read_output":
		summary = str("path")
		if name == "read_output" {
			number, _ := args["output"].(float64)
			summary = strconv.FormatFloat(number, 'f', -1, 64)
		}
		offset, _ := args["offset"].(float64)
		count, _ := args["limit"].(float64)
		switch {
		case offset > 0 && count > 0:
			flags = append(flags, fmt.Sprintf("lines %.0f-%.0f", offset, offset+count-1))
		case offset > 0:
			flags = append(flags, fmt.Sprintf("from line %.0f", offset))
		case count > 0:
			flags = append(flags, fmt.Sprintf("first %.0f lines", count))
		}
	case tools.ViewImage:
		summary = str("path")
	case "read_dir", "delete_file", "delete_dir":
		summary = str("path")
	case "tree_dir":
		summary = str("path")
		limit()
	case "write_file":
		summary = str("path")
	case "edit_file":
		summary = str("path")
		flag("replace_all")
	case "edit_json_file":
		summary = str("path")
		if jsonPath := str("json_path"); jsonPath != "" {
			flags = append(flags, strings.TrimSpace(str("operation")+" "+jsonPath))
		}
	case "copy_file", "move_file", "copy_dir", "move_dir":
		summary = str("source_path") + " " + style.Glyphs().Arrow + " " + str("destination_path")
		flag("overwrite")
	case "undo_last_change":
	case tools.RunCode:
		var lines int
		summary, lines = codemode.Summary(str("code"))
		if lines > 1 {
			flags = append(flags, textfmt.Plural(lines, "line"))
		}
	case VerifyToolName:
		summary = str("command")
	case "run_bash":
		summary = str("command")
		if workdir := str("workdir"); workdir != "" && workdir != "." {
			flags = append(flags, "in "+workdir)
		}
		if timeout, _ := args["timeout"].(float64); timeout > 0 {
			flags = append(flags, fmt.Sprintf("timeout %.0fs", timeout))
		}
	case tools.RunTUI:
		summary = str("command")
		if workdir := str("workdir"); workdir != "" && workdir != "." {
			flags = append(flags, "in "+workdir)
		}
		if steps, _ := args["steps"].([]any); len(steps) > 0 {
			flags = append(flags, textfmt.Plural(len(steps), "step"))
		}
		cols, _ := args["cols"].(float64)
		rows, _ := args["rows"].(float64)
		if cols > 0 || rows > 0 {
			flags = append(flags, fmt.Sprintf("%.0fx%.0f", cmp.Or(cols, workspace.DefaultTUICols), cmp.Or(rows, workspace.DefaultTUIRows)))
		}
	case "find_files":
		summary = str("path")
		if pattern := str("pattern"); pattern != "" {
			summary = pattern + " in " + summary
		}
		flag("include_ignored")
		limit()
	case tools.Skill:
		summary = str("name")
		if file := str("file"); file != "" {
			summary += "/" + file
		}
	case "grep_files":
		summary = strconv.Quote(str("query")) + " in " + str("path")
		if glob := str("glob"); glob != "" {
			summary += "/" + glob
		}
		flag("regex")
		flag("case_sensitive")
		flag("include_ignored")
		limit()
	default:
		return textfmt.OneLine(rawArgs), nil
	}
	flag("preview")
	return textfmt.OneLine(summary), flags
}

// RenderToolHeader is the "● Name(summary)" line for a tool call, fitted to width.
func RenderToolHeader(call provider.ToolCall, width int) string {
	g := style.Glyphs()
	name := textfmt.EscapeControls(ToolDisplayName(call.Name))
	summary, flags := ToolArgSummary(call.Name, call.Arguments)
	summary = textfmt.EscapeControls(summary)
	flagText := ""
	if len(flags) > 0 {
		// Flags get at most half the width, so the main argument always has room.
		flagText = style.TruncateToWidth(textfmt.EscapeControls(strings.Join(flags, ", ")), width/2)
		if style.Enabled() {
			flagText = " " + g.Dot + " " + flagText
		} else {
			flagText = " [" + flagText + "]"
		}
	}

	fixed := len([]rune(g.Bullet)) + 1 + len([]rune(name)) + len([]rune(flagText))
	if summary != "" {
		fixed += 2
		summary = style.TruncateToWidth(summary, width-fixed)
	}

	line := style.Accent.Render(g.Bullet) + " " + style.Strong.Render(name)
	if summary != "" {
		line += style.Muted.Render("(") + summary + style.Muted.Render(")")
	}
	return line + style.Subtle.Render(flagText)
}

// RenderToolResult is the block shown under a tool header once the call finishes.
func RenderToolResult(call provider.ToolCall, output string, err error, elapsed time.Duration, width int) string {
	return RenderToolResultLimit(call, output, err, elapsed, width, 0)
}

// RenderToolResultLimit is RenderToolResult showing up to limit lines of the output;
// zero means the usual preview.
func RenderToolResultLimit(call provider.ToolCall, output string, err error, elapsed time.Duration, width, limit int) string {
	var first string
	var body []string
	var diff bool
	interrupted := errors.Is(err, context.Canceled)
	if interrupted {
		first = "Interrupted"
	} else if err != nil {
		message, rest, _ := strings.Cut(textfmt.EscapeControls(err.Error()), "\n")
		first = "Error: " + message
		if rest != "" {
			if _, bashBody, isBash := cutToolOutputHeader(rest, "Bash output for "); isBash {
				rest = bashBody
			}
			body = strings.Split(rest, "\n")
		}
	} else {
		first, body, diff = summarizeToolOutput(call, textfmt.EscapeControls(output))
	}

	suffix := ""
	if elapsed >= time.Second {
		// Plain output brackets the time so it cannot be read as the tool's own output.
		if style.Enabled() {
			suffix = fmt.Sprintf(" %s %.1fs", style.Glyphs().Dot, elapsed.Seconds())
		} else {
			suffix = fmt.Sprintf(" [%.1fs]", elapsed.Seconds())
		}
	}
	first = style.TruncateToWidth(first, width-style.VisibleWidth(toolResultLead())-style.VisibleWidth(suffix))
	switch {
	case interrupted:
		first = style.Warning.Render(first)
	case err != nil:
		first = style.Error.Render(first)
	}
	first += style.Subtle.Render(suffix)

	if limit <= 0 {
		limit = toolResultPreviewLines
		if diff {
			limit = toolDiffPreviewLines
		}
	}
	return layoutToolResult(first, body, limit, diff, width)
}

// toolResultLead and toolResultIndent prefix the first and following lines of a result.
func toolResultLead() string {
	if !style.Enabled() {
		return "  " + style.Glyphs().Result + " "
	}
	return "  " + style.Glyphs().Result + "  "
}

func toolResultIndent() string {
	if !style.Enabled() {
		return toolResultLead()
	}
	return strings.Repeat(" ", style.VisibleWidth(toolResultLead()))
}

// summarizeToolOutput turns a successful tool output into a short first line and the
// body lines worth showing under it; diff reports whether the body is a diff.
func summarizeToolOutput(call provider.ToolCall, output string) (string, []string, bool) {
	header, rest, _ := strings.Cut(output, "\n")

	if strings.HasPrefix(header, "Preview for ") {
		if call.Name == "edit_file" {
			if replacements, after, found := strings.Cut(rest, "\n"); found && strings.HasPrefix(replacements, "Replacements: ") {
				rest = after
			}
		}
		return "Preview, no changes made", strings.Split(rest, "\n"), true
	}

	switch call.Name {
	case tools.Skill:
		// "Skill <name>, from <source>. ..." then the instructions, or "File <file> of
		// skill <name>:" then the file. Like read_file, only the size is shown.
		if strings.HasPrefix(header, "Skill ") {
			return "Loaded " + textfmt.Plural(textfmt.CountLines(strings.TrimPrefix(rest, "\n")), "line"), nil, false
		}
		if strings.HasPrefix(header, "File ") {
			return "Read " + textfmt.Plural(textfmt.CountLines(rest), "line"), nil, false
		}
	case "read_file":
		if strings.HasPrefix(header, "File contents for ") {
			return "Read " + textfmt.Plural(textfmt.CountLines(rest), "line"), nil, false
		}
	case "read_dir", "tree_dir":
		if strings.HasPrefix(header, "Directory listing for ") || strings.HasPrefix(header, "Directory tree for ") {
			lines := strings.Split(rest, "\n")
			if rest == "(empty)" {
				return "Empty directory", nil, false
			}
			noun := "entry"
			if call.Name == "tree_dir" {
				noun = "line"
			}
			// A truncated tree ends with a "(truncated after N line(s))" note, which is
			// not itself a listed line.
			count := len(lines)
			if strings.HasPrefix(lines[count-1], "(truncated after ") {
				count--
			}
			return "Listed " + textfmt.Plural(count, noun), lines, false
		}
	case "run_bash":
		if strings.HasPrefix(header, "Bash output for ") {
			lines := strings.Split(rest, "\n")
			return lines[0], lines[1:], false
		}
	case VerifyToolName:
		// It runs through run_bash's runner; a failure is shown as an error instead.
		if strings.HasPrefix(header, "Bash output for ") {
			return "Passed", strings.Split(rest, "\n"), false
		}
	case tools.RunTUI:
		// "Terminal screen for "<command>" in <dir> (100x30, exited with status 0):"
		if open := strings.LastIndex(header, " ("); strings.HasPrefix(header, "Terminal screen for ") && open > 0 && strings.HasSuffix(header, "):") {
			return "Screen " + header[open+2:len(header)-2], strings.Split(rest, "\n"), false
		}
	case "find_files", "grep_files":
		if strings.HasPrefix(header, "Found ") {
			if i := strings.Index(header, " under "); i > 0 && call.Name == "find_files" {
				header = header[:i]
			}
			return strings.TrimSuffix(header, ":"), strings.Split(rest, "\n"), false
		}
	case tools.RunCode:
		// "run_code ran 4 goat calls, 1 failed." then the result and the console output.
		if counts, found := strings.CutPrefix(header, "run_code ran "); found {
			return "Ran " + strings.ReplaceAll(strings.TrimSuffix(counts, "."), "goat call", "call"), strings.Split(rest, "\n"), false
		}
	case "edit_file":
		if lines := editDiffLines(call.Arguments); lines != nil && strings.HasPrefix(header, "File ") {
			return editSummary(header, lines), lines, true
		}
	case "write_file":
		var args struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if json.Unmarshal([]byte(call.Arguments), &args) == nil && strings.HasPrefix(header, "File ") {
			return fmt.Sprintf("Wrote %s to %s", textfmt.Plural(textfmt.CountLines(args.Content), "line"), textfmt.EscapeControls(args.Path)), nil, false
		}
	}

	if rest == "" {
		return header, nil, false
	}
	return header, strings.Split(rest, "\n"), false
}

// cutToolOutputHeader splits off a first line starting with prefix.
func cutToolOutputHeader(text, prefix string) (string, string, bool) {
	header, rest, _ := strings.Cut(text, "\n")
	if !strings.HasPrefix(header, prefix) {
		return "", text, false
	}
	return header, rest, true
}

// editDiffLines renders an applied edit_file call's old and new text as diff lines.
func editDiffLines(rawArgs string) []string {
	var args struct {
		OldText string `json:"old_text"`
		NewText string `json:"new_text"`
	}
	if json.Unmarshal([]byte(rawArgs), &args) != nil || args.OldText == args.NewText {
		return nil
	}
	lines := workspace.DiffLines(args.OldText, args.NewText)
	for i, line := range lines {
		lines[i] = textfmt.EscapeControls(line)
	}
	return lines
}

// editSummary describes an applied edit as "Added 3 lines, removed 1 line".
func editSummary(header string, lines []string) string {
	added, removed := 0, 0
	for _, line := range lines {
		switch line[0] {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	summary := "Added " + textfmt.Plural(added, "line") + ", removed " + textfmt.Plural(removed, "line")
	var replaced int
	if i := strings.Index(header, "Replaced "); i >= 0 {
		if _, err := fmt.Sscanf(header[i:], "Replaced %d", &replaced); err == nil && replaced > 1 {
			summary += fmt.Sprintf(" in %d places", replaced)
		}
	}
	return summary
}

// layoutToolResult hangs first and up to limit body lines under the result connector,
// clipping each line to width and noting how many lines were left out.
func layoutToolResult(first string, body []string, limit int, diff bool, width int) string {
	g := style.Glyphs()
	indent := toolResultIndent()
	room := width - style.VisibleWidth(indent)

	for len(body) > 0 && strings.TrimSpace(body[len(body)-1]) == "" {
		body = body[:len(body)-1]
	}
	hidden := 0
	if len(body) > limit {
		hidden = len(body) - limit
		body = body[:limit]
	}

	var b strings.Builder
	b.WriteString(style.Subtle.Render(toolResultLead()) + first)
	for _, line := range body {
		line = style.TruncateToWidth(strings.ReplaceAll(line, "\t", "    "), room)
		if diff {
			line = styleDiffLine(line)
		} else {
			line = style.Muted.Render(line)
		}
		b.WriteString("\n" + style.Subtle.Render(indent) + line)
	}
	if hidden > 0 {
		b.WriteString("\n" + style.Subtle.Render(indent) + style.Subtle.Render(fmt.Sprintf("%s +%s %s /output shows all", g.Ellipsis, textfmt.Plural(hidden, "line"), g.Dot)))
	}
	return b.String()
}

// styleDiffLine styles one diff line: additions and removals with the diff roles, file
// labels and truncation markers subtle, context muted.
func styleDiffLine(line string) string {
	switch {
	case strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "..."):
		return style.Subtle.Render(line)
	case strings.HasPrefix(line, "+"):
		return style.DiffAdded.Render(line)
	case strings.HasPrefix(line, "-"):
		return style.DiffRemoved.Render(line)
	default:
		return style.Muted.Render(line)
	}
}

// RenderDiffLine styles one line of git diff output with the diff roles.
func RenderDiffLine(line string) string {
	switch {
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "diff --git"), strings.HasPrefix(line, "index "):
		return style.Strong.Render(line)
	case strings.HasPrefix(line, "@@"):
		return style.Subtle.Render(line)
	case strings.HasPrefix(line, "+"):
		return style.DiffAdded.Render(line)
	case strings.HasPrefix(line, "-"):
		return style.DiffRemoved.Render(line)
	default:
		return style.Muted.Render(line)
	}
}
