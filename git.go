package main

import (
	"strings"

	"github.com/azs06/goat/internal/style"
)

// renderGitDiffLine styles one line of git diff output with the diff roles.
func renderGitDiffLine(line string) string {
	switch {
	case strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"), strings.HasPrefix(line, "diff --git"), strings.HasPrefix(line, "index "):
		return style.Strong.Render(line)
	case strings.HasPrefix(line, "@@"):
		return style.Subtle.Render(line)
	case strings.HasPrefix(line, "+"):
		return style.DiffAdded.Render(line)
	case strings.HasPrefix(line, "-"):
		return style.DiffRemoved.Render(line)
	default:
		return style.Muted.Render(line)
	}
}
