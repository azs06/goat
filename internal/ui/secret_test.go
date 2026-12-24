package ui

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCollectSecret(t *testing.T) {
	var counts []int
	shown := func(count int) { counts = append(counts, count) }
	secret, err := collectSecret(context.Background(), keyFeed("x", "\x15", "\x1b[200~", "s", "k", "-", "\x1b[D", "\x01", "1", "2", "\x7f", "\x1b[201~", "\r"), shown)
	if err != nil || secret != "sk-1" {
		t.Fatalf("got %q, %v", secret, err)
	}
	if want := []int{1, 0, 1, 2, 3, 4, 5, 4}; !slices.Equal(counts, want) {
		t.Fatalf("counts %v, want %v", counts, want)
	}

	for _, key := range []string{"\x1b", "\x03", "\x04"} {
		if _, err := collectSecret(context.Background(), keyFeed("a", key), shown); err != ErrSecretCancelled {
			t.Fatalf("%q: got %v", key, err)
		}
	}
	if _, err := collectSecret(context.Background(), keyFeed("a"), shown); err != io.EOF {
		t.Fatalf("got %v", err)
	}
}

func TestCollectSecretRefusesAMultiLinePaste(t *testing.T) {
	reader := NewLineReader(strings.NewReader("\x1b[200~sk-ONE\rsk-TWO\r\x1b[201~next"))
	if _, err := collectSecret(context.Background(), reader.readKey, func(int) {}); err != errSecretLines {
		t.Fatalf("got %v", err)
	}
	// Nothing of the paste is left for the prompt.
	if line, _ := reader.ReadLine(context.Background()); line != "next" {
		t.Fatalf("left %q", line)
	}

	// Without bracketed paste, the lines behind the first arrive at once and are drained.
	reader = NewLineReader(strings.NewReader("sk-ONE\rsk-TWO\r"))
	if secret, err := collectSecret(context.Background(), reader.readKey, func(int) {}); err != nil || secret != "sk-ONE" {
		t.Fatalf("got %q, %v", secret, err)
	}
	if !drainInput(context.Background(), reader.readKey, 50*time.Millisecond) {
		t.Fatal("expected the rest of the paste to be drained")
	}
	if drainInput(context.Background(), reader.readKey, 10*time.Millisecond) {
		t.Fatal("nothing should be left")
	}
}

// keyFeed returns keys one at a time, then io.EOF.
func keyFeed(keys ...string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) {
		if len(keys) == 0 {
			return "", io.EOF
		}
		key := keys[0]
		keys = keys[1:]
		return key, nil
	}
}
