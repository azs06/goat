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

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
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

// maxVerifyRuns is how often one turn runs the verify command before goat stops and
// leaves the failure to the user.
const maxVerifyRuns = 3

// verifyFailedNote starts the message the model gets when the verify command fails.
const verifyFailedNote = "[goat ran the user's verify command after your changes, and it failed. Fix what it reports, then finish your turn; goat runs it again when you stop. If the failure has nothing to do with your changes, or you cannot fix it, say so and stop without changing anything.]"

// changesWorkspace reports whether a tool call may have changed the workspace: anything
// but a read-only tool or a preview. run_bash and run_code always count: they take no
// preview, so a "preview" argument given to them is ignored and the command still runs.
//
// Only a general subagent can change anything: spawning one counts, and so does a
// message to one, which starts or steers its work. modeOf gives a subagent's mode;
// without it a message counts for nothing, since there is no agent to send it to.
func changesWorkspace(call provider.ToolCall, modeOf func(id string) (string, bool)) bool {
	switch call.Name {
	case tools.SpawnAgent:
		var args struct {
			Mode string `json:"mode"`
		}
		_ = json.Unmarshal([]byte(call.Arguments), &args)
		return strings.EqualFold(strings.TrimSpace(args.Mode), tools.AgentModeGeneral)
	case tools.SendMessage:
		var args struct {
			Agent string `json:"agent"`
		}
		if json.Unmarshal([]byte(call.Arguments), &args) != nil || modeOf == nil {
			return false
		}
		mode, ok := modeOf(strings.TrimSpace(args.Agent))
		return ok && mode == tools.AgentModeGeneral
	case tools.StopAgent, tools.AgentStatus, tools.WaitAgents:
		return false
	}
	switch tools.PlanModePolicyFor(call.Name) {
	case tools.PlanModeAllowed:
		return false
	case tools.PlanModeBlocked, tools.PlanModePerCall:
		return true
	}
	var args struct {
		Preview bool `json:"preview"`
	}
	return json.Unmarshal([]byte(call.Arguments), &args) != nil || !args.Preview
}

// errVerifyFailed is returned when the verify command fails and goat runs no more.
var errVerifyFailed = errors.New("the verify command fails")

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
		return verifyFailedNote + "\n\nCommand: " + command + "\n" + prepareToolOutputForModel(ui.VerifyToolName, output), nil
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
		fmt.Println(style.Muted.Render(fmt.Sprintf("goat runs it when a turn that changed something ends, for up to %s, and sends a failure back to the model (at most %d runs a turn). While a general subagent is still running it waits, and runs when the next turn ends. /verify run runs it now; /verify off removes it.", settings.VerifyTimeout(), maxVerifyRuns)))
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
				return errVerifyFailed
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

// verifyState is what the verify gate knows about one turn.
type verifyState struct {
	// changed is whether a tool call since the last verify run may have changed the
	// workspace.
	changed bool
	// runs counts the turn's verify runs, and failed is whether the latest one failed.
	runs   int
	failed bool
}

// verifyTurn runs the verify command for a turn the model just finished. It returns the
// message to send the model when the command failed and the turn should go on, or ""
// when the turn is done. It stops with an error once the command has failed
// maxVerifyRuns times, when the model stopped after a failure without changing
// anything, or when the turn is out of rounds.
func verifyTurn(ctx context.Context, opts turnOptions, state *verifyState, round int) (string, error) {
	if !state.changed {
		return "", fmt.Errorf("%w, and the model stopped without changing anything; /output shows its output", errVerifyFailed)
	}
	state.changed = false
	state.runs++
	failure, err := opts.verify(ctx)
	if err != nil {
		return "", err
	}
	state.failed = failure != ""
	switch {
	case failure == "":
		return "", nil
	case state.runs >= maxVerifyRuns:
		return "", fmt.Errorf("%w after %d runs this turn; /output shows its output", errVerifyFailed, state.runs)
	case maxToolRounds() > 0 && round >= maxToolRounds():
		return "", fmt.Errorf("%w, and the turn is out of tool rounds; send another message to let the agent continue", errVerifyFailed)
	}
	return failure, nil
}
