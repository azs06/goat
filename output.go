package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/azs06/goat/internal/clipboard"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
	"github.com/azs06/goat/internal/workspace"
)

// commandOutput shows the full output of a recent tool call: /output for the latest
// (or a picker on a terminal), /output N for the Nth latest.
func commandOutput(ctx context.Context, c *config, args []string) error {
	entries, err := history.Load()
	if err != nil {
		return err
	}
	runs := history.RecentToolRuns(entries)
	if len(runs) == 0 {
		return errors.New("no tool has run in this conversation yet")
	}

	index := 0
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 1 || n > len(runs) {
			return fmt.Errorf("choose a number between 1 (the latest) and %d", len(runs))
		}
		index = n - 1
	} else if len(runs) > 1 {
		options := make([]ui.Option, 0, min(len(runs), 50))
		for i, run := range runs[:min(len(runs), 50)] {
			options = append(options, ui.Option{Label: fmt.Sprintf("%d. %s", i+1, textfmt.EscapeControls(ui.ToolTitle(run.Call.ToolName, run.Call.Arguments))), Hint: run.Output.Status})
		}
		chosen, err := ui.Select(ctx, c.keys(), "Show the output of", options)
		switch {
		case errors.Is(err, ui.ErrSelectorUnavailable):
		case err != nil:
			return err
		case chosen < 0:
			return nil
		default:
			index = chosen
		}
	}

	run := runs[index]
	text := style.Strong.Render(textfmt.EscapeControls(ui.ToolTitle(run.Call.ToolName, run.Call.Arguments))) + "\n" + textfmt.EscapeControls(run.Output.Content)
	if len(run.Output.Content) >= history.MaxFieldChars {
		text += "\n" + style.Muted.Render(fmt.Sprintf("(the history keeps the first %d characters)", history.MaxFieldChars))
	}
	return ui.ShowLong(ctx, c.keys(), text)
}

// clipboardWriter copies text; a variable so tests do not touch the real clipboard.
var clipboardWriter = clipboard.Copy

// commandCopy copies the latest reply to the clipboard.
func commandCopy(ctx context.Context, c *config, args []string) error {
	entries, err := history.Load()
	if err != nil {
		return err
	}
	reply := history.LastReply(entries)
	if reply == "" {
		return errors.New("there is no reply to copy yet")
	}
	via, err := clipboardWriter(reply)
	if err != nil {
		return err
	}
	fmt.Println(ui.FormatSuccess(fmt.Sprintf("Copied the last reply (%s) using %s.", textfmt.Plural(textfmt.CountLines(reply), "line"), via)))
	return nil
}

// transcriptMarkdown renders the conversation as Markdown.
func transcriptMarkdown(entries []history.Entry, model string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# goat conversation\n\n_%s · exported %s_\n", model, time.Now().Format("2006-01-02 15:04"))
	fence := func(text string) string {
		marker := "```"
		for strings.Contains(text, marker) {
			marker += "`"
		}
		return marker + "\n" + strings.TrimRight(text, "\n") + "\n" + marker
	}
	for _, entry := range history.ActiveEntries(entries) {
		switch entry.Type {
		case "user":
			fmt.Fprintf(&b, "\n## You\n\n%s\n", strings.TrimSpace(entry.Content))
		case "assistant":
			if text := strings.TrimSpace(entry.Content); text != "" {
				fmt.Fprintf(&b, "\n## goat\n\n%s\n", text)
			}
		case "tool_call":
			if entry.Status == "user" {
				var args struct{ Command string }
				json.Unmarshal([]byte(entry.Arguments), &args)
				fmt.Fprintf(&b, "\n**You ran**\n\n%s\n", fence(args.Command))
				break
			}
			summary, _ := ui.ToolArgSummary(entry.ToolName, entry.Arguments)
			fmt.Fprintf(&b, "\n**%s**\n", ui.ToolDisplayName(entry.ToolName)+"("+summary+")")
		case "tool_output":
			status := ""
			if entry.Status != "" && entry.Status != "ok" {
				status = " (" + entry.Status + ")"
			}
			fmt.Fprintf(&b, "\n<details><summary>output%s</summary>\n\n%s\n\n</details>\n", status, fence(entry.Content))
		case "error":
			fmt.Fprintf(&b, "\n> **Error:** %s\n", strings.TrimSpace(entry.Content))
		case "compact":
			fmt.Fprintf(&b, "\n> **Compacted summary:** %s\n", strings.TrimSpace(entry.Content))
		}
	}
	return b.String()
}

// commandExport writes the conversation to a Markdown file in the workspace.
func commandExport(ctx context.Context, c *config, args []string) error {
	entries, err := history.Load()
	if err != nil {
		return err
	}
	if len(history.ActiveEntries(entries)) == 0 {
		return errors.New("the conversation is empty")
	}
	name := "goat-conversation-" + time.Now().Format("20060102-150405") + ".md"
	if len(args) > 0 {
		name = strings.Join(args, " ")
	}
	resolved, relPath, err := workspace.ResolvePath(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(resolved, []byte(transcriptMarkdown(entries, c.model.String())), 0o644); err != nil {
		return err
	}
	fmt.Println(ui.FormatSuccess("Exported the conversation to " + filepath.ToSlash(relPath) + "."))
	return nil
}
