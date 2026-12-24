package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/azs06/goat/internal/history"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/skills"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/workspace"
)

// errExitRequested is how /exit ends the prompt loop.
var errExitRequested = errors.New("exit requested")

var commandWordPattern = regexp.MustCompile(`^/[a-z]+$`)

// cliCommand is a slash command and what it runs.
type cliCommand struct {
	slashCommand
	callback func(ctx context.Context, c *config, args []string) error
}

// commands is filled in init because commandHelp reads it.
var (
	commands       map[string]*cliCommand
	commandAliases map[string]string
)

func init() {
	list := []*cliCommand{
		{slashCommand{name: "agents", usage: "/agents [id|log id|stop id|dismiss id]", description: "List the subagents; attach to one to watch it and send it messages (ctrl-g); works while goat is busy", aliases: []string{"tasks"}}, commandAgents},
		{slashCommand{name: "approve", usage: "/approve [on|off]", description: "Show or change whether run_bash commands run without asking"}, commandApprove},
		{slashCommand{name: "clear", usage: "/clear", description: "Start a new conversation (the old one is kept for /resume)", aliases: []string{"new", "reset"}}, commandClear},
		{slashCommand{name: "ps", usage: "/ps [stop n|all]", description: "List the commands goat left running in the background, such as a dev server, and stop them", aliases: []string{"jobs"}}, commandProcesses},
		{slashCommand{name: "plan", usage: "/plan [on|off]", description: "Toggle plan mode: goat reads and plans but changes nothing"}, commandPlan},
		{slashCommand{name: "codemode", usage: "/codemode [on|off]", description: "Toggle code mode: goat can batch tool calls in one run_code script"}, commandCodeMode},
		{slashCommand{name: "diff", usage: "/diff [staged]", description: "Show the uncommitted changes in the workspace's git repository"}, commandDiff},
		{slashCommand{name: "copy", usage: "/copy", description: "Copy the last reply to the clipboard"}, commandCopy},
		{slashCommand{name: "export", usage: "/export [file]", description: "Write the conversation to a Markdown file"}, commandExport},
		{slashCommand{name: "paste", usage: "/paste", description: "Attach the image on the clipboard to your next message (ctrl-v at the prompt)"}, commandPaste},
		{slashCommand{name: "output", usage: "/output [n]", description: "Show a tool call's full output (n=1 is the latest)"}, commandOutput},
		{slashCommand{name: "compact", usage: "/compact [focus]", description: "Summarize the conversation into a fresh, smaller context"}, commandCompact},
		{slashCommand{name: "effort", usage: "/effort [level]", description: "Pick how much the model reasons, or set a level"}, commandEffort},
		{slashCommand{name: "exit", usage: "/exit", description: "Exit the Goat", aliases: []string{"quit"}}, commandExit},
		{slashCommand{name: "help", usage: "/help", description: "List the commands and keys"}, commandHelp},
		{slashCommand{name: "history", usage: "/history", description: "Show the conversation history path"}, commandHistory},
		{slashCommand{name: "login", usage: "/login [provider]", description: "Save a provider's API key to auth.json and start using it", aliases: []string{"auth"}}, commandLogin},
		{slashCommand{name: "model", usage: "/model [name|list]", description: "Pick the model, or switch to one by name"}, commandModel},
		{slashCommand{name: "resume", usage: "/resume", description: "Swap back to the previous conversation"}, commandResume},
		{slashCommand{name: "retry", usage: "/retry", description: "Send the last prompt again"}, commandRetry},
		{slashCommand{name: "skill", usage: "/skill <name> [request]", description: "Load a skill and send the request with it"}, commandSkill},
		{slashCommand{name: "skills", usage: "/skills", description: "List the skills goat can load"}, commandSkills},
		{slashCommand{name: "status", usage: "/status", description: "Show the model, providers, context size and settings"}, commandStatus},
		{slashCommand{name: "theme", usage: "/theme [name]", description: "Pick the theme, or switch to a built-in one such as one-dark (saved in config.json)"}, commandTheme},
		{slashCommand{name: "tools", usage: "/tools", description: "List available tools"}, commandTools},
		{slashCommand{name: "undo", usage: "/undo [preview|skip]", description: "Undo the latest file change (/undo skip gives up on one that cannot be restored)"}, commandUndo},
		{slashCommand{name: "verify", usage: "/verify [command|run|off]", description: "Show or set the command goat runs to check a turn's changes (saved in config.json)"}, commandVerify},
	}

	commands = map[string]*cliCommand{}
	commandAliases = map[string]string{}
	for _, cmd := range list {
		commands[cmd.name] = cmd
		slashCommands[cmd.name] = cmd.slashCommand
		for _, alias := range cmd.aliases {
			commandAliases[alias] = cmd.name
		}
	}
}

func findCommand(name string) (*cliCommand, bool) {
	if canonical, ok := commandAliases[name]; ok {
		name = canonical
	}
	cmd, ok := commands[name]
	return cmd, ok
}

// bareWordCommands also run without a slash when typed alone. They are the commands
// goat had before slash commands; newer ones such as /clear, /model or /effort only run
// with the slash, so a one-word prompt like "clear" still reaches the model.
var bareWordCommands = map[string]bool{"compact": true, "exit": true, "quit": true, "help": true, "history": true, "reset": true, "resume": true, "status": true, "tools": true, "undo": true}

// lookupCommand returns the command a line of input asks for, or nil when the line is a
// prompt for the model. A command runs when it starts with a slash ("/undo"); the
// bare-word commands also run when they are the whole line ("undo"), so prompts such as
// "undo the refactor in foo.go" reach the model.
func lookupCommand(text string) (*cliCommand, []string, error) {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil, nil, nil
	}

	name := strings.ToLower(words[0])
	if strings.HasPrefix(name, "/") {
		if cmd, ok := findCommand(name[1:]); ok {
			return cmd, words[1:], nil
		}
		// "/tmp is full" is a prompt; only a lone unknown "/word" is a mistyped command.
		if len(words) == 1 && commandWordPattern.MatchString(name) {
			return nil, nil, fmt.Errorf("unknown command %s; type /help to list commands", words[0])
		}
		return nil, nil, nil
	}

	if len(words) == 1 && bareWordCommands[name] {
		if cmd, ok := findCommand(name); ok {
			return cmd, nil, nil
		}
	}
	return nil, nil, nil
}

func commandExit(ctx context.Context, c *config, args []string) error {
	return errExitRequested
}

func commandUndo(ctx context.Context, c *config, args []string) error {
	undo := workspace.UndoLastChange
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "skip":
			undo = workspace.SkipLastChange
		case "preview":
			undo = workspace.PreviewUndoLastChange
		default:
			return fmt.Errorf("unknown undo option %q; use /undo, /undo preview or /undo skip", args[0])
		}
	}

	message, err := undo()
	if err != nil {
		return err
	}
	fmt.Println(formatSuccess(message))
	return nil
}

func commandHistory(ctx context.Context, c *config, args []string) error {
	resolvedPath, relPath, err := workspace.ResolveStatePath(history.Path)
	if err != nil {
		return err
	}

	if info, err := os.Stat(resolvedPath); err == nil {
		fmt.Println(renderKeyValues([][2]string{{"Conversation history:", fmt.Sprintf("%s %s", textfmt.DisplayPath(relPath), style.Muted.Render(fmt.Sprintf("(%d bytes)", info.Size())))}}))
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	fmt.Println(renderKeyValues([][2]string{{"Conversation history:", textfmt.DisplayPath(relPath) + " " + style.Muted.Render("(not created yet)")}}))
	return nil
}

func commandRetry(ctx context.Context, c *config, args []string) error {
	if strings.TrimSpace(c.lastPrompt) == "" {
		return fmt.Errorf("there is no earlier prompt to retry")
	}
	fmt.Println(formatNotice("Retrying: " + textfmt.Truncate(c.lastPrompt, 120)))
	// The images that went with it go again.
	return runPromptWithImages(ctx, c, c.lastPrompt, c.lastImages)
}

func commandApprove(ctx context.Context, c *config, args []string) error {
	if c.approver == nil {
		return fmt.Errorf("command approval is not available")
	}
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "on", "yes", "true":
			c.approver.autoApprove.Store(true)
			c.approver.sessionAutoApprove.Store(true)
		case "off", "no", "false":
			c.approver.autoApprove.Store(false)
			c.approver.sessionAutoApprove.Store(false)
			// Asking again covers the subagents' commands too.
			c.agents.forgetAlways()
		default:
			return fmt.Errorf("use /approve on or /approve off")
		}
	}
	if c.approver.autoApprove.Load() {
		message := "run_bash commands run without asking "
		if style.Enabled() {
			message = formatWarning(message)
		}
		fmt.Println(message + style.Muted.Render("(/approve off to ask again)."))
	} else {
		fmt.Println(formatSuccess("run_bash asks before every command ") + style.Muted.Render("(/approve on to stop asking for this session)."))
	}
	return nil
}

// pickModel resolves a number from the last listing, or a model name.
// commandArgumentCompletions suggests values for the first argument of /effort, /model,
// /approve and /undo in the command menu.
func commandArgumentCompletions(c *config) func(command, partial string) []completion {
	return func(command, partial string) []completion {
		var items []completion
		add := func(value, description string) {
			if strings.HasPrefix(strings.ToLower(value), strings.ToLower(partial)) {
				items = append(items, completion{display: value, description: description, text: "/" + command + " " + value, argument: true})
			}
		}
		switch command {
		case "skill":
			found, _ := skills.Discover(skills.Roots())
			for _, skill := range found {
				add(skill.Name, skill.Description)
			}
		case "effort":
			for _, option := range effortOptions(c) {
				description := option.hint
				if option.current {
					description = "current · " + description
				}
				add(option.label, description)
			}
		case "model":
			for _, choice := range provider.ModelChoices(c.model, nil) {
				description := choice.Provider
				if hint := modelHints[choice.ID]; hint != "" {
					description += " · " + hint
				}
				if choice == c.model {
					description = "current · " + description
				}
				// A bare ID that would resolve elsewhere, such as an entry's gpt-oss:20b
				// or a model two entries list, keeps its provider.
				value := choice.ID
				if resolved, err := provider.ResolveModel(value); err != nil || resolved != choice {
					value = choice.String()
				}
				if strings.HasPrefix(strings.ToLower(choice.ID), strings.ToLower(partial)) || strings.HasPrefix(strings.ToLower(value), strings.ToLower(partial)) {
					items = append(items, completion{display: value, description: description, text: "/model " + value, argument: true})
				}
			}
			add("list", "every model the providers report")
		case "login":
			for _, name := range provider.Names {
				description := loginStatus(name)
				if label := provider.Label(name); label != name {
					description = label + " · " + description
				}
				add(name, description)
			}
		case "approve":
			add("on", "run commands without asking")
			add("off", "ask before each command")
		case "plan":
			add("on", "read and plan only")
			add("off", "allow changes again")
		case "codemode":
			add("on", "batch tool calls in run_code scripts")
			add("off", "call tools one at a time")
		case "undo":
			add("preview", "show what would be restored")
			add("skip", "give up on a change that cannot be restored")
		case "agents":
			agentCompletions(c, add)
		case "theme":
			for _, name := range style.BuiltinNames() {
				add(name, themeHints[name])
			}
		}
		return items
	}
}

// themeHints describe the built-in themes.
var themeHints = map[string]string{
	"default":  "black and white",
	"one-dark": "colors after Atom's One Dark",
}
