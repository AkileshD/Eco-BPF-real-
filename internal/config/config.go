// Package config reads EcoBPF's config file: the same settings as the command-line
// flags, kept in a file so a deployment does not repeat them on every start.
//
// The file is JSON with one object per command; inside it, keys are flag names
// without the dash, and values are what the flag would get:
//
//	{
//	  "serve":  {"interval": "1s", "max-watts": 120, "addr": "127.0.0.1:7070", "keep": 600},
//	  "energy": {"interval": "500ms", "n": 20}
//	}
//
// Precedence: flag defaults < config file < flags given on the command line. An
// unknown command or flag name is an error, so a typo never goes unnoticed. Values go
// through the flag's own parser (flag.FlagSet.Set) and the command's own checks run
// after parsing, so a setting means exactly the same in the file and on the command
// line. Standard library only.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// FlagName is the flag that points at the config file. It cannot be set in the file.
const FlagName = "config"

// File is a loaded config file.
type File struct {
	Path     string
	sections map[string]map[string]json.RawMessage
}

// DefaultPath is $XDG_CONFIG_HOME/ecobpf/config.json, or
// $HOME/.config/ecobpf/config.json when XDG_CONFIG_HOME is unset (next to
// calibration.json). Under sudo, HOME is usually root's.
func DefaultPath(getenv func(string) string) (string, error) {
	dir := getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home := getenv("HOME")
		if home == "" {
			return "", errors.New("config: neither XDG_CONFIG_HOME nor HOME is set")
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "ecobpf", "config.json"), nil
}

// Load reads and checks path. commands are the valid section names. A missing file
// returns an error that wraps fs.ErrNotExist.
func Load(path string, commands []string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(path, b, commands)
}

// Parse checks the file's text. path is only used in messages.
func Parse(path string, data []byte, commands []string) (*File, error) {
	f := &File{Path: path}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&f.sections); err != nil {
		return nil, fmt.Errorf("config %s: %w (want {\"<command>\": {\"<flag>\": value}})", path, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("config %s: text after the JSON object", path)
	}
	valid := map[string]bool{}
	for _, c := range commands {
		valid[c] = true
	}
	for _, name := range sortedKeys(f.sections) {
		if !valid[name] {
			return nil, fmt.Errorf("config %s: unknown command %q (commands: %s)", path, name, strings.Join(commands, ", "))
		}
	}
	return f, nil
}

// Apply sets the flags in fl's section (fl.Name()). Call it after fl.Parse: flags
// given on the command line are left as they are, so they win over the file. It fails
// on a key that is not a flag of fl, even when that flag was given.
func (f *File) Apply(fl *flag.FlagSet) error {
	given := map[string]bool{}
	fl.Visit(func(fg *flag.Flag) { given[fg.Name] = true })
	sec := f.sections[fl.Name()]
	for _, key := range sortedKeys(sec) {
		where := fmt.Sprintf("config %s: %s.%s", f.Path, fl.Name(), key)
		if key == FlagName {
			return fmt.Errorf("%s: the config file cannot name another config file", where)
		}
		if fl.Lookup(key) == nil {
			return fmt.Errorf("%s: %q has no -%s flag", where, "ecobpf "+fl.Name(), key)
		}
		val, err := scalar(sec[key])
		if err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
		if given[key] {
			continue
		}
		if err := fl.Set(key, val); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
	}
	return nil
}

// Merge returns data, a config file's text, with values (flag name to flag value) set in
// command's section. Everything else in it stays. Empty data is an empty file.
func Merge(data []byte, command string, values map[string]string) ([]byte, error) {
	sections := map[string]map[string]json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &sections); err != nil {
			return nil, err
		}
	}
	if sections[command] == nil {
		sections[command] = map[string]json.RawMessage{}
	}
	for name, v := range values {
		sections[command][name] = literal(v)
	}
	out, err := json.MarshalIndent(sections, "", "  ")
	return append(out, '\n'), err
}

// literal is a flag value as JSON: a number if it reads as one, else a string.
func literal(v string) json.RawMessage {
	if _, err := strconv.ParseFloat(v, 64); err == nil && json.Valid([]byte(v)) {
		return json.RawMessage(v)
	}
	b, _ := json.Marshal(v) // a string always marshals
	return b
}

// scalar turns a JSON string, number or boolean into the text a flag parses.
// Numbers keep their exact spelling (no float64 round trip).
func scalar(raw json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", err
	}
	switch x := v.(type) {
	case string:
		return x, nil
	case json.Number:
		return x.String(), nil
	case bool:
		if x {
			return "true", nil
		}
		return "false", nil
	default:
		return "", fmt.Errorf("value %s: want a string, number or boolean", strings.TrimSpace(string(raw)))
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
