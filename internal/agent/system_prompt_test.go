package agent

import (
	"strings"
	"testing"

	"github.com/azs06/goat/internal/tools"
)

func TestOnlyTheTopLevelPromptOffersSubagents(t *testing.T) {
	for _, codeMode := range []bool{false, true} {
		top, topSpecs := promptFor(codeMode, true)
		child, childSpecs := promptFor(codeMode, false)
		if !strings.Contains(top, "- spawn_agent:") || !strings.Contains(top, "Delegation:") || strings.Contains(top, "You are a goat subagent") {
			t.Errorf("code mode %v: the top-level prompt should list the subagent tools and delegation", codeMode)
		}
		if strings.Contains(child, "spawn_agent") || !strings.Contains(child, "You are a goat subagent") {
			t.Errorf("code mode %v: the subagent prompt should not offer subagents", codeMode)
		}
		if len(topSpecs) != len(childSpecs)+len(tools.AgentSpecs) {
			t.Errorf("code mode %v: got %d and %d tools", codeMode, len(topSpecs), len(childSpecs))
		}
		for _, spec := range childSpecs {
			if tools.PlanModePolicyFor(spec.Name) == tools.PlanModeDelegated {
				t.Errorf("a subagent is offered %s", spec.Name)
			}
		}
	}
}

// A subagent is told that only its final message reaches the other agent.
func TestSubagentPromptSaysTheFinalMessageIsTheReport(t *testing.T) {
	for _, codeMode := range []bool{false, true} {
		child, _ := promptFor(codeMode, false)
		if !strings.Contains(child, "Your final message, sent after your last tool call, is the only thing the other agent receives") {
			t.Errorf("code mode %v: the subagent prompt does not say where the report goes", codeMode)
		}
	}
}

func TestSystemPromptListsEveryTool(t *testing.T) {
	for _, name := range tools.Names() {
		if !strings.Contains(systemPrompt, "- "+name+":") {
			t.Errorf("system prompt does not list %s", name)
		}
	}
}

func TestSystemPromptSaysTheAgentIsGoat(t *testing.T) {
	for name, prompt := range map[string]string{"default": systemPrompt, "code mode": codeModeSystemPrompt} {
		if !strings.HasPrefix(prompt, "You are goat,") {
			t.Errorf("%s: expected the prompt to open with goat's name, got %q", name, prompt[:min(60, len(prompt))])
		}
		for _, want := range []string{"say you are goat", "Never call yourself ChatGPT, Claude, DeepSeek", "name that model", "rather than guessing"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s: prompt lacks %q", name, want)
			}
		}
	}
}
