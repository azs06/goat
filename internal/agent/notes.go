package agent

import "fmt"

// planModeNote goes in front of each prompt sent in plan mode.
const planModeNote = "[Plan mode is on: investigate with the read-only tools and answer with a plan. Do not change files or run commands; the user turns plan mode off to carry the plan out.]\n\n"

// subagentReadOnlyNote goes in front of each prompt of a subagent that may not change
// anything: an explore agent, or a general one while main is in plan mode. It is not
// main's note: a subagent does not talk with the user, and owes a report, not a plan.
const subagentReadOnlyNote = "[Read-only: you can read, search and preview changes, but not change files or run commands. Do the task with that and report your findings.]\n\n"

// readOnlyNote is the note in front of a read-only turn's prompts.
func readOnlyNote(opts Options) string {
	if opts.Subagent {
		return subagentReadOnlyNote
	}
	return planModeNote
}

// modelNote goes in front of each prompt and names the model goat is using, so the model
// can answer which one it is. It is not in the system prompt, which has to stay the same
// across /model switches.
func modelNote(model, providerName string) string {
	if model == "" {
		return ""
	}
	return fmt.Sprintf("[goat is using the model %s via %s.]\n\n", model, providerName)
}
