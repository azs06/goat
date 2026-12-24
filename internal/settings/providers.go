package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
)

// providerEntriesPath is the providers.json in goat's config directory, or "" when there
// is no config directory. Like the global .env it is never read from the workspace: an
// entry decides where a key is sent.
func providerEntriesPath() string { return File("providers.json") }

// loadProviderEntries registers the providers config.json adds (fromConfig) and those
// in providers.json, the older file for them, then goat's presets, such as openrouter,
// that neither file replaces. A file goat cannot open is skipped with a
// warning; one it cannot parse stops goat, naming the file and line without quoting it.
// A provider both files define is a mistake too.
func loadProviderEntries(fromConfig []provider.Entry) (warnings []string, err error) {
	entries := fromConfig
	if path := providerEntriesPath(); path != "" {
		data, readErr := os.ReadFile(path)
		switch {
		case errors.Is(readErr, fs.ErrNotExist):
		case readErr != nil:
			warnings = append(warnings, fmt.Sprintf("skipping %s: %v", textfmt.DisplayPath(path), readErr))
		default:
			more, err := provider.ParseEntries(data)
			if err != nil {
				return warnings, fmt.Errorf("%s: %w", textfmt.DisplayPath(path), err)
			}
			for i := range more {
				more[i].Source = textfmt.DisplayPath(path)
			}
			for _, entry := range more {
				if slices.ContainsFunc(entries, func(e provider.Entry) bool { return e.Name == entry.Name }) {
					return warnings, fmt.Errorf("%s defines %s, which config.json's providers define too; keep one", textfmt.DisplayPath(path), entry.Name)
				}
			}
			entries = append(entries, more...)
		}
	}
	entries = append(entries, provider.PresetEntries(func(name string) bool {
		return slices.ContainsFunc(entries, func(e provider.Entry) bool { return e.Name == name })
	})...)
	provider.RegisterEntries(entries)
	return warnings, nil
}
