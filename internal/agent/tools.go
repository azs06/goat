package agent

import (
	"context"
	"fmt"
	"time"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/tools"
	"github.com/azs06/goat/internal/ui"
)

// How much of a tool's output the model gets. The history keeps all of it, and
// read_output reads the rest.
const (
	maxToolOutputCharsForModel    = 16000
	maxToolOutputLinesForModel    = 400
	maxRunBashOutputCharsForModel = 6000
	maxRunBashOutputLinesForModel = 120
)

func toolOutputBudgetForModel(toolName string) (int, int) {
	switch toolName {
	case "run_bash":
		return maxRunBashOutputCharsForModel, maxRunBashOutputLinesForModel
	case tools.RunCode:
		// The system prompt quotes this budget to the model (see buildSystemPrompt).
		return maxToolOutputCharsForModel, maxToolOutputLinesForModel
	default:
		return maxToolOutputCharsForModel, maxToolOutputLinesForModel
	}
}

// ToolOutputForModel cuts the middle out of an output that is too long for the model.
func ToolOutputForModel(toolName, output string) string {
	maxChars, maxLines := toolOutputBudgetForModel(toolName)
	output = textfmt.OmitMiddleLines(output, maxLines)
	output = textfmt.OmitMiddle(output, maxChars)
	return output
}

// runToolCalls executes every tool call in resp and returns one result per call. Once
// ctx is cancelled the remaining calls are answered without being run, so the results
// always cover every call.
func runToolCalls(ctx context.Context, providerName string, opts Options, resp *provider.Response) []provider.ToolResult {
	var results []provider.ToolResult
	if opts.Sink == nil {
		opts.Sink = &terminalSink{}
	}
	// Foreground spawn_agent calls next to each other in one response run side by side:
	// when the loop reaches the first of them their agents all start, and each call
	// follows its own and returns its report in order. They start no sooner, so the calls
	// before them have run and the agents see what those did.
	var groupsDone []func()
	defer func() {
		for _, done := range groupsDone {
			done()
		}
	}()

	for i, toolCall := range resp.ToolCalls {
		if ctx.Err() != nil {
			skipped := fmt.Sprintf("Tool %s was not run because the user interrupted the turn.", toolCall.Name)
			opts.record(history.Entry{Type: "tool_output", ToolName: toolCall.Name, Content: skipped, ResponseID: resp.ID, Status: "skipped", Provider: providerName})
			results = append(results, provider.ToolResult{CallID: toolCall.ID, Name: toolCall.Name, Output: skipped, IsError: true})
			continue
		}

		if toolCall.Name == tools.SpawnAgent {
			groupsDone = append(groupsDone, tools.PrestartAgents(ctx, resp.ToolCalls[i:], tools.Options{Agents: opts.Agents}))
		}

		opts.Sink.ToolStart(toolCall)
		opts.record(history.WithUsage(history.Entry{Type: "tool_call", ToolName: toolCall.Name, Arguments: toolCall.Arguments, ResponseID: resp.ID, Provider: providerName}, resp.Usage, opts.Model))

		// Time spent waiting on the user (a run_bash approval) is not the tool's run time.
		started, waitedBefore := time.Now(), inputWaited(opts.InputWait)
		opts.Sink.Status("Running " + ui.ToolDisplayName(toolCall.Name))
		planMode := opts.PlanMode
		if opts.LivePlanMode != nil {
			planMode = opts.LivePlanMode()
		}
		toolOpts := tools.Options{PlanMode: planMode, LivePlanMode: opts.LivePlanMode, CodeMode: opts.CodeMode, ApproveBash: opts.ApproveBash, CallID: toolCall.ID, Outputs: toolOutputs(opts.warnf), Agents: opts.Agents, Subagent: opts.Subagent}
		var shown []provider.Image
		toolOpts.Vision = opts.Vision
		toolOpts.AttachImage = func(img provider.Image) { shown = append(shown, img) }
		var nested *nestedRenderer
		if toolCall.Name == tools.RunCode {
			nested = &nestedRenderer{inputWait: opts.InputWait}
			if !isTerminalSink(opts.Sink) {
				nested.sink = opts.Sink
			}
			toolOpts.Nested = nested
		}
		toolOutput, err := tools.Execute(ctx, toolCall, toolOpts)
		opts.Sink.Status("")
		if nested != nil {
			nested.finish()
		}
		opts.Sink.ToolResult(toolCall, toolOutput, err, time.Since(started)-(inputWaited(opts.InputWait)-waitedBefore))
		result := provider.ToolResult{CallID: toolCall.ID, Name: toolCall.Name}
		// A run_code script that fails after a nested view_image still shows its image.
		result.Images = shown
		output := history.Entry{Type: "tool_output", ToolName: toolCall.Name, ResponseID: resp.ID, Provider: providerName, Images: len(shown)}
		if err != nil {
			output.Content, output.Status = err.Error(), "error"
			result.Output = fmt.Sprintf("Tool %s failed: %v", toolCall.Name, err)
			result.IsError = true
		} else {
			output.Content, output.Status = toolOutput, "ok"
			result.Output = toolOutput
		}
		full := result.Output
		result.Output = ToolOutputForModel(toolCall.Name, result.Output)
		// The history keeps the whole output, so the model can read what was cut. Other
		// agents append to the same history, so the number is taken as it is recorded.
		if result.Output != full && toolCall.Name != "read_output" {
			if n, ok := history.RecordOutput(opts.stamp(output), opts.warnf); ok {
				result.Output += tools.ShortenedNote(n)
			}
		} else {
			opts.record(output)
		}
		results = append(results, result)
	}

	return results
}

// toolOutputs is where read_output finds the outputs of earlier calls: the history,
// by number. Problems reading it are reported to warn.
func toolOutputs(warn history.WarnFunc) tools.OutputSource {
	return func(n int) (string, string, error) {
		run, err := history.ToolRunNumbered(n, warn)
		if err != nil {
			return "", "", err
		}
		return ui.ToolTitle(run.Call.ToolName, run.Call.Arguments), run.Output.Content, nil
	}
}

// notRunResults answers tool calls that must not run, so the conversation stays valid.
func notRunResults(calls []provider.ToolCall, reason string) []provider.ToolResult {
	results := make([]provider.ToolResult, 0, len(calls))
	for _, call := range calls {
		results = append(results, provider.ToolResult{CallID: call.ID, Name: call.Name, Output: fmt.Sprintf("Tool %s was not run: %s.", call.Name, reason), IsError: true})
	}
	return results
}

// ResultImages collects the images tool results carry, in order.
func ResultImages(results []provider.ToolResult) []provider.Image {
	var all []provider.Image
	for _, result := range results {
		all = append(all, result.Images...)
	}
	return all
}
