// Package settings lists the keys of an app's config.yaml and changes one at a time, leaving the rest of the file as it was.
package settings

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/configread"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/theme"
)

// Key is one setting of config.yaml (configread.Key).
type Key = configread.Key

// Row is a key as config.yaml and its variable have it now (configread.Row).
type Row = configread.Row

// Where a row's value came from, strongest first as G-STACK-19 orders them; contracts mankit/v5 config-list says what each means.
const (
	SourceFlag        = configread.SourceFlag
	SourceEnvironment = configread.SourceEnvironment
	SourceFile        = configread.SourceFile
	SourceDefault     = configread.SourceDefault
)

// ErrNoConfigDir is the error for a system with no config folder, where Path is "": nothing is read or written, and no answer names an empty file.
var ErrNoConfigDir = errors.New("no config folder on this system")

// Path is <dir>/<app>/config.yaml (dir "" is the user config dir), or "" without a config dir.
func Path(app, dir string) string {
	path, err := home.Config(app, dir)
	if err != nil {
		return ""
	}
	return path
}

// Theme and Background are read-only templates of the colour keys; Keys hands out copies.
var (
	Theme      = Key{Name: "theme", Default: "default", Values: theme.Names(), Help: "the colours (--theme wins)", Loaded: true}
	Background = Key{Name: "background", Default: "auto", Values: []string{"auto", "dark", "light"}, Help: "which variant of the theme", Loaded: true}
)

// Commands is the commands: block of the loaded file, shown as a count.
func Commands(app string) Key {
	return Key{Name: "commands", Help: "edit with `" + app + " command edit`", ReadOnly: true}
}

// Variable is the environment variable of the key name for the product id (G-STACK-20): NW_{PRODUCT}_{KEY}, both in capitals with '.' and '-' as '_',
// such as NW_DESIGNER_THEME; the one place the name is made (configread.Variable), for every reader of it and the help that lists it.
func Variable(id, name string) string { return configread.Variable(id, name) }

// Keys is mankit's keys, then the app's own, each with its own copy of Values.
func Keys(app string, own ...Key) []Key {
	keys := append([]Key{Theme, Background, Commands(app)}, own...)
	for i := range keys {
		keys[i].Values = slices.Clone(keys[i].Values)
	}
	return keys
}

// Confirm is the key confirm.<t>, how a change of type t asks; Set and Find know it without being in an app's keys.
func Confirm(t ask.Type) Key {
	return Key{Name: ask.Section + "." + string(t), Default: string(ask.YesNo), Values: []string{string(ask.Name), string(ask.YesNo), string(ask.Never)},
		Help: "how a " + string(t) + " asks (a change to the system itself asks the name unless set)"}
}

// Find is the key named name: one of keys, or confirm.<type>.
func Find(keys []Key, name string) (Key, bool) {
	if i := slices.IndexFunc(keys, func(k Key) bool { return k.Name == name }); i >= 0 {
		return keys[i], true
	}
	if t, ok := strings.CutPrefix(name, ask.Section+"."); ok && ask.ValidType(t) {
		return Confirm(ask.Type(t)), true
	}
	return Key{}, false
}

// Load reads path into one row per key: a writable key's variable (Variable, of the app path's folder names) wins over the file, and the file over the default; a missing file is all defaults.
// A flag is stronger still, which only the command knows: it gives the rows to Flags. LoadFor names the app itself.
func Load(path string, keys []Key) ([]Row, error) { return LoadFor(configdoc.IDOf(path), path, keys) }

// LoadFor is Load for the app with product id, for a caller that knows it; id "" reads no variable.
func LoadFor(id, path string, keys []Key) ([]Row, error) { return configread.Load(id, path, keys) }

// Flags is rows with each writable key whose flag was given on the command line taking the flag's value, the strongest source; a key's flag is its name with '.' as '-', such as --theme.
func Flags(rows []Row, keys []Key, flags *pflag.FlagSet) []Row {
	rows = slices.Clone(rows)
	for i, r := range rows {
		k, ok := Find(keys, r.Key)
		if f := flags.Lookup(strings.ReplaceAll(r.Key, ".", "-")); ok && !k.ReadOnly && f != nil && f.Changed {
			rows[i].Value, rows[i].Source = configread.Shown(k, f.Value.String()), SourceFlag
		}
	}
	return rows
}

// Secrets is the value path holds for each secret key, by key, for a reader that must keep them out of what it shows, such as the diagnostics report; a key the file does not set as a single value is left out.
func Secrets(path string, keys []Key) (map[string]string, error) {
	doc, err := read(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, k := range keys {
		if v := value(doc, k.Name); k.Secret && v != nil && v.Kind == yaml.ScalarNode && v.Value != "" {
			out[k.Name] = v.Value
		}
	}
	return out, nil
}

// Set writes value to key in path, changing only that key's line; "" removes the key.
// It goes through the store (store.EditFile): inside a change that holds the folder's turn, such as remembering an answer in an app's change of its config folder, it joins that change.
func Set(path string, keys []Key, key, value string) error {
	if path == "" {
		return ErrNoConfigDir
	}
	k, ok := Find(keys, key)
	if !ok {
		return fmt.Errorf("unknown key %q (have: %s, %s.<type>)", key, strings.Join(names(keys), ", "), ask.Section)
	}
	if err := check(k, value); err != nil {
		return err
	}
	if t, ok := strings.CutPrefix(key, ask.Section+"."); ok {
		return ask.Set(path, ask.Type(t), ask.Style(value))
	}
	// Read, changed and written in the file's turn, so a change made meanwhile is never lost (ADR-S22).
	return store.EditFile(path, func(b []byte, there bool) ([]byte, error) {
		if len(bytes.TrimSpace(b)) == 0 && value != "" {
			var err error
			if b, err = configdoc.Form(path, b); err != nil { // a new file is a Resource
				return nil, err
			}
		}
		out, err := patch(b, key, value)
		if err == nil {
			err = verify(b, out, key, value)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if !there && len(out) == 0 {
			return nil, nil // removing a key from a missing file
		}
		return out, nil
	})
}

// Next is the value after current in k's allowed values, wrapping around; free text keeps current.
func Next(k Key, current string) string {
	if len(k.Values) == 0 {
		return current
	}
	if current == "" {
		current = k.Default
	}
	i := slices.Index(k.Values, current)
	return k.Values[(i+1)%len(k.Values)]
}

// check refuses a value key does not allow, naming the allowed ones.
func check(k Key, value string) error {
	switch {
	case k.ReadOnly:
		return fmt.Errorf("%s cannot be set here: %s", k.Name, k.Help)
	case value == "":
		return nil
	case k.Secret && value == Hidden:
		return fmt.Errorf("%s: %s is how the value is shown, never a value; set the value itself", k.Name, Hidden)
	case len(k.Values) > 0 && !slices.Contains(k.Values, value):
		return fmt.Errorf("%s: %q is not one of %s", k.Name, value, strings.Join(k.Values, ", "))
	case strings.IndexFunc(value, func(r rune) bool { return r != ' ' && !unicode.IsGraphic(r) }) >= 0:
		return fmt.Errorf("%s: the value has a control or invisible character", k.Name)
	case k.Check != nil:
		return k.Check(k, value)
	}
	return nil
}

// names is the keys Set accepts.
func names(keys []Key) []string {
	var out []string
	for _, k := range keys {
		if !k.ReadOnly {
			out = append(out, k.Name)
		}
	}
	return out
}

// read, value, pair and keyPath are configread's, the one reader of the file.
var (
	read    = configread.Read
	value   = configread.Value
	pair    = configread.Pair
	keyPath = configread.KeyPath
)
