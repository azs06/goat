package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/tools"
)

// The verify gate: when the model ends a turn that may have changed the workspace, the
// turn runs the check in Options.Verify and goes on until it passes.

// MaxVerifyRuns is how often one turn runs the verify command before goat stops and
// leaves the failure to the user.
const MaxVerifyRuns = 3

// ErrVerifyFailed is returned when the verify command fails and goat runs no more.
var ErrVerifyFailed = errors.New("the verify command fails")

// VerifyFailedNote starts the message the model gets when the verify command fails.
const VerifyFailedNote = "[goat ran the user's verify command after your changes, and it failed. Fix what it reports, then finish your turn; goat runs it again when you stop. If the failure has nothing to do with your changes, or you cannot fix it, say so and stop without changing anything.]"

// VerifyState is what the verify gate knows about one turn.
type VerifyState struct {
	// Changed is whether a tool call since the last verify run may have changed the
	// workspace.
	Changed bool
	// runs counts the turn's verify runs, and failed is whether the latest one failed.
	runs   int
	failed bool
}

// verifyTurn runs the verify command for a turn the model just finished. It returns the
// message to send the model when the command failed and the turn should go on, or ""
// when the turn is done. It stops with an error once the command has failed
// MaxVerifyRuns times, when the model stopped after a failure without changing
// anything, or when the turn is out of rounds.
func verifyTurn(ctx context.Context, opts Options, state *VerifyState, round int) (string, error) {
	if !state.Changed {
		return "", fmt.Errorf("%w, and the model stopped without changing anything; /output shows its output", ErrVerifyFailed)
	}
	state.Changed = false
	state.runs++
	failure, err := opts.Verify(ctx)
	if err != nil {
		return "", err
	}
	state.failed = failure != ""
	switch {
	case failure == "":
		return "", nil
	case state.runs >= MaxVerifyRuns:
		return "", fmt.Errorf("%w after %d runs this turn; /output shows its output", ErrVerifyFailed, state.runs)
	case maxToolRounds() > 0 && round >= maxToolRounds():
		return "", fmt.Errorf("%w, and the turn is out of tool rounds; send another message to let the agent continue", ErrVerifyFailed)
	}
	return failure, nil
}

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
