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
	"github.com/azs06/goat/internal/ui"
	"github.com/azs06/goat/internal/workspace"
)

// errExitRequested is how /exit ends the prompt loop.
var errExitRequested = errors.New("exit requested")

var commandWordPattern = regexp.MustCompile(`^/[a-z]+$`)

// cliCommand is a slash command and what it runs.
type cliCommand struct {
	ui.Command
	callback func(ctx context.Context, c *config, args []string) error
}

// commands is filled in init because commandHelp reads it.
var (
	commands       map[string]*cliCommand
	commandAliases map[string]string
)

func init() {
	list := []*cliCommand{
		{ui.Command{Name: "agents", Usage: "/agents [id|log id|stop id|dismiss id]", Description: "List the subagents; attach to one to watch it and send it messages (ctrl-g); works while goat is busy", Aliases: []string{"tasks"}}, commandAgents},
		{ui.Command{Name: "approve", Usage: "/approve [on|off]", Description: "Show or change whether run_bash commands run without asking"}, commandApprove},
		{ui.Command{Name: "clear", Usage: "/clear", Description: "Start a new conversation (the old one is kept for /resume)", Aliases: []string{"new", "reset"}}, commandClear},
		{ui.Command{Name: "ps", Usage: "/ps [stop n|all]", Description: "List the commands goat left running in the background, such as a dev server, and stop them", Aliases: []string{"jobs"}}, commandProcesses},
		{ui.Command{Name: "plan", Usage: "/plan [on|off]", Description: "Toggle plan mode: goat reads and plans but changes nothing"}, commandPlan},
		{ui.Command{Name: "codemode", Usage: "/codemode [on|off]", Description: "Toggle code mode: goat can batch tool calls in one run_code script"}, commandCodeMode},
		{ui.Command{Name: "diff", Usage: "/diff [staged]", Description: "Show the uncommitted changes in the workspace's git repository"}, commandDiff},
		{ui.Command{Name: "copy", Usage: "/copy", Description: "Copy the last reply to the clipboard"}, commandCopy},
		{ui.Command{Name: "export", Usage: "/export [file]", Description: "Write the conversation to a Markdown file"}, commandExport},
		{ui.Command{Name: "paste", Usage: "/paste", Description: "Attach the image on the clipboard to your next message (ctrl-v at the prompt)"}, commandPaste},
		{ui.Command{Name: "output", Usage: "/output [n]", Description: "Show a tool call's full output (n=1 is the latest)"}, commandOutput},
		{ui.Command{Name: "compact", Usage: "/compact [focus]", Description: "Summarize the conversation into a fresh, smaller context"}, commandCompact},
		{ui.Command{Name: "effort", Usage: "/effort [level]", Description: "Pick how much the model reasons, or set a level"}, commandEffort},
		{ui.Command{Name: "exit", Usage: "/exit", Description: "Exit the Goat", Aliases: []string{"quit"}}, commandExit},
		{ui.Command{Name: "help", Usage: "/help", Description: "List the commands and keys"}, commandHelp},
		{ui.Command{Name: "history", Usage: "/history", Description: "Show the conversation history path"}, commandHistory},
		{ui.Command{Name: "login", Usage: "/login [provider]", Description: "Save a provider's API key to auth.json and start using it", Aliases: []string{"auth"}}, commandLogin},
		{ui.Command{Name: "model", Usage: "/model [name|list]", Description: "Pick the model, or switch to one by name"}, commandModel},
		{ui.Command{Name: "resume", Usage: "/resume", Description: "Swap back to the previous conversation"}, commandResume},
		{ui.Command{Name: "retry", Usage: "/retry", Description: "Send the last prompt again"}, commandRetry},
		{ui.Command{Name: "skill", Usage: "/skill <name> [request]", Description: "Load a skill and send the request with it"}, commandSkill},
		{ui.Command{Name: "skills", Usage: "/skills", Description: "List the skills goat can load"}, commandSkills},
		{ui.Command{Name: "status", Usage: "/status", Description: "Show the model, providers, context size and settings"}, commandStatus},
		{ui.Command{Name: "theme", Usage: "/theme [name]", Description: "Pick the theme, or switch to a built-in one such as one-dark (saved in config.json)"}, commandTheme},
		{ui.Command{Name: "tools", Usage: "/tools", Description: "List available tools"}, commandTools},
		{ui.Command{Name: "undo", Usage: "/undo [preview|skip]", Description: "Undo the latest file change (/undo skip gives up on one that cannot be restored)"}, commandUndo},
		{ui.Command{Name: "verify", Usage: "/verify [command|run|off]", Description: "Show or set the command goat runs to check a turn's changes (saved in config.json)"}, commandVerify},
	}

	commands = map[string]*cliCommand{}
	commandAliases = map[string]string{}
	for _, cmd := range list {
		commands[cmd.Name] = cmd
		ui.Commands[cmd.Name] = cmd.Command
		for _, alias := range cmd.Aliases {
			commandAliases[alias] = cmd.Name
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
	fmt.Println(ui.FormatSuccess(message))
	return nil
}

func commandHistory(ctx context.Context, c *config, args []string) error {
	resolvedPath, relPath, err := workspace.ResolveStatePath(history.Path)
	if err != nil {
		return err
	}

	if info, err := os.Stat(resolvedPath); err == nil {
		fmt.Println(ui.RenderKeyValues([][2]string{{"Conversation history:", fmt.Sprintf("%s %s", textfmt.DisplayPath(relPath), style.Muted.Render(fmt.Sprintf("(%d bytes)", info.Size())))}}))
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}

	fmt.Println(ui.RenderKeyValues([][2]string{{"Conversation history:", textfmt.DisplayPath(relPath) + " " + style.Muted.Render("(not created yet)")}}))
	return nil
}

func commandRetry(ctx context.Context, c *config, args []string) error {
	if strings.TrimSpace(c.lastPrompt) == "" {
		return fmt.Errorf("there is no earlier prompt to retry")
	}
	fmt.Println(ui.FormatNotice("Retrying: " + textfmt.Truncate(c.lastPrompt, 120)))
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
			c.approver.AutoApprove.Store(true)
			c.approver.SessionAutoApprove.Store(true)
		case "off", "no", "false":
			c.approver.AutoApprove.Store(false)
			c.approver.SessionAutoApprove.Store(false)
			// Asking again covers the subagents' commands too.
			c.agents.forgetAlways()
		default:
			return fmt.Errorf("use /approve on or /approve off")
		}
	}
	if c.approver.AutoApprove.Load() {
		message := "run_bash commands run without asking "
		if style.Enabled() {
			message = ui.FormatWarning(message)
		}
		fmt.Println(message + style.Muted.Render("(/approve off to ask again)."))
	} else {
		fmt.Println(ui.FormatSuccess("run_bash asks before every command ") + style.Muted.Render("(/approve on to stop asking for this session)."))
	}
	return nil
}

// pickModel resolves a number from the last listing, or a model name.
// commandArgumentCompletions suggests values for the first argument of /effort, /model,
// /approve and /undo in the command menu.
func commandArgumentCompletions(c *config) func(command, partial string) []ui.Completion {
	return func(command, partial string) []ui.Completion {
		var items []ui.Completion
		add := func(value, description string) {
			if strings.HasPrefix(strings.ToLower(value), strings.ToLower(partial)) {
				items = append(items, ui.Completion{Display: value, Description: description, Text: "/" + command + " " + value, Argument: true})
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
				description := option.Hint
				if option.Current {
					description = "current · " + description
				}
				add(option.Label, description)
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
					items = append(items, ui.Completion{Display: value, Description: description, Text: "/model " + value, Argument: true})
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
				add(name, ui.ThemeHints[name])
			}
		}
		return items
	}
}
