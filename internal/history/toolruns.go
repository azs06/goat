package history

import "fmt"

// ToolRun is a recorded tool call with its output.
type ToolRun struct {
	Call   Entry
	Output Entry
}

// pairToolRuns pairs the tool calls in entries with their outputs, oldest first. A call
// pairs with the first later output of the same conversation, tool and response; calls
// that never got an output are left out.
func pairToolRuns(entries []Entry) []ToolRun {
	type key struct{ conversation, tool, response string }
	var runs []ToolRun
	pending := map[key][]Entry{}
	for _, entry := range entries {
		k := key{entry.ConversationID, entry.ToolName, entry.ResponseID}
		switch entry.Type {
		case "tool_call":
			pending[k] = append(pending[k], entry)
		case "tool_output":
			// Outputs follow their calls in order.
			if calls := pending[k]; len(calls) > 0 {
				runs = append(runs, ToolRun{Call: calls[0], Output: entry})
				pending[k] = calls[1:]
			}
		}
	}
	return runs
}

// RecentToolRuns returns the conversation's tool calls that have output, newest first.
func RecentToolRuns(entries []Entry) []ToolRun {
	runs := pairToolRuns(ActiveEntries(entries))
	for i, j := 0, len(runs)-1; i < j; i, j = i+1, j-1 {
		runs[i], runs[j] = runs[j], runs[i]
	}
	return runs
}

// ToolRunNumbered is the nth tool call with output in the workspace's history,
// counting from 1 at its start, for read_output. It reads the history, the same record
// /output shows. Numbering the whole history, not the conversation, keeps a number valid
// after the conversation is compacted: the note that gives it can be carried into the
// new one. Problems reading the history are reported to warn.
func ToolRunNumbered(n int, warn WarnFunc) (ToolRun, error) {
	entries, err := load(warn)
	if err != nil {
		return ToolRun{}, err
	}
	runs := pairToolRuns(entries)
	if n < 1 || n > len(runs) {
		if len(runs) == 0 {
			return ToolRun{}, fmt.Errorf("there is no output %d; no tool output has been recorded yet", n)
		}
		return ToolRun{}, fmt.Errorf("there is no output %d; the latest is %d", n, len(runs))
	}
	return runs[n-1], nil
}

// latestNumber is the number read_output knows the latest tool output by, or
// false when the history cannot be read. Another agent may append an output at any
// time, so the number of an output just recorded comes from RecordOutput.
func latestNumber(warn WarnFunc) (int, bool) {
	entries, err := load(warn)
	if err != nil {
		return 0, false
	}
	n := len(pairToolRuns(entries))
	return n, n > 0
}
