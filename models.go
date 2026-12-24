package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/azs06/goat/internal/agent"
	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
)

// commandModel lists the models of providers that have an API key and switches to the
// chosen one. With no argument on a terminal it asks for a choice.
func commandModel(ctx context.Context, c *config, args []string) error {
	if len(provider.AvailableNames()) == 0 {
		fmt.Println(ui.FormatWarning(keylessNotice()))
		return nil
	}
	if len(args) == 1 && strings.EqualFold(args[0], "list") {
		printModelChoices(c, provider.ModelChoices(c.model, liveModels(ctx, c)))
		return nil
	}
	if len(args) > 0 {
		return switchModel(ctx, c, strings.Join(args, " "))
	}

	if picked, err := pickModelInteractive(ctx, c, provider.ModelChoices(c.model, nil), true); !errors.Is(err, ui.ErrSelectorUnavailable) {
		if err != nil || picked.IsZero() {
			if err == nil {
				fmt.Println(ui.FormatNotice(fmt.Sprintf("Keeping %s.", c.model)))
			}
			return err
		}
		return switchModel(ctx, c, picked.String())
	}

	printModelChoices(c, provider.ModelChoices(c.model, nil))
	if !c.interactive {
		fmt.Println(style.Muted.Render("Use /model <number or model> to switch, or /model list for every available model."))
		return nil
	}

	answer, err := c.ask(ctx, "Select a model by number or name (Enter keeps the current one): ")
	if err != nil || answer == "" {
		fmt.Println(ui.FormatNotice(fmt.Sprintf("Keeping %s.", c.model)))
		return nil
	}
	return switchModel(ctx, c, answer)
}

func pickModel(c *config, raw string) (provider.Model, error) {
	raw = strings.TrimSpace(raw)
	if number, err := strconv.Atoi(raw); err == nil {
		choices := c.lastModelChoices
		if len(choices) == 0 {
			choices = provider.ModelChoices(c.model, nil)
		}
		if number < 1 || number > len(choices) {
			return provider.Model{}, fmt.Errorf("choose a number between 1 and %d", len(choices))
		}
		return choices[number-1], nil
	}

	return provider.ResolveModel(raw)
}

// pickModelInteractive lets the user choose from choices with the arrow keys. It
// returns the zero model when they cancel, and ui.ErrSelectorUnavailable when there is
// no interactive terminal. offerMore adds an entry that fetches the full model lists.
func pickModelInteractive(ctx context.Context, c *config, choices []provider.Model, offerMore bool) (provider.Model, error) {
	options := make([]ui.Option, 0, len(choices)+1)
	for _, choice := range choices {
		options = append(options, ui.Option{Label: choice.ID, Hint: modelHints[choice.ID], Group: choice.Provider, Current: choice == c.model})
	}
	if offerMore {
		options = append(options, ui.Option{Label: moreModelsLabel, Hint: "asks each provider for its list"})
	}
	chosen, err := ui.Select(ctx, c.keys(), "Switch model", options)
	if err != nil || chosen < 0 {
		return provider.Model{}, err
	}
	if chosen < len(choices) {
		return choices[chosen], nil
	}
	return pickModelInteractive(ctx, c, provider.ModelChoices(c.model, liveModels(ctx, c)), false)
}

func printModelChoices(c *config, choices []provider.Model) {
	c.lastModelChoices = choices
	if len(choices) == 0 && len(provider.AvailableNames()) > 0 {
		fmt.Println(style.Warning.Render("No models to offer: " + strings.Join(provider.AvailableNames(), ", ") + " list none; use /model list, or /model provider:model."))
		return
	}
	if len(choices) == 0 {
		fmt.Println(style.Warning.Render("No models are available: " + strings.TrimPrefix(strings.TrimPrefix(settings.NoKeyMessage(), "no API key found; "), "no provider can be used; ") + "."))
		return
	}
	fmt.Println(style.Strong.Render("Models") + style.Muted.Render(" (only providers with an API key are listed):"))
	fmt.Println(renderModelChoices(choices, c.model))
}

// renderModelChoices numbers the models, marking the current one.
func renderModelChoices(choices []provider.Model, current provider.Model) string {
	lines := make([]string, len(choices))
	for i, choice := range choices {
		number := style.Subtle.Render(fmt.Sprintf("%2d.", i+1))
		if choice == current {
			marker := "*"
			if style.Enabled() {
				marker = style.Highlight.Render(style.Glyphs().Prompt)
			}
			lines[i] = marker + " " + number + " " + style.Highlight.Render(choice.String())
			continue
		}
		lines[i] = "  " + number + " " + choice.String()
	}
	return strings.Join(lines, "\n")
}

// switchModel changes the model. Within a provider the conversation carries on. Across
// providers it is summarized and seeded into the new one; nothing changes unless that
// works.
func switchModel(ctx context.Context, c *config, raw string) error {
	target, err := pickModel(c, raw)
	if err != nil {
		return err
	}
	if target == c.model {
		fmt.Println(ui.FormatNotice(fmt.Sprintf("Already using %s.", target)))
		return nil
	}
	if err := provider.Unavailable(target.Provider); err != nil {
		return err
	}
	p, err := c.provider(target.Provider)
	if err != nil {
		return err
	}
	if err := provider.CheckModel(ctx, p, target.ID); err != nil {
		return err
	}

	if c.model.IsZero() {
		// The first model, after a start without a key: the saved session is restored
		// as a start with this model would have.
		c.model = target
		if saved := c.pendingSaved; saved != nil {
			c.pendingSaved = nil
			restoreSavedConversation(c, saved)
		}
		saveSession(c)
		fmt.Println(ui.FormatSuccess(fmt.Sprintf("Switched to %s.", target)))
		if c.keptPrevious {
			fmt.Println(ui.FormatNotice("New conversation; /resume brings back the previous one."))
		}
		printModelLine(c)
		return nil
	}

	// opencode-go speaks different APIs to different models; a switch between them
	// carries the conversation over like a switch of provider.
	if target.Provider == c.model.Provider && c.conversation.Conversation.Fits(target) {
		c.model = target
		saveSession(c)
		fmt.Println(ui.FormatSuccess(fmt.Sprintf("Switched to %s; the conversation continues.", target)))
		printModelLine(c)
		return nil
	}

	if c.conversation.Conversation.IsEmpty() && len(c.conversation.PendingToolResults) == 0 {
		c.model = target
		saveSession(c)
		fmt.Println(ui.FormatSuccess(fmt.Sprintf("Switched to %s.", target)))
		printModelLine(c)
		return nil
	}

	fmt.Println(ui.FormatNotice(fmt.Sprintf("Carrying the conversation over to %s...", target)))
	next, summary, err := agent.Compact(ctx, p, target.ID, "")
	if err != nil {
		return fmt.Errorf("could not carry the conversation over to %s, so the model was not changed: %w (use /clear first to switch without it)", target, err)
	}
	previous := c.model
	carryOverToModel(c, target, next, summary)
	fmt.Println(ui.FormatSuccess(fmt.Sprintf("Switched to %s with a summary of the conversation. /resume brings back the full %s one.", target, previous)))
	printModelLine(c)
	return nil
}

// liveModels asks every provider with credentials for its models.
func liveModels(ctx context.Context, c *config) map[string][]string {
	live := map[string][]string{}
	ui.StartSpinner("Listing models")
	defer ui.StopSpinner()
	for _, name := range provider.AvailableNames() {
		if entry, ok := provider.LookupEntry(name); ok && len(entry.Models) > 0 {
			// The picker offers only the models the entry lists.
			continue
		}
		provider, err := c.provider(name)
		if err != nil {
			continue
		}
		listCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		models, err := provider.ListModels(listCtx)
		cancel()
		if err != nil {
			ui.Warnf("could not list %s models: %v", name, textfmt.ShortError(err))
		}
		live[name] = models
	}
	return live
}

// moreModelsLabel is the picker entry that lists every model the providers report.
const moreModelsLabel = "Show every available model…"

// modelHints describe the models the picker offers by default.
var modelHints = map[string]string{
	"gpt-6-luna":        "OpenAI's default",
	"claude-opus-5-5":   "strong all-rounder; Anthropic's default",
	"claude-fable-5-1":  "most capable Claude; slower and pricier",
	"claude-sonnet-5-5": "fast everyday coding",
	"claude-haiku-5-5":  "fastest and cheapest Claude",
	"deepseek-v4-pro":   "DeepSeek's strongest model",
	"deepseek-flash":    "fast and cheap",
}

func commandEffort(ctx context.Context, c *config, args []string) error {
	if len(args) == 0 {
		chosen, err := ui.Select(ctx, c.keys(), "Reasoning effort for "+c.model.String(), effortOptions(c))
		switch {
		case errors.Is(err, ui.ErrSelectorUnavailable):
		case err != nil:
			return err
		case chosen < 0:
			fmt.Println(ui.FormatNotice(fmt.Sprintf("Keeping effort %s.", c.reasoningEffort)))
			return nil
		default:
			args = []string{string(provider.EffortLevels[chosen])}
		}
	}
	sent := func() string {
		if description := effectiveEffortDescription(c); description != string(c.reasoningEffort) {
			return style.Muted.Render(" (sent to " + c.model.String() + " as " + description + ")")
		}
		return ""
	}
	if len(args) > 0 {
		effort, err := provider.ParseEffort(args[0])
		if err != nil {
			return err
		}
		c.reasoningEffort = effort
		saveSession(c)
		fmt.Println(ui.FormatSuccess("Effort set to "+string(effort)+".") + sent())
		printModelLine(c)
		return nil
	}
	fmt.Println("Reasoning effort: " + style.Highlight.Render(string(c.reasoningEffort)) + sent())
	fmt.Println(style.Muted.Render("Levels: " + provider.JoinEfforts(provider.EffortLevels) + ". Use /effort <level> to change it."))
	return nil
}

// effortHints describe each effort level in the picker and the command menu.
var effortHints = map[provider.Effort]string{
	provider.EffortNone:    "no reasoning; quickest replies",
	provider.EffortMinimal: "barely any reasoning",
	provider.EffortLow:     "light reasoning; fast and cheap",
	provider.EffortMedium:  "balanced; the default",
	provider.EffortHigh:    "thorough; better for hard changes",
	provider.EffortXhigh:   "very thorough; slower",
	provider.EffortMax:     "as much as the model allows; slowest",
}

func effortOptions(c *config) []ui.Option {
	options := make([]ui.Option, 0, len(provider.EffortLevels))
	for _, level := range provider.EffortLevels {
		hint := effortHints[level]
		if sent := provider.DescribeEffort(c.cachedProvider(c.model.Provider), c.model, level); sent != string(level) {
			hint += " · sent as " + sent
		}
		options = append(options, ui.Option{Label: string(level), Hint: hint, Current: level == c.reasoningEffort})
	}
	return options
}

// effectiveEffortDescription says what the provider will actually receive.
func effectiveEffortDescription(c *config) string {
	return provider.DescribeEffort(c.cachedProvider(c.model.Provider), c.model, c.reasoningEffort)
}

// effortStatusText is the effort, with what the model receives when that differs.
func effortStatusText(c *config) string {
	if sent := effectiveEffortDescription(c); sent != string(c.reasoningEffort) {
		return string(c.reasoningEffort) + style.Muted.Render(" (sent as "+sent+")")
	}
	return string(c.reasoningEffort)
}

// carryOverToModel switches to target with the conversation seeded from summary.
func carryOverToModel(c *config, target provider.Model, next provider.Conversation, summary string) {
	recordCompactionSummary(c, summary, "model switch")
	// The archive keeps the old model, so /resume returns to the full conversation.
	archiveSession(c)
	c.model = target
	// The conversation goes on under a new id; its agents still report to it.
	previousConversation := history.ActiveConversationID
	// Text a failed request carried goes on with the conversation, as through a compaction.
	startConversation(c, agent.State{Conversation: next, PendingText: c.conversation.PendingText})
	c.agents.carryLineage(previousConversation)
	c.agents.forgetDelivered()
	recordCompactionSeed(c, next, summary)
}
