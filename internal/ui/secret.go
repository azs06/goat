package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/terminal"
	"github.com/azs06/goat/internal/textfmt"
)

// ReadSecret reads a line without showing it, such as an API key. It needs a terminal
// whose echo goat can turn off; elsewhere it refuses rather than show the key.
func ReadSecret(ctx context.Context, keys *LineReader, prompt string) (string, error) {
	resume := SuspendInputGuard()
	defer resume()
	restore, err := terminal.EnterCbreak()
	if err != nil {
		return "", fmt.Errorf("goat cannot hide what you type in this terminal, so it will not ask for the key; add it to %s instead", textfmt.DisplayPath(settings.AuthPath()))
	}
	defer restore()

	// The prompt gets its own line and only the short count below it is redrawn, so a
	// prompt wider than the terminal never wraps into the redraw. Plain output gets no
	// redraws at all.
	fmt.Println(prompt)
	show := func(count int) {
		if style.Enabled() {
			fmt.Print("\r\x1b[K" + style.Muted.Render(fmt.Sprintf("  [%d characters]", count)))
		}
	}
	show(0)
	secret, err := collectSecret(ctx, keys.readKey, show)
	if err == nil && drainInput(ctx, keys.readKey, secretDrainWait) {
		// More lines came right behind the first: a paste without bracketed paste.
		err = errSecretLines
	}
	fmt.Println()
	if err != nil {
		return "", err
	}
	return secret, nil
}

// collectSecret gathers keys up to Enter. Backspace and Ctrl-U edit; Esc and Ctrl-C
// cancel; escape sequences, such as arrows, and other control keys are ignored. A
// bracketed paste with a line break in it is read to its end and refused. shown is told
// how many characters there are after each change, never what they are.
func collectSecret(ctx context.Context, readKey func(context.Context) (string, error), shown func(count int)) (string, error) {
	var secret []rune
	pasting, lines := false, false
	for {
		key, err := readKey(ctx)
		if err != nil {
			return "", err
		}
		switch {
		case key == pasteStart:
			pasting = true
			continue
		case key == pasteEnd:
			pasting = false
			if lines {
				return "", errSecretLines
			}
			continue
		case pasting && (key == "\r" || key == "\n"):
			lines = true
			continue
		case lines:
			continue
		case key == "\r" || key == "\n":
			return strings.TrimSpace(string(secret)), nil
		case key == "\x1b" || key == "\x03" || key == "\x04":
			return "", ErrSecretCancelled
		case key == "\x7f" || key == "\x08":
			if len(secret) > 0 {
				secret = secret[:len(secret)-1]
			}
		case key == "\x15":
			secret = nil
		case strings.HasPrefix(key, "\x1b"):
			continue
		default:
			runes := []rune(key)
			if len(runes) != 1 || unicode.IsControl(runes[0]) {
				continue
			}
			secret = append(secret, runes[0])
		}
		shown(len(secret))
	}
}

// drainInput discards keys that arrive within wait of each other, as the rest of a
// paste does, and reports whether there were any.
func drainInput(ctx context.Context, readKey func(context.Context) (string, error), wait time.Duration) bool {
	drained := false
	for {
		waitCtx, cancel := context.WithTimeout(ctx, wait)
		_, err := readKey(waitCtx)
		cancel()
		if err != nil {
			return drained
		}
		drained = true
	}
}

// secretDrainWait is how long ReadSecret waits for the rest of a paste after Enter.
var secretDrainWait = 50 * time.Millisecond

var (
	// ErrSecretCancelled is Esc or Ctrl-C instead of a secret.
	ErrSecretCancelled = errors.New("cancelled")
	// errSecretLines is a paste of more than one line. The lines after the first would
	// otherwise be left for the prompt, and sent to the model.
	errSecretLines = errors.New("the pasted text has more than one line; paste just the key. Nothing was saved")
)
