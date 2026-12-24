package settings

import (
	"fmt"
	"os"
	"strings"

	"github.com/azs06/goat/internal/provider"
)

// CredentialOrigin says where a provider's credential came from, e.g.
// "OPENAI_API_KEY from ~/.config/goat/.env", or "" when it has none.
func CredentialOrigin(name string) string {
	source := provider.CredentialSource(name)
	if source == "" {
		return ""
	}
	if entry, ok := provider.LookupEntry(name); ok && provider.KeyCommands[source] != "" && envSources[source] != "" {
		return "key from " + envSources[source] + " in " + entry.Source
	}
	if source == provider.StoredSource {
		return "key from " + authOrigins[name]
	}
	return variableOrigin(source)
}

// EndpointNotices are the startup lines about providers whose base URL moves their
// requests: the base URLs goat refuses, and every host that is not the provider's own
// API, so a key never goes to a proxy without the user seeing where. An entry from
// providers.json is only mentioned when its key would go unencrypted.
func EndpointNotices() []string {
	var notices []string
	for _, name := range provider.Names {
		if provider.CredentialSource(name) == "" {
			continue
		}
		if notice := EndpointNotice(name); notice != "" {
			notices = append(notices, notice)
		}
	}
	return notices
}

// EndpointNotice is the line about where a provider's requests and key go, or "" when
// they go to the provider's own API.
func EndpointNotice(name string) string {
	endpoint, err := provider.ResolveEndpoint(name)
	if err != nil {
		return fmt.Sprintf("%s is unavailable: %v", name, err)
	}
	if _, isEntry := provider.LookupEntry(name); isEntry {
		// The user wrote the entry's URL into their own config, so only plain http
		// to another machine is worth a word at every start.
		if endpoint.Unencrypted {
			return fmt.Sprintf("%s sends its key to %s%s", name, endpoint.Origin(), UnencryptedNote(endpoint))
		}
		return ""
	}
	if endpoint.Custom {
		return fmt.Sprintf("%s requests go to %s (%s)%s", name, endpoint.Origin(), variableOrigin(provider.BaseURLVars[name]), UnencryptedNote(endpoint))
	}
	return ""
}

// UnencryptedNote is the warning after an endpoint whose requests go in plain text, or "".
func UnencryptedNote(endpoint provider.Endpoint) string {
	if endpoint.Unencrypted {
		return ", unencrypted: the key crosses the network in plain text"
	}
	return ""
}

// NoKeyMessage is the error for a start without a usable provider. Usually there are
// no credentials, but a key whose base URL goat refuses is named instead. It names the full
// path of the global file, and says the workspace's .env is not read, since keys left
// there from before are the likely mistake.
func NoKeyMessage() string {
	var refused []string
	for _, name := range provider.Names {
		if provider.CredentialSource(name) != "" {
			if err := provider.Unavailable(name); err != nil {
				refused = append(refused, err.Error())
			}
		}
	}
	if len(refused) > 0 {
		return "no provider can be used; " + strings.Join(refused, "; ")
	}
	// Entries from config.json say what each one is missing.
	var entries []string
	for _, name := range provider.Names {
		if entry, ok := provider.LookupEntry(name); ok && !entry.Preset {
			if err := provider.Unavailable(name); err != nil {
				entries = append(entries, err.Error())
			}
		}
	}
	if len(entries) > 0 {
		return "no provider can be used; " + strings.Join(entries, "; ")
	}
	message := "no API key found; set OPENAI_API_KEY, ANTHROPIC_API_KEY (or ANTHROPIC_AUTH_TOKEN) or DEEPSEEK_API_KEY in the environment"
	if auth := AuthPath(); auth != "" {
		message = "no API key found; run goat and type /login to add one, or add one to " + auth + `, such as {"openai": {"key": "sk-..."}}, or set OPENAI_API_KEY, ANTHROPIC_API_KEY (or ANTHROPIC_AUTH_TOKEN) or DEEPSEEK_API_KEY in the environment`
	}
	if info, err := os.Stat(".env"); err == nil && !info.IsDir() {
		message += " (goat does not read the .env in this folder: it belongs to the project)"
	}
	return message
}
