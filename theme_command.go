package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/azs06/goat/internal/style"
	"github.com/azs06/goat/internal/ui"
)

// commandTheme switches theme and saves the choice in config.json: /theme <name> for a
// built-in theme, or /theme alone to pick one with the arrow keys. Without a terminal
// to pick on, /theme reloads the configured theme and lists the built-in ones.
func commandTheme(ctx context.Context, c *config, args []string) error {
	if err := c.refuseWhileAgentsRun(); err != nil {
		return err
	}
	if len(args) > 0 {
		// "/theme one dark" names one theme.
		wanted := strings.Join(args, " ")
		name, ok := style.BuiltinName(wanted)
		if !ok {
			if suggestion, ok := style.SuggestBuiltin(wanted); ok {
				return fmt.Errorf("there is no built-in theme %q; did you mean %s? The built-in themes are %s", wanted, suggestion, strings.Join(style.BuiltinNames(), ", "))
			}
			return fmt.Errorf("there is no built-in theme %q; the built-in themes are %s", wanted, strings.Join(style.BuiltinNames(), ", "))
		}
		return ui.SwitchTheme(name)
	}

	options, values := ui.ThemeOptions()
	chosen, err := ui.Select(ctx, c.keys(), "Theme", options)
	switch {
	case errors.Is(err, ui.ErrSelectorUnavailable):
		return ui.ReloadTheme()
	case err != nil:
		return err
	case chosen < 0:
		fmt.Println(ui.FormatNotice("Keeping the " + ui.ThemeLabel(ui.CurrentThemeSetting()) + "."))
		return nil
	default:
		return ui.SwitchTheme(values[chosen])
	}
}
