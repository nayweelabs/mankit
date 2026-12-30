// Package settings lists the keys of an app's config.yaml and changes one at a time, leaving the rest of the file as it was.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/envname"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/configwrite"
	"go.naywee.com/mankit/v5/internal/themenames"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// Key is one setting of config.yaml; each field is described at its line here, the one home of Key's fields.
type Key struct {
	Name     string
	Default  string
	Values   []string // the allowed values; empty is free text
	Help     string
	ReadOnly bool // shown, but changed elsewhere
	Secret   bool // its value is shown Hidden, in `config list` and the config door alike
	// Loaded says the app reads the key only through Load, so its variable works and the root help names it; mankit's theme and background are.
	Loaded bool
	// Check, when set, refuses a value beyond Values, such as the queue's durations; Set, CheckText and every other writer of the key ask it.
	Check func(k Key, value string) error
	// Number says the value is a whole number, which Set writes bare, such as 90, as contracts mankit/v5 app-config types it; Check still says which numbers it takes.
	Number bool
}

// Row is a key as config.yaml and its variable have it now; contracts mankit/v3 config-list describes each field an answer carries, and mankit/v5 config-list Source and Redacted, as the v5 answer writes them.
type Row struct {
	Key   string `json:"key" yaml:"key"`
	Value string `json:"value" yaml:"value"`
	Set   bool   `json:"set" yaml:"set"` // in the file, whichever source is in use
	// Source, Redacted and IsDefault are answered only in the mankit set that has them (settings/cli's List.ForMankit), so a released answer keeps its shape.
	Source   string `json:"-" yaml:"-"` // where Value came from, one of the Source words
	Redacted bool   `json:"-" yaml:"-"` // the key is secret or named like one (diagnose's rule): an answer that has the field leaves Value out
	// IsDefault is true when the file does not hold the key, or holds it at its default in the file's version, even after a full write put it there (configdoc.IsDefault, D1113, D1135); false when it is set by you. Set still says only that the file holds it.
	IsDefault bool     `json:"-" yaml:"-"`
	Default   string   `json:"default" yaml:"default"`
	Values    []string `json:"values,omitempty" yaml:"values,omitempty"`
	ReadOnly  bool     `json:"readOnly" yaml:"readOnly"`
	Help      string   `json:"help" yaml:"help"`
}

// Where a row's value came from, strongest first as G-STACK-19 orders them; contracts mankit/v5 config-list says what each means.
const (
	SourceFlag        = "flag"
	SourceEnvironment = "environment"
	SourceFile        = "file"
	SourceDefault     = "default"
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

// Theme and Background are read-only templates of the colour keys; Keys hands out copies. Each default of mankit's own keys is contracts mankit/config/v1's, read through the shared reader (configdoc.Default).
var (
	Theme      = Key{Name: "theme", Default: configdoc.Default("theme"), Values: themenames.All(), Help: "the colours (--theme wins)", Loaded: true}
	Background = Key{Name: "background", Default: configdoc.Default("background"), Values: []string{"auto", "dark", "light"}, Help: "which variant of the theme", Loaded: true}
)

// RetentionEventsDays and RetentionEventsSize are how long and how much an app keeps of its event history, all its servers' segments together, whichever limit comes first (ADR-E10); serve reads them, and contracts mankit/v5 app-config describes them.
var (
	RetentionEventsDays = Key{Name: "retention.events.days", Default: configdoc.Default("retention.events.days"), Help: "how many days the event history is kept, 1 to 3650", Loaded: true, Check: wholeIn(1, 3650), Number: true}
	RetentionEventsSize = Key{Name: "retention.events.size-mb", Default: configdoc.Default("retention.events.size-mb"), Help: "how many megabytes all the servers' event history may take together, 10 to 100000", Loaded: true, Check: wholeIn(10, 100000), Number: true}
)

// RetentionLogsDays and RetentionLogsSize are how long and how much an app keeps of its log files, all its servers' together, whichever limit comes first (ADR-E10); serve reads them, and contracts mankit/v5 app-config describes them.
var (
	RetentionLogsDays = Key{Name: "retention.logs.days", Default: configdoc.Default("retention.logs.days"), Help: "how many days the log files are kept, 1 to 3650", Loaded: true, Check: wholeIn(1, 3650), Number: true}
	RetentionLogsSize = Key{Name: "retention.logs.size-mb", Default: configdoc.Default("retention.logs.size-mb"), Help: "how many megabytes all the servers' log files may take together, 10 to 100000; under 20 keeps no rotated file", Loaded: true, Check: wholeIn(10, 100000), Number: true}
)

// wholeIn is a Check that takes a whole number from lo to hi, written plain, such as 90; what it refuses is said with ADR-S21's reasons: empty, wrong_type for no whole number, out_of_range past the limits.
func wholeIn(lo, hi int) func(Key, string) error {
	return func(k Key, value string) error {
		n, err := strconv.Atoi(value)
		switch {
		case value == "":
			return problem.Fail(problem.TypeRefused, "empty", fmt.Sprintf("%s needs a whole number from %d to %d, such as %s", k.Name, lo, hi, k.Default))
		case err != nil || strconv.Itoa(n) != value:
			return problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("%s is %q, which is no whole number; it takes one from %d to %d, such as %s", k.Name, value, lo, hi, k.Default))
		case n < lo || n > hi:
			return problem.Fail(problem.TypeRefused, "out_of_range", fmt.Sprintf("%s is %d; it takes a whole number from %d to %d, such as %s", k.Name, n, lo, hi, k.Default))
		}
		return nil
	}
}

// Commands is the commands: block of the loaded file, shown as a count.
func Commands(app string) Key {
	return Key{Name: "commands", Help: "edit with `" + app + " command edit`", ReadOnly: true}
}

// Variable is the environment variable of the key name for the product id (G-STACK-20): NW_{PRODUCT}_{KEY}, both in capitals with '.' and '-' as '_',
// such as NW_DESIGNER_THEME; every reader of it and the help that lists it ask here, and envname makes it.
func Variable(id, name string) string { return envname.Name(id, name) }

// Keys is mankit's keys, then the app's own, then mankit's retention keys, each with its own copy of Values.
func Keys(app string, own ...Key) []Key {
	keys := append(append([]Key{Theme, Background, Commands(app)}, own...), RetentionEventsDays, RetentionEventsSize, RetentionLogsDays, RetentionLogsSize)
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

// LoadFor is Load for the app with product id, for a caller that knows it, such as theme's Resolve; id "" reads no variable.
// Each row's IsDefault is read with mankit's schema, each key the schema does not name by its own Default; a door reads it with its Schema (Door.Rows).
func LoadFor(id, path string, keys []Key) ([]Row, error) { return load("", id, path, keys) }

// Rows is keys as LoadFor reads them from the door's config.yaml for the app with product id, each row's IsDefault read with the door's Schema; ErrNoConfigDir without a config folder.
func (d Door) Rows(id string, keys []Key) ([]Row, error) {
	if d.Path == nil || d.Path() == "" {
		return nil, ErrNoConfigDir
	}
	return load(d.Schema, id, d.Path(), keys)
}

// load is LoadFor, each row's IsDefault read with the schema at root ("" is mankit's).
func load(root, id, path string, keys []Key) ([]Row, error) {
	doc, err := read(path)
	if err != nil {
		return nil, err
	}
	// The file as the shared contracts reader reads it, each missing key of mankit's given its default (G-CODE-9).
	filled, err := configdoc.Filled("", id, doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", fileOf(path), err)
	}
	rows := make([]Row, 0, len(keys))
	for _, k := range keys {
		r := Row{Key: k.Name, Value: k.Default, Source: SourceDefault, IsDefault: true, Redacted: k.Secret || redact.Name(k.Name), Default: k.Default, Values: slices.Clone(k.Values), ReadOnly: k.ReadOnly, Help: k.Help}
		if v := configdoc.Text(filled[k.Name]); v != "" && !k.ReadOnly {
			r.Value = v
		}
		v := value(doc, k.Name)
		empty := configdoc.Unset(v)
		switch {
		case k.ReadOnly:
			r.Set = !empty
			r.Value = fmt.Sprintf("%d %s", count(v), k.Name)
		case empty:
		case v.Kind != yaml.ScalarNode:
			return nil, fmt.Errorf("%s: %s is not a single value", fileOf(path), k.Name)
		case k.Secret:
			r.Value, r.Set = Hidden, true
		default:
			r.Value, r.Set = v.Value, true
		}
		if r.Set {
			r.Source = SourceFile
			if r.IsDefault, err = configdoc.IsDefault(root, id, doc, keyPath(k.Name), k.Default); err != nil {
				return nil, fmt.Errorf("%s: %w", fileOf(path), err)
			}
		}
		if v := os.Getenv(Variable(id, k.Name)); id != "" && !k.ReadOnly && v != "" {
			r.Value, r.Source = shown(k, v), SourceEnvironment
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// FlagName is the flag of the key named key: its name with '.' as '-', such as --listen-addr for listen.addr; the one place it is made.
func FlagName(key string) string { return strings.ReplaceAll(key, ".", "-") }

// Flags is rows with each writable key whose flag was given on the command line taking the flag's value, the strongest source; a key's flag is its name with '.' as '-', such as --theme.
func Flags(rows []Row, keys []Key, flags *pflag.FlagSet) []Row {
	rows = slices.Clone(rows)
	for i, r := range rows {
		k, ok := Find(keys, r.Key)
		if f := flags.Lookup(FlagName(r.Key)); ok && !k.ReadOnly && f != nil && f.Changed {
			rows[i].Value, rows[i].Source = shown(k, f.Value.String()), SourceFlag
		}
	}
	return rows
}

// shown is value as a row shows it: Hidden for a secret key.
func shown(k Key, value string) string {
	if k.Secret {
		return Hidden
	}
	return value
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
// It checks the file against no schema; an app's config door's Set (Door.Set) checks it against the door's Schema and Check too.
func Set(path string, keys []Key, key, value string) error {
	return Door{Path: func() string { return path }}.Set(keys, key, value)
}

// Set is settings.Set on the door's config.yaml, the whole file it would write checked as the door's whole writes check it (Edit): a write the Schema or the app's Check refuses is refused, type refused, and nothing is written.
// keys are the keys it sets, as settings.Set takes them; a Secret one among them or the door's Keys is shown Hidden in a refusal.
func (d Door) Set(keys []Key, key, value string) error {
	if d.Path == nil || d.Path() == "" {
		return ErrNoConfigDir
	}
	path := d.Path()
	k, ok := Find(keys, key)
	if !ok {
		return fmt.Errorf("unknown key %q (have: %s, %s.<type>)", key, strings.Join(names(keys), ", "), ask.Section)
	}
	if err := check(k, value); err != nil {
		return err
	}
	d.Keys = append(slices.Clip(d.Keys), keys...)
	if t, ok := strings.CutPrefix(key, ask.Section+"."); ok {
		edit, err := ask.EditAll(path, []ask.Pick{{Type: ask.Type(t), Style: ask.Style(value)}})
		if err != nil {
			return err
		}
		return d.Edit(d.unlessSame(path, key, value, k.Number, edit))
	}
	// Read, changed and written in the file's turn, so a change made meanwhile is never lost (ADR-S22).
	return d.Edit(d.unlessSame(path, key, value, k.Number, func(b []byte, there bool) ([]byte, error) {
		if len(bytes.TrimSpace(b)) == 0 && value != "" {
			var err error
			if b, err = configdoc.Form(path, b); err != nil { // a new file is a Resource
				return nil, err
			}
		}
		out, err := configwrite.Patch(b, key, value, k.Number)
		if err == nil {
			err = configwrite.Verify(b, out, key, value)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fileOf(path), err)
		}
		if !there && len(out) == 0 {
			return nil, nil // removing a key from a missing file
		}
		return out, nil
	}))
}

// unlessSame is edit, unless setting key to value ("" takes it out) changes nothing of what the file reads as, by the door's Schema through the shared reader (G-CODE-9): a set to the value the key already reads as, written or by its default, gives the file back as it is, so it is not written and keeps its time.
// A door with no Schema writes its key alone (configwrite.Full), so a set to a key's default that the file does not write is written: it is the only write that puts the key in the file. A key of mankit's held nested is always given to edit, which refuses it (configwrite.Patch); confirm.<type> is written nested by design (ask).
func (d Door) unlessSame(path, key, value string, number bool, edit func([]byte, bool) ([]byte, error)) func([]byte, bool) ([]byte, error) {
	return func(b []byte, there bool) ([]byte, error) {
		var doc yaml.Node
		if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) > 0 && doc.Content[0].Kind != yaml.MappingNode {
			return edit(b, there) // the edit says what is wrong with the file
		}
		if len(keyPath(key)) == 1 && len(doc.Content) > 0 && configwrite.Nested(configdoc.Keys(doc.Content[0]), key) {
			return edit(b, there) // held nested, so the edit refuses it rather than write it twice
		}
		if d.Schema == "" && value != "" && !written(&doc, key) {
			return edit(b, there)
		}
		var to any = value
		switch {
		case value == "":
			to = nil
		case number && strconv.Itoa(atoi(value)) == value:
			to = json.Number(value) // a whole number, as it is written bare
		}
		changes, err := configdoc.Changes(d.Schema, configdoc.IDOf(path), &doc, keyPath(key), to)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", fileOf(path), err)
		}
		if changes {
			return edit(b, there)
		}
		if !there {
			return nil, nil
		}
		return b, nil
	}
}

// written reports whether doc, a config document, writes key with a value among its keys (configdoc.Keys), in any form (configwrite.At); a key written empty or null is not written, so a set fills it.
func written(doc *yaml.Node, key string) bool {
	if len(doc.Content) == 0 {
		return false
	}
	v := configwrite.At(configdoc.Keys(doc.Content[0]), key)
	return !configdoc.Unset(v)
}

// atoi is value as a whole number, -1 when it is none.
func atoi(value string) int {
	n, err := strconv.Atoi(value)
	if err != nil {
		return -1
	}
	return n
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

// Doc is the config.yaml at path as every reader of it reads it (read): a node tree, nil for a missing file or one without keys, such as config check gives the migrate plan.
func Doc(path string) (*yaml.Node, error) { return read(path) }

// read is config.yaml as a node tree, nil for a missing file or one without keys.
// Its errors name the file as fileOf does, never its absolute path, as they reach a Problem detail too (serve's config_unreadable); the shared namer, disk.Named, is store's own and names only the data folder, so it is not used here.
func read(path string) (*yaml.Node, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = &fs.PathError{Op: pe.Op, Path: fileOf(path), Err: pe.Err}
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", fileOf(path), err)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: expected keys at the top", fileOf(path))
	}
	return &doc, nil
}

// value is the node of key, nil when the file does not have it; confirm.<type> is <type> inside confirm:.
func value(doc *yaml.Node, key string) *yaml.Node {
	_, v := pair(doc, key)
	return v
}

// pair is the key and value nodes of key in doc, in either form of the file (spec's in the Resource form), nil when the file does not have it; confirm.<type> is <type> inside confirm:, and every other key is a top-level one, dots and all.
func pair(doc *yaml.Node, key string) (k, v *yaml.Node) {
	if doc == nil {
		return nil, nil
	}
	m := configdoc.Keys(doc.Content[0])
	at := keyPath(key)
	for _, section := range at[:len(at)-1] {
		if m == nil {
			return nil, nil
		}
		if m = configdoc.Lookup(m, section); m == nil || m.Kind != yaml.MappingNode {
			return nil, nil
		}
	}
	if m == nil {
		return nil, nil
	}
	if i := configdoc.KeyAt(m, at[len(at)-1]); i >= 0 {
		return m.Content[i], m.Content[i+1]
	}
	return nil, nil
}

// keyPath is where the key named name sits among the app's keys: a confirm.<type> in the confirm section, any other at the top.
func keyPath(name string) []string {
	if t, ok := strings.CutPrefix(name, ask.Section+"."); ok {
		return []string{ask.Section, t}
	}
	return []string{name}
}

// count is the number of entries of a list node.
func count(n *yaml.Node) int {
	if n == nil || n.Kind != yaml.SequenceNode {
		return 0
	}
	return len(n.Content)
}
