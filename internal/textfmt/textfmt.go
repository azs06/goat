// Package textfmt has small helpers that shorten and format text for the terminal and
// for the model. They only work on strings: styling is package style's.
package textfmt

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// OneLine collapses whitespace runs, including newlines, to single spaces.
func OneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// Indent puts prefix before every line of text.
func Indent(text, prefix string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

// JoinNonEmpty joins a and b with a blank line, or returns the one that is not empty.
func JoinNonEmpty(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "\n\n" + b
}

// FirstSentence returns text up to and including its first ". ", or all of it.
func FirstSentence(text string) string {
	if i := strings.Index(text, ". "); i >= 0 {
		return text[:i+1]
	}
	return text
}

// EscapeControls makes terminal control characters visible, so a command cannot use
// escape sequences or carriage returns to disguise itself in the approval prompt.
func EscapeControls(text string) string {
	var builder strings.Builder
	for _, r := range text {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			builder.WriteRune(r)
			continue
		}
		fmt.Fprintf(&builder, "\\x%02x", r)
	}
	return builder.String()
}

// CountLines counts the lines of text; a newline at the end does not start another.
func CountLines(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
}

// Plural is n of a noun, such as "1 entry" or "3 entries".
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	if strings.HasSuffix(noun, "y") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(noun, "y"))
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// ShortError is the first line of an error, cut to a length that fits a warning.
func ShortError(err error) string {
	message := err.Error()
	if line, _, found := strings.Cut(message, "\n"); found {
		message = line
	}
	return Truncate(message, 200)
}

// ShortenHome replaces the home directory prefix of path with "~".
func ShortenHome(path, home string) string {
	if home == "" || home == "/" {
		return path
	}
	home = strings.TrimSuffix(home, string(filepath.Separator))
	if path == home {
		return "~"
	}
	if strings.HasPrefix(path, home+string(filepath.Separator)) {
		return "~" + path[len(home):]
	}
	return path
}

// Elapsed renders a duration as "4s", "1m 12s" or "1h 3m".
func Elapsed(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// TokenCount renders a token count as "850" or "12k".
func TokenCount(tokens int64) string {
	if tokens < 1000 {
		return fmt.Sprintf("%d", tokens)
	}
	return fmt.Sprintf("%dk", int64(math.Round(float64(tokens)/1000)))
}
