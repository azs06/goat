package textfmt

import (
	"fmt"
	"strings"
)

// Truncate cuts text to max characters, ending it in "..." when there is room.
func Truncate(text string, max int) string {
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	if max < 4 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

// OmitMiddleLines cuts text to its first and last lines, maxLines in all, with a line
// between them saying how many are missing.
func OmitMiddleLines(text string, maxLines int) string {
	if text == "" || maxLines <= 0 {
		return text
	}

	lines := strings.Split(text, "\n")
	if len(lines) <= maxLines {
		return text
	}

	headCount := maxLines / 2
	tailCount := maxLines - headCount
	if headCount == 0 || tailCount == 0 {
		return text
	}

	omitted := len(lines) - headCount - tailCount
	truncated := append([]string{}, lines[:headCount]...)
	truncated = append(truncated, fmt.Sprintf("[... %d line(s) omitted for token safety ...]", omitted))
	truncated = append(truncated, lines[len(lines)-tailCount:]...)
	return strings.Join(truncated, "\n")
}

// OmitMiddle cuts text to its first and last characters, maxChars in all, with a marker
// between them saying how many are missing.
func OmitMiddle(text string, maxChars int) string {
	runes := []rune(text)
	if maxChars <= 0 || len(runes) <= maxChars {
		return text
	}

	// Size the marker for the worst case; the real omitted count has no more digits.
	available := maxChars - len([]rune(charOmissionMarker(len(runes))))
	if maxChars < 80 || available < 2 {
		return string(runes[:maxChars])
	}

	headCount := available / 2
	tailCount := available - headCount
	return string(runes[:headCount]) + charOmissionMarker(len(runes)-headCount-tailCount) + string(runes[len(runes)-tailCount:])
}

func charOmissionMarker(omitted int) string {
	return fmt.Sprintf("\n[... %d character(s) omitted for token safety ...]\n", omitted)
}
