package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/azs06/goat/internal/jsonfile"
	"github.com/azs06/goat/internal/textfmt"
)

// SaveConfigField sets one top-level field of config.json and keeps the others.
func SaveConfigField(name string, value json.RawMessage) error {
	return writeJSONField(ConfigPath(), "config.json", name, value, configFileMode())
}

// configFileMode keeps config.json's permissions when it exists.
func configFileMode() os.FileMode {
	if info, err := os.Stat(ConfigPath()); err == nil {
		return info.Mode().Perm()
	}
	return 0o644
}

// readJSONFields reads the top-level fields of a JSON object file, in order. A missing
// or empty file has none. Errors never quote the file, which may hold keys.
func readJSONFields(path, what string) ([]jsonfile.Field, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	fields, err := jsonfile.Object(data, what+" must be a JSON object")
	if err != nil {
		return nil, fmt.Errorf("%s: %w; fix it, then try again", textfmt.DisplayPath(path), err)
	}
	return fields, nil
}

// writeJSONField sets one top-level field of a JSON object file (auth.json, config.json)
// and keeps the others, in order. The file is replaced in one step with mode perm; a
// symbolic link, as from a dotfiles repository, is followed and its target replaced.
func writeJSONField(path, what, name string, value json.RawMessage, perm os.FileMode) error {
	path, err := followLinks(path)
	if err != nil {
		return err
	}
	fields, err := readJSONFields(path, what)
	if err != nil {
		return err
	}

	entry := jsonfile.Field{Name: name, Value: value}
	replaced := false
	for i := range fields {
		if fields[i].Name == name {
			fields[i], replaced = entry, true
		}
	}
	if !replaced {
		fields = append(fields, entry)
	}

	var out bytes.Buffer
	out.WriteString("{\n")
	for i, field := range fields {
		quoted, err := json.Marshal(field.Name)
		if err != nil {
			return err
		}
		var indented bytes.Buffer
		if err := json.Indent(&indented, field.Value, "  ", "  "); err != nil {
			return err
		}
		out.WriteString("  " + string(quoted) + ": " + indented.String())
		if i < len(fields)-1 {
			out.WriteString(",")
		}
		out.WriteString("\n")
	}
	out.WriteString("}\n")

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(filepath.Base(path), ".json")+"-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(out.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// followLinks resolves path through symbolic links, including one whose target does not
// exist yet, as a dotfiles repository may leave for a file kept out of it.
func followLinks(path string) (string, error) {
	for range 40 {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			// A missing file, or a real one, possibly in a linked directory.
			if resolved, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
				return filepath.Join(resolved, filepath.Base(path)), nil
			}
			return path, nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	return "", fmt.Errorf("%s: too many symbolic links", textfmt.DisplayPath(path))
}
