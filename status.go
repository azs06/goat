package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/gitinfo"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/skills"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

func commandStatus(ctx context.Context, c *config, args []string) error {
	rows := [][2]string{
		{"Model:", style.Highlight.Render(c.model.String())},
		{"Effort:", effortStatusText(c)},
		{"Images:", imagesStatusText(c.model)},
	}
	width := 9
	for _, name := range provider.Names {
		if !provider.IsPreset(name) || provider.Available(name) {
			width = max(width, len(name))
		}
	}
	for _, name := range provider.Names {
		origin := settings.CredentialOrigin(name)
		entry, isEntry := provider.LookupEntry(name)
		if entry.Preset && !provider.Available(name) {
			// Presets without a key would bury the rows that matter; /login lists them.
			continue
		}
		switch err := provider.Unavailable(name); {
		case err != nil && isEntry:
			rows = append(rows, [2]string{"Provider:", style.Muted.Render(style.PadRight(name, width) + " unavailable (" + err.Error() + ")")})
		case origin == "" && !isEntry && provider.NamedInAuth(name):
			rows = append(rows, [2]string{"Provider:", style.Muted.Render(style.PadRight(name, width) + " unavailable (" + err.Error() + ")")})
		case origin == "" && !isEntry:
			rows = append(rows, [2]string{"Provider:", style.Muted.Render(style.PadRight(name, width) + " unavailable (" + strings.Join(provider.CredentialVars[name], " or ") + " not set)")})
		case err != nil:
			rows = append(rows, [2]string{"Provider:", style.Muted.Render(style.PadRight(name, width) + " unavailable (" + err.Error() + ")")})
		default:
			endpoint, _ := provider.ResolveEndpoint(name)
			// An entry without key_env or key_command may still have a key in auth.json.
			keyless := origin == ""
			if keyless {
				origin = "no key"
			}
			if endpoint.Custom {
				origin += "; requests go to " + endpoint.Origin()
				if !keyless {
					origin += settings.UnencryptedNote(endpoint)
				}
			}
			rows = append(rows, [2]string{"Provider:", style.PadRight(name, width) + " " + style.Success.Render("available") + style.Muted.Render(" ("+origin+")")})
		}
	}

	conversation := "empty"
	if conv := c.conversation.Conversation; !conv.IsEmpty() {
		if len(conv.Messages) > 0 {
			conversation = fmt.Sprintf("%d messages", len(conv.Messages))
		} else {
			conversation = "continuing from " + conv.ResponseID
		}
	}
	if pending := len(c.conversation.PendingToolResults); pending > 0 {
		conversation += fmt.Sprintf(", %d tool result(s) waiting to be sent", pending)
	}
	rows = append(rows, [2]string{"Session:", conversation})
	if entries, err := history.Load(); err == nil {
		threshold, why := autoCompactThreshold(c)
		rows = append(rows, [2]string{"Context:", fmt.Sprintf("about %d tokens; auto-compacts at %d (%s)", agent.EstimateConversationTokens(entries), threshold, why)})
		if cost, responses, known := history.UsageCost(history.ActiveEntries(entries)); responses > 0 {
			text := history.FormatCost(cost) + " for this conversation"
			if !known {
				text += style.Muted.Render(" (some responses came from models without a price; see prices.json in the readme)")
			}
			rows = append(rows, [2]string{"Cost:", text})
		}
		if usage := history.ConversationCacheUsage(entries); usage.Responses > 0 {
			cache := fmt.Sprintf("%d%% of %d input tokens read from cache over %d response(s)", usage.HitPercent(), usage.PromptTokens, usage.Responses)
			if usage.Written > 0 {
				cache += fmt.Sprintf("; %d written", usage.Written)
			}
			rows = append(rows, [2]string{"Cache:", cache})
		}
	}
	if found, _ := skills.Discover(skills.Roots()); len(found) > 0 {
		rows = append(rows, [2]string{"Skills:", fmt.Sprintf("%d (/skills lists them)", len(found))})
	}
	if sources := agent.InstructionSources(); len(sources) > 0 {
		rows = append(rows, [2]string{"Instructions:", strings.Join(sources, ", ")})
	}
	if c.planMode {
		rows = append(rows, [2]string{"Plan mode:", "on (changes are refused)"})
	}
	if c.codeMode {
		rows = append(rows, [2]string{"Code mode:", "on (tool calls can be batched in run_code)"})
	}
	if c.approver != nil {
		rows = append(rows, [2]string{"run_bash:", map[bool]string{true: style.Warning.Render("runs without asking"), false: "asks before each command"}[c.approver.AutoApprove.Load()]})
	}
	if command, source := settings.VerifyCommand(); command != "" {
		rows = append(rows, [2]string{"Verify:", textfmt.EscapeControls(command) + style.Muted.Render(" ("+source+")")})
	}
	if wd, err := os.Getwd(); err == nil {
		rows = append(rows, [2]string{"Workspace:", textfmt.DisplayPath(wd)})
	}
	if state, ok := gitinfo.Read(); ok {
		rows = append(rows, [2]string{"Git:", state.FooterText()})
	}
	fmt.Println(ui.RenderKeyValues(rows))
	return nil
}
