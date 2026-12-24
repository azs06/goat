package ui

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/workspace"
)

// Completion is one entry of the menu: a command, or a value for a command's argument.
// Display is what the menu shows; Text is what Tab and Enter put in the prompt.
type Completion struct {
	Display, Description, Text string
	// Argument is set for argument values, which Enter runs straight away.
	Argument bool
	// path is set for file path matches, which Enter and Tab put in the prompt without
	// sending it; cursor is where the cursor goes after.
	path   bool
	cursor int
}

// Command is a command as the prompt's menu and /help show it.
type Command struct {
	Name        string
	Usage       string
	Description string
	Aliases     []string
}

// Commands are goat's commands by name. The app fills it in from its command table,
// since running a command needs all of goat.
var Commands = map[string]Command{}

// FindCommand returns the command a name or an alias stands for.
func FindCommand(name string) (Command, bool) {
	if cmd, ok := Commands[name]; ok {
		return cmd, true
	}
	for _, cmd := range Commands {
		if slices.Contains(cmd.Aliases, name) {
			return cmd, true
		}
	}
	return Command{}, false
}

// ArgumentCompletions offers values, when it is set, for a command's first argument, such
// as the effort levels after "/effort ". It returns nil for commands without suggestions.
var ArgumentCompletions func(command, partial string) []Completion

// Completions lists what text could be completed to: after a slash, commands whose name
// starts with what follows it, then aliases whose command did not already match; after a
// command and a space, values for its first argument. Other text gets none.
func Completions(text string) []Completion {
	if !strings.HasPrefix(text, "/") {
		return nil
	}
	if name, partial, found := strings.Cut(text[1:], " "); found {
		cmd, ok := FindCommand(strings.ToLower(name))
		if !ok || ArgumentCompletions == nil || strings.ContainsFunc(partial, unicode.IsSpace) {
			return nil
		}
		return ArgumentCompletions(cmd.Name, partial)
	}
	if strings.ContainsFunc(text, unicode.IsSpace) {
		return nil
	}
	prefix := strings.ToLower(text[1:])

	aliased := map[string]string{}
	var matches []Completion
	for _, name := range slices.Sorted(maps.Keys(Commands)) {
		cmd := Commands[name]
		for _, alias := range cmd.Aliases {
			aliased[alias] = name
		}
		if strings.HasPrefix(name, prefix) {
			matches = append(matches, Completion{Display: "/" + name, Description: cmd.Description, Text: "/" + name})
		}
	}
	if prefix == "" {
		return matches
	}

	for _, alias := range slices.Sorted(maps.Keys(aliased)) {
		target := aliased[alias]
		if strings.HasPrefix(alias, prefix) && !strings.HasPrefix(target, prefix) {
			matches = append(matches, Completion{Display: "/" + alias, Description: "Same as /" + target, Text: "/" + alias})
		}
	}
	return matches
}

// maxCompletionRows is how many menu entries show at once; the list scrolls past it.
const maxCompletionRows = 6

// renderCompletionMenu draws the visible window of the menu, one line per entry, each
// fitting in width-1 cells.
func renderCompletionMenu(items []Completion, selected, width int) []string {
	start := 0
	if selected >= maxCompletionRows {
		start = selected - maxCompletionRows + 1
	}
	end := min(len(items), start+maxCompletionRows)

	nameWidth := 0
	for _, item := range items {
		nameWidth = max(nameWidth, style.VisibleWidth(item.Display))
	}

	available := width - 1
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		marker := "  "
		if i == selected {
			marker = style.Glyphs().Prompt + " "
		}
		head := style.TruncateToWidth(marker+style.PadRight(items[i].Display, nameWidth+2), available)
		description := style.TruncateToWidth(items[i].Description, available-style.VisibleWidth(head))
		if i == selected {
			lines = append(lines, style.Selected.Render(head)+style.Muted.Render(description))
		} else {
			lines = append(lines, style.Muted.Render(head)+style.Subtle.Render(description))
		}
	}
	return lines
}

// pathCompletions completes the word that ends at the cursor as a workspace path. It
// returns the matching entries, directories with a trailing slash, and the start of
// the word they replace. goat's state directory is never offered.
func pathCompletions(text []rune, pos int) (matches []string, wordStart int) {
	wordStart = pos
	for wordStart > 0 && !strings.ContainsRune(" \t\n\"'`(", text[wordStart-1]) {
		wordStart--
	}
	word := string(text[wordStart:pos])
	// "@path" mentions complete the same way.
	word = strings.TrimPrefix(word, "@")
	if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "~") || strings.Contains(word, "..") {
		return nil, wordStart
	}

	dir, base := filepath.Split(word)
	listDir := dir
	if listDir == "" {
		listDir = "."
	}
	if _, _, err := workspace.ResolvePath(listDir); err != nil && listDir != "." {
		return nil, wordStart
	}
	entries, err := os.ReadDir(listDir)
	if err != nil {
		return nil, wordStart
	}
	showHidden := strings.HasPrefix(base, ".")
	for _, entry := range entries {
		name := entry.Name()
		if workspace.IsStateDirName(name) || !strings.HasPrefix(strings.ToLower(name), strings.ToLower(base)) {
			continue
		}
		if strings.HasPrefix(name, ".") && !showHidden {
			continue
		}
		candidate := dir + name
		if entry.IsDir() {
			candidate += "/"
		}
		matches = append(matches, candidate)
	}
	sort.Strings(matches)
	if len(matches) > maxPathCompletions {
		matches = matches[:maxPathCompletions]
	}
	if strings.HasPrefix(string(text[wordStart:pos]), "@") {
		for i := range matches {
			matches[i] = "@" + matches[i]
		}
	}
	return matches, wordStart
}

// maxPathCompletions bounds the menu of path matches.
const maxPathCompletions = 50

// commonPrefix is the longest prefix every match shares, compared case-sensitively.
func commonPrefix(matches []string) string {
	if len(matches) == 0 {
		return ""
	}
	prefix := matches[0]
	for _, match := range matches[1:] {
		for !strings.HasPrefix(match, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	return prefix
}
