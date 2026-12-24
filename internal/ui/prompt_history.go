package ui

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/azs06/goat/internal/workspace"
)

// The prompts typed at the interactive prompt are kept in .goat/prompts.jsonl, one JSON
// string per line, so Up can bring them back in later sessions too.

const (
	promptHistoryPath = workspace.StateDirName + "/prompts.jsonl"
	// maxPromptHistory is how many past prompts Up can reach.
	maxPromptHistory = 1000
)

// LoadPromptHistory returns the saved prompts, oldest first. A missing or unreadable
// file is an empty history.
func LoadPromptHistory() []string {
	resolved, _, err := workspace.ResolveStatePath(promptHistoryPath)
	if err != nil {
		return nil
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil
	}
	defer file.Close()

	var prompts []string
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 1<<20)
	for scanner.Scan() {
		var prompt string
		if json.Unmarshal(scanner.Bytes(), &prompt) == nil && prompt != "" {
			prompts = append(prompts, prompt)
		}
	}
	if len(prompts) > maxPromptHistory {
		prompts = prompts[len(prompts)-maxPromptHistory:]
	}
	return prompts
}

// RememberPrompt adds prompt to history and the file, unless it repeats the last one.
func RememberPrompt(history []string, prompt string) []string {
	if strings.TrimSpace(prompt) == "" || (len(history) > 0 && history[len(history)-1] == prompt) {
		return history
	}
	history = append(history, prompt)
	if len(history) > maxPromptHistory {
		history = history[len(history)-maxPromptHistory:]
	}

	resolved, _, err := workspace.ResolveStatePath(promptHistoryPath)
	if err != nil {
		return history
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o700); err != nil {
		return history
	}
	encoded, err := json.Marshal(prompt)
	if err != nil {
		return history
	}
	file, err := os.OpenFile(resolved, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return history
	}
	defer file.Close()
	_, _ = file.Write(append(encoded, '\n'))
	return history
}
