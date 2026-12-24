package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/settings"
	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/terminal"
	"github.com/azs06/goat/internal/textfmt"
)

// /login saves a provider's API key to auth.json and starts using it at once. For the
// few providers that let people sign in with an account instead, that choice is listed
// but not available yet.

// keylessNotice is shown when goat starts with no provider it can use.
func keylessNotice() string {
	return "No provider has a key yet. Type /login to add one."
}

// loginInstructions say how to add a key without /login, which needs a terminal.
func loginInstructions() string {
	return fmt.Sprintf(`/login needs an interactive terminal. Instead, add the key to %s, such as {"openai": {"key": "sk-..."}}, and start goat again.`, textfmt.DisplayPath(settings.AuthPath()))
}

func commandLogin(ctx context.Context, c *config, args []string) error {
	if len(args) > 1 {
		return errors.New("usage: /login [provider]")
	}
	if err := c.refuseWhileAgentsRun(); err != nil {
		return err
	}
	if c.input == nil || !c.interactive {
		fmt.Println(loginInstructions())
		return nil
	}
	path := settings.AuthPath()
	if path == "" {
		return errors.New("goat has no config directory to keep auth.json in; set HOME or XDG_CONFIG_HOME")
	}

	var name string
	if len(args) == 1 {
		name = strings.ToLower(strings.TrimSpace(args[0]))
		if !isProviderName(name) {
			return fmt.Errorf("there is no provider named %s; the providers are %s", args[0], strings.Join(provider.Names, ", "))
		}
	} else {
		picked, err := pickLoginProvider(ctx, c)
		if err != nil || picked == "" {
			if err == nil {
				fmt.Println(formatNotice("Nothing changed."))
			}
			return err
		}
		name = picked
	}
	label := provider.Label(name)
	// Where the key will go, before it is typed: a keyless start printed no notices.
	if notice := settings.EndpointNotice(name); notice != "" {
		fmt.Println(formatWarning(notice))
	}

	if ok, err := pickLoginMethod(ctx, c, name); err != nil || !ok {
		if err == nil {
			fmt.Println(formatNotice("Nothing changed."))
		}
		return err
	}

	previous, err := settings.AuthEntryKind(path, name)
	if err != nil {
		return err
	}
	if previous == "key_command" || previous == "auth_token" {
		answer, err := c.ask(ctx, fmt.Sprintf("%s has a %s in %s; replace it with an API key? [y/N] ", label, previous, textfmt.DisplayPath(path)))
		if err != nil {
			return err
		}
		if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
			fmt.Println(formatNotice("Nothing changed."))
			return nil
		}
	}

	key, err := readSecret(ctx, c.input, label+" API key (hidden; Enter saves, Esc cancels): ")
	if errors.Is(err, errSecretCancelled) || err == nil && key == "" {
		fmt.Println(formatNotice("Nothing saved."))
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkAPIKey(key); err != nil {
		return err
	}

	if err := settings.WriteAuthKey(path, name, key); err != nil {
		return err
	}
	fmt.Println(formatSuccess(fmt.Sprintf("Saved the %s key to %s, which only you can read.", label, textfmt.DisplayPath(path))))
	if variable := applyLogin(c, name, key); variable != "" {
		fmt.Println(formatWarning(fmt.Sprintf("%s is set in your shell, and the shell wins over auth.json; unset it to use the saved key.", variable)))
		return nil
	}
	return checkLogin(ctx, c, name, key)
}

func isProviderName(name string) bool {
	for _, known := range provider.Names {
		if known == name {
			return true
		}
	}
	return false
}

// loginGroup is the heading a provider is listed under in /login.
func loginGroup(name string) string {
	entry, isEntry := provider.LookupEntry(name)
	switch {
	case !isEntry:
		return "Providers"
	case entry.Preset:
		return "More providers"
	default:
		return "Your providers (" + filepath.Base(entry.Source) + ")"
	}
}

// loginStatus says whether a provider has a key now, for /login's list.
func loginStatus(name string) string {
	if origin := settings.CredentialOrigin(name); origin != "" {
		return origin
	}
	if entry, ok := provider.LookupEntry(name); ok && entry.Keyless() && provider.Available(name) {
		return "needs no key"
	}
	return "no key"
}

// pickLoginProvider asks which provider to save a key for. It returns "" when the user
// cancels.
func pickLoginProvider(ctx context.Context, c *config) (string, error) {
	names := provider.Names
	options := make([]selectOption, 0, len(names))
	for _, name := range names {
		hint := loginStatus(name)
		if label := provider.Label(name); label != name {
			hint = name + " · " + hint
		}
		options = append(options, selectOption{label: provider.Label(name), hint: hint, group: loginGroup(name), current: name == c.model.Provider})
	}
	chosen, err := selectOptionInteractive(ctx, c.keys(), "Log in to a provider", options)
	if !errors.Is(err, errSelectorUnavailable) {
		if err != nil || chosen < 0 {
			return "", err
		}
		return names[chosen], nil
	}

	fmt.Println(style.Strong.Render("Providers"))
	for i, name := range names {
		fmt.Printf("  %2d. %s %s\n", i+1, provider.Label(name), style.Muted.Render("("+name+", "+loginStatus(name)+")"))
	}
	answer, err := c.ask(ctx, "Log in to which provider? (number or name, Enter cancels): ")
	if err != nil || answer == "" {
		return "", nil
	}
	if number, err := strconv.Atoi(answer); err == nil {
		if number < 1 || number > len(names) {
			return "", fmt.Errorf("pick a number from 1 to %d", len(names))
		}
		return names[number-1], nil
	}
	if name := strings.ToLower(answer); isProviderName(name) {
		return name, nil
	}
	return "", fmt.Errorf("there is no provider named %s", answer)
}

// pickLoginMethod asks how to sign in, for a provider that has an account to sign in
// with; the others take only an API key, so nothing is asked. Only an API key works for
// now. ok is false when the user cancels.
func pickLoginMethod(ctx context.Context, c *config, name string) (bool, error) {
	account := provider.SignIn(name)
	if account == "" {
		return true, nil
	}
	label := provider.Label(name)
	options := []selectOption{
		{label: "API key", hint: "paste a key from " + label + "'s console"},
		{label: "Sign in with your " + account, hint: "not available yet", disabled: true},
	}
	chosen, err := selectOptionInteractive(ctx, c.keys(), "Sign in to "+label+" with", options)
	if errors.Is(err, errSelectorUnavailable) {
		fmt.Println(style.Muted.Render("Signing in with an API key; signing in with your " + account + " is not available yet."))
		return true, nil
	}
	return chosen == 0, err
}

// checkAPIKey refuses what cannot be a key, without repeating it.
func checkAPIKey(key string) error {
	if strings.ContainsFunc(key, unicode.IsSpace) {
		return errors.New("that is not an API key: it has spaces in it; nothing was saved")
	}
	return nil
}

var (
	errSecretCancelled = errors.New("cancelled")
	// errSecretLines is a paste of more than one line. The lines after the first would
	// otherwise be left for the prompt, and sent to the model.
	errSecretLines = errors.New("the pasted text has more than one line; paste just the key. Nothing was saved")
)

// secretDrainWait is how long readSecret waits for the rest of a paste after Enter.
var secretDrainWait = 50 * time.Millisecond

// readSecret reads a line without showing it, such as an API key. It needs a terminal
// whose echo goat can turn off; elsewhere it refuses rather than show the key.
func readSecret(ctx context.Context, keys *lineReader, prompt string) (string, error) {
	resume := suspendInputGuard()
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
			return "", errSecretCancelled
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

// applyLogin starts using a key /login saved. It returns the shell variable that wins
// over the key instead, if there is one.
func applyLogin(c *config, name, key string) string {
	if variable := settings.UseKey(name, key); variable != "" {
		return variable
	}
	// Clients made with the old key, including entries that share it, are made again.
	c.forgetProviders(func(cached string) bool {
		return cached == name || sharesCredential(cached, name)
	})
	return ""
}

func sharesCredential(a, b string) bool {
	for _, x := range provider.CredentialVars[a] {
		for _, y := range provider.CredentialVars[b] {
			if x == y {
				return true
			}
		}
	}
	return false
}

// checkLogin asks the provider for its models with the new key, says whether that
// worked, and picks a model when goat has none.
func checkLogin(ctx context.Context, c *config, name, key string) error {
	p, err := c.provider(name)
	if err != nil {
		fmt.Println(formatWarning(err.Error()))
		return nil
	}
	startSpinner("Checking the key")
	listCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	models, err := p.ListModels(listCtx)
	cancel()
	stopSpinner()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// Some errors repeat the key; it is cut out before the message is shortened, which
		// could leave a piece of it.
		message := textfmt.ShortError(errors.New(strings.ReplaceAll(err.Error(), key, "[key]")))
		fmt.Println(formatWarning(fmt.Sprintf("%s did not accept the key when goat listed its models: %s. Run /login again to replace it.", provider.Label(name), message)))
	} else {
		fmt.Println(formatNotice(fmt.Sprintf("The key works: %s lists %d models.", provider.Label(name), len(models))))
	}
	if !c.model.IsZero() {
		return nil
	}

	if model := provider.DefaultModel(); !model.IsZero() {
		return switchModel(ctx, c, model.String())
	}
	if len(models) > 0 {
		picked, err := pickModelInteractive(ctx, c, provider.ModelChoices(c.model, map[string][]string{name: models}), false)
		if !errors.Is(err, errSelectorUnavailable) {
			if err != nil || picked.IsZero() {
				return err
			}
			return switchModel(ctx, c, picked.String())
		}
	}
	fmt.Println(formatNotice("Pick a model with /model."))
	return nil
}
