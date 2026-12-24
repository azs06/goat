package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
	"github.com/azs06/goat/internal/workspace"
)

// The verify command is the user's own check, such as "go vet ./... && go test ./...",
// that goat runs itself when the model ends a turn that may have changed the workspace.
// A failure goes back to the model, which fixes it and finishes again.
//
// It comes only from the user's own settings: the shell's GOAT_VERIFY, or config.json's
// "verify", which maps workspaces to commands. Never from the workspace itself, so a
// cloned repository cannot get a command run without the user's approval.

// runVerify runs the verify command in the workspace, showing and recording it like a
// tool call, so /output shows its full output. It returns the command's output and
// whether it passed; err is set only when the run was interrupted.
func runVerify(ctx context.Context, command string) (output string, passed bool, err error) {
	arguments, _ := json.Marshal(map[string]string{"command": command})
	call := provider.ToolCall{ID: ui.VerifyToolName, Name: ui.VerifyToolName, Arguments: string(arguments)}
	ui.LogToolCallStart(call)
	history.Record(history.Entry{Type: "tool_call", ToolName: ui.VerifyToolName, Arguments: call.Arguments})

	started, waitedBefore := time.Now(), time.Duration(ui.InputWaitTotal.Load())
	ui.StartSpinner("Verifying")
	output, runErr := workspace.RunBashFor(ctx, command, ".", settings.VerifyTimeout())
	ui.StopSpinner()
	ui.LogToolCallResult(call, output, runErr, time.Since(started)-(time.Duration(ui.InputWaitTotal.Load())-waitedBefore))
	if runErr != nil {
		history.Record(history.Entry{Type: "tool_output", ToolName: ui.VerifyToolName, Content: runErr.Error(), Status: "error"})
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return runErr.Error(), false, nil
	}
	history.Record(history.Entry{Type: "tool_output", ToolName: ui.VerifyToolName, Content: output, Status: "ok"})
	return output, true, nil
}

// verifyGate returns the check a turn runs when the model finishes after changing the
// workspace, or nil when this workspace has no verify command. The check returns the
// message for the model when the command fails, or "" when it passed.
func verifyGate() func(ctx context.Context) (string, error) {
	command, _ := settings.VerifyCommand()
	if command == "" {
		return nil
	}
	return func(ctx context.Context) (string, error) {
		output, passed, err := runVerify(ctx, command)
		if err != nil || passed {
			return "", err
		}
		return agent.VerifyFailedNote + "\n\nCommand: " + command + "\n" + agent.ToolOutputForModel(ui.VerifyToolName, output), nil
	}
}

// commandVerify shows, sets, clears or runs the workspace's verify command.
func commandVerify(ctx context.Context, c *config, args []string) error {
	command, source := settings.VerifyCommand()
	if len(args) == 0 {
		if command == "" {
			fmt.Println("No verify command for this workspace. " + style.Muted.Render("/verify <command> sets one, such as /verify go test ./..."))
			return nil
		}
		fmt.Println("Verify command: " + textfmt.EscapeControls(command) + style.Muted.Render(" ("+source+")"))
		fmt.Println(style.Muted.Render(fmt.Sprintf("goat runs it when a turn that changed something ends, for up to %s, and sends a failure back to the model (at most %d runs a turn). While a general subagent is still running it waits, and runs when the next turn ends. /verify run runs it now; /verify off removes it.", settings.VerifyTimeout(), agent.MaxVerifyRuns)))
		return nil
	}

	switch strings.ToLower(args[0]) {
	case "run":
		if len(args) == 1 {
			if command == "" {
				return errors.New("this workspace has no verify command; /verify <command> sets one")
			}
			if _, passed, err := runVerify(ctx, command); err != nil {
				return err
			} else if !passed {
				return agent.ErrVerifyFailed
			}
			return nil
		}
	case "off":
		if len(args) == 1 {
			return saveVerifyCommand("")
		}
	}
	return saveVerifyCommand(commandArguments(c.commandText))
}

// commandArguments is what follows the command word in the line the user typed, with
// its spacing and quotes kept.
func commandArguments(line string) string {
	line = strings.TrimSpace(line)
	if i := strings.IndexFunc(line, unicode.IsSpace); i >= 0 {
		return strings.TrimSpace(line[i:])
	}
	return ""
}

// saveVerifyCommand sets the current workspace's verify command, or removes it when
// command is "", and saves it in config.json.
func saveVerifyCommand(command string) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	if replaced := settings.SetVerifyCommand(wd, command); command == "" && !replaced {
		fmt.Println("This workspace has no verify command in " + textfmt.DisplayPath(settings.ConfigPath()) + ".")
		return nil
	}

	message := "Removed this workspace's verify command."
	if command != "" {
		message = "Verify command set: " + textfmt.EscapeControls(command)
	}
	if strings.TrimSpace(os.Getenv("GOAT_VERIFY")) != "" {
		message += style.Muted.Render(" GOAT_VERIFY is set, and wins over it.")
	}
	if settings.ConfigPath() == "" {
		fmt.Println(ui.FormatSuccess(message) + style.Muted.Render(" There is no config directory to save it in, so it lasts for this session."))
		return nil
	}
	if err := settings.SaveVerifyCommands(); err != nil {
		return fmt.Errorf("changed for this session, but saving it failed: %w", err)
	}
	fmt.Println(ui.FormatSuccess(message) + style.Muted.Render(" Saved in "+textfmt.DisplayPath(settings.ConfigPath())+"."))
	return nil
}
