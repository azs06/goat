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
	"github.com/azs06/goat/internal/textfmt"
	"github.com/azs06/goat/internal/ui"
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
				fmt.Println(ui.FormatNotice("Nothing changed."))
			}
			return err
		}
		name = picked
	}
	label := provider.Label(name)
	// Where the key will go, before it is typed: a keyless start printed no notices.
	if notice := settings.EndpointNotice(name); notice != "" {
		fmt.Println(ui.FormatWarning(notice))
	}

	if ok, err := pickLoginMethod(ctx, c, name); err != nil || !ok {
		if err == nil {
			fmt.Println(ui.FormatNotice("Nothing changed."))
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
			fmt.Println(ui.FormatNotice("Nothing changed."))
			return nil
		}
	}

	key, err := ui.ReadSecret(ctx, c.input, label+" API key (hidden; Enter saves, Esc cancels): ")
	if errors.Is(err, ui.ErrSecretCancelled) || err == nil && key == "" {
		fmt.Println(ui.FormatNotice("Nothing saved."))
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
	fmt.Println(ui.FormatSuccess(fmt.Sprintf("Saved the %s key to %s, which only you can read.", label, textfmt.DisplayPath(path))))
	if variable := applyLogin(c, name, key); variable != "" {
		fmt.Println(ui.FormatWarning(fmt.Sprintf("%s is set in your shell, and the shell wins over auth.json; unset it to use the saved key.", variable)))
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
	options := make([]ui.Option, 0, len(names))
	for _, name := range names {
		hint := loginStatus(name)
		if label := provider.Label(name); label != name {
			hint = name + " · " + hint
		}
		options = append(options, ui.Option{Label: provider.Label(name), Hint: hint, Group: loginGroup(name), Current: name == c.model.Provider})
	}
	chosen, err := ui.Select(ctx, c.keys(), "Log in to a provider", options)
	if !errors.Is(err, ui.ErrSelectorUnavailable) {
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
	options := []ui.Option{
		{Label: "API key", Hint: "paste a key from " + label + "'s console"},
		{Label: "Sign in with your " + account, Hint: "not available yet", Disabled: true},
	}
	chosen, err := ui.Select(ctx, c.keys(), "Sign in to "+label+" with", options)
	if errors.Is(err, ui.ErrSelectorUnavailable) {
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
		fmt.Println(ui.FormatWarning(err.Error()))
		return nil
	}
	ui.StartSpinner("Checking the key")
	listCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	models, err := p.ListModels(listCtx)
	cancel()
	ui.StopSpinner()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// Some errors repeat the key; it is cut out before the message is shortened, which
		// could leave a piece of it.
		message := textfmt.ShortError(errors.New(strings.ReplaceAll(err.Error(), key, "[key]")))
		fmt.Println(ui.FormatWarning(fmt.Sprintf("%s did not accept the key when goat listed its models: %s. Run /login again to replace it.", provider.Label(name), message)))
	} else {
		fmt.Println(ui.FormatNotice(fmt.Sprintf("The key works: %s lists %d models.", provider.Label(name), len(models))))
	}
	if !c.model.IsZero() {
		return nil
	}

	if model := provider.DefaultModel(); !model.IsZero() {
		return switchModel(ctx, c, model.String())
	}
	if len(models) > 0 {
		picked, err := pickModelInteractive(ctx, c, provider.ModelChoices(c.model, map[string][]string{name: models}), false)
		if !errors.Is(err, ui.ErrSelectorUnavailable) {
			if err != nil || picked.IsZero() {
				return err
			}
			return switchModel(ctx, c, picked.String())
		}
	}
	fmt.Println(ui.FormatNotice("Pick a model with /model."))
	return nil
}
