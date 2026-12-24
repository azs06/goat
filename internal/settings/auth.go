package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/azs06/goat/internal/jsonfile"
	"github.com/azs06/goat/internal/provider"
	"github.com/azs06/goat/internal/textfmt"
)

// authCommands are auth.json's key_command values, by provider.
var authCommands = map[string]string{}

// authSettled are the providers auth.json supplies, so the global .env is not used for
// them.
var authSettled = map[string]bool{}

// authOrigins say where each stored key came from, for /status.
var authOrigins = map[string]string{}

// authFields are what a provider's entry in auth.json may hold: exactly one of them.
var authFields = []string{"key", "auth_token", "key_command"}

// loadAuthFile reads auth.json: each provider's key goes into goat's memory, never the
// environment, unless the shell already supplies that provider. A key_command is run by
// runKeyCommands. Errors name the file and line and never quote it.
func loadAuthFile() (warnings []string, err error) {
	path := AuthPath()
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return []string{fmt.Sprintf("skipping %s: %v", textfmt.DisplayPath(path), err)}, nil
	}
	if warning := sharedFileWarning(path); warning != "" {
		warnings = append(warnings, warning)
	}
	more, err := applyAuth(data, textfmt.DisplayPath(path))
	if err != nil {
		return warnings, fmt.Errorf("%s: %w", textfmt.DisplayPath(path), err)
	}
	return append(warnings, more...), nil
}

// applyAuth parses auth.json and stores its keys. source names the file for /status.
func applyAuth(data []byte, source string) (warnings []string, err error) {
	fields, err := jsonfile.Object(data, `auth.json must be a JSON object such as {"openai": {"key": "sk-..."}}`)
	if err != nil {
		return nil, err
	}
	for _, field := range fields {
		fail := func(message string) error { return &jsonfile.Error{Line: field.Line, Message: message} }
		name := field.Name
		if strings.HasPrefix(name, "$") {
			continue
		}
		if !slices.Contains(provider.Names, name) {
			// An entry may have been removed from config.json; its key does no harm.
			warnings = append(warnings, fmt.Sprintf("%s line %d: %s is not a provider; it is ignored", source, field.Line, jsonfile.Quote(name, "the name")))
			continue
		}
		credential := map[string]string{}
		var key string
		if json.Unmarshal(field.Value, &key) == nil {
			// "openai": "sk-..." is short for "openai": {"key": "sk-..."}.
			credential["key"] = key
		} else {
			members, err := jsonfile.Object(field.Value, name+` must be an object such as {"key": "..."} or {"key_command": "..."}`)
			if err != nil {
				var fileErr *jsonfile.Error
				if errors.As(err, &fileErr) {
					return nil, fail(fileErr.Message)
				}
				return nil, fail(err.Error())
			}
			for _, member := range members {
				if !slices.Contains(authFields, member.Name) {
					return nil, fail(fmt.Sprintf("%s has %s; it takes one of %s", name, jsonfile.Quote(member.Name, "an unknown field"), strings.Join(authFields, ", ")))
				}
				var value string
				if json.Unmarshal(member.Value, &value) != nil {
					return nil, fail(name + "." + member.Name + " must be a string")
				}
				credential[member.Name] = value
			}
		}
		if len(credential) != 1 {
			return nil, fail(name + " needs exactly one of " + strings.Join(authFields, ", "))
		}
		for kind, value := range credential {
			value = strings.TrimSpace(value)
			if value == "" {
				return nil, fail(name + "." + kind + " is empty")
			}
			if kind == "auth_token" && name != provider.Anthropic {
				return nil, fail("auth_token is only for anthropic; use key")
			}
			if shellSettles(name) {
				continue
			}
			authSettled[name] = true
			provider.NameInAuth(name)
			switch kind {
			case "key_command":
				authCommands[name] = value
			default:
				provider.StoreKey(name, value, kind == "auth_token")
				authOrigins[name] = source
			}
		}
	}
	return warnings, nil
}

// shellSettles reports a provider whose credential, or a command for it, the shell sets.
func shellSettles(name string) bool {
	for _, variable := range provider.CredentialVars[name] {
		if strings.TrimSpace(os.Getenv(variable)) != "" || strings.TrimSpace(os.Getenv(variable+"_COMMAND")) != "" {
			return true
		}
	}
	return false
}

// shellCredential is the provider's credential variable the shell sets, directly or as
// a _COMMAND, which keeps auth.json from being used for it; "" when there is none. The
// files goat loaded record the variables they set, so theirs are not the shell's.
func shellCredential(name string) string {
	for _, variable := range provider.CredentialVars[name] {
		if SetInShell(variable) {
			return variable
		}
		if command := variable + "_COMMAND"; SetInShell(command) {
			return command
		}
	}
	return ""
}

// UseKey starts using a key just saved in auth.json, as the next start would. It returns
// the shell variable that wins over the key instead, if there is one.
func UseKey(name, key string) string {
	if variable := shellCredential(name); variable != "" {
		return variable
	}
	provider.StoreKey(name, key, false)
	provider.NameInAuth(name)
	authSettled[name] = true
	authOrigins[name] = textfmt.DisplayPath(AuthPath())
	delete(authCommands, name)
	return ""
}

// AuthEntryKind is what auth.json holds for a provider now: "key", "auth_token",
// "key_command", or "" when it has nothing for it or there is no file.
func AuthEntryKind(path, name string) (string, error) {
	fields, err := readAuthFields(path)
	if err != nil {
		return "", err
	}
	for _, field := range fields {
		if field.Name != name {
			continue
		}
		var members map[string]json.RawMessage
		if json.Unmarshal(field.Value, &members) != nil {
			return "key", nil
		}
		for _, kind := range authFields {
			if _, ok := members[kind]; ok {
				return kind, nil
			}
		}
	}
	return "", nil
}

// readAuthFields reads auth.json's top-level fields, in order. A missing or empty file
// has none. Errors never quote the file.
func readAuthFields(path string) ([]jsonfile.Field, error) {
	return readJSONFields(path, "auth.json")
}

// WriteAuthKey sets a provider's key in auth.json and keeps everything else in it. The
// file is readable only by the user.
func WriteAuthKey(path, name, key string) error {
	var value bytes.Buffer
	encoder := json.NewEncoder(&value)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(map[string]string{"key": key}); err != nil {
		return err
	}
	return writeJSONField(path, "auth.json", name, bytes.TrimSpace(value.Bytes()), 0o600)
}
