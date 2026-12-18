// Package configread is the one reader of an app's settings: config.yaml and each key's variable, in G-STACK-19's order.
// settings gives it to apps; theme reads its colours through it too, which settings, holding theme's names, cannot be imported for.
package configread

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/internal/configcheck"
	"go.naywee.com/mankit/v5/internal/configdoc"
)

// Hidden is what a secret value is shown as.
const Hidden = configcheck.Hidden

// SecretName is a flag, variable or setting name whose value is never shown, even when its key is not marked Secret: the diagnostics report's rule, shared until mankit's redact package holds it.
var SecretName = regexp.MustCompile(`(?i)token|key|secret|pass|auth|credential|license`)

// Key is one setting of config.yaml.
type Key struct {
	Name     string
	Default  string
	Values   []string // the allowed values; empty is free text
	Help     string
	ReadOnly bool // shown, but changed elsewhere
	Secret   bool // its value is shown Hidden, in `config list` and the config door alike
	// Loaded says the app reads the key only through settings.Load, so its variable works and the root help names it; mankit's theme and background are.
	Loaded bool
	// Check, when set, refuses a value beyond Values, such as the queue's durations; Set, CheckText and every other writer of the key ask it.
	Check func(k Key, value string) error
}

// Row is a key as config.yaml has it now.
type Row struct {
	Key   string `json:"key" yaml:"key"`
	Value string `json:"value" yaml:"value"`
	Set   bool   `json:"set" yaml:"set"` // in the file, whichever source is in use
	// Source and Redacted are answered only in the mankit set that has them (settings/cli's List.ForMankit), so a released answer keeps its shape.
	Source   string   `json:"-" yaml:"-"` // where Value came from, one of the Source words
	Redacted bool     `json:"-" yaml:"-"` // the key is secret or named like one (SecretName): an answer that has the field leaves Value out
	Default  string   `json:"default" yaml:"default"`
	Values   []string `json:"values,omitempty" yaml:"values,omitempty"`
	ReadOnly bool     `json:"readOnly" yaml:"readOnly"`
	Help     string   `json:"help" yaml:"help"`
}

// Where a row's value came from, strongest first as G-STACK-19 orders them; contracts mankit/v5 config-list says what each means.
const (
	SourceFlag        = "flag"
	SourceEnvironment = "environment"
	SourceFile        = "file"
	SourceDefault     = "default"
)

// Variable is the environment variable of the key name for the product id (G-STACK-20): NW_{PRODUCT}_{KEY}, both in capitals with '.' and '-' as '_',
// such as NW_DESIGNER_THEME; the one place the name is made, for every reader of it and the help that lists it.
func Variable(id, name string) string {
	upper := strings.NewReplacer(".", "_", "-", "_")
	return "NW_" + strings.ToUpper(upper.Replace(id)) + "_" + strings.ToUpper(upper.Replace(name))
}

// Load reads path into one row per key for the app id: a writable key's variable (Variable) wins over the file, and the file over the default; a missing file is all defaults, and id "" reads no variable.
// A flag is stronger still, which only the command knows (settings.Flags).
func Load(id, path string, keys []Key) ([]Row, error) {
	doc, err := Read(path)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(keys))
	for _, k := range keys {
		r := Row{Key: k.Name, Value: k.Default, Source: SourceDefault, Redacted: k.Secret || SecretName.MatchString(k.Name), Default: k.Default, Values: slices.Clone(k.Values), ReadOnly: k.ReadOnly, Help: k.Help}
		v := Value(doc, k.Name)
		empty := v == nil || v.Kind == yaml.ScalarNode && (v.Tag == "!!null" || v.Value == "")
		switch {
		case k.ReadOnly:
			r.Set = !empty
			r.Value = fmt.Sprintf("%d %s", count(v), k.Name)
		case empty:
		case v.Kind != yaml.ScalarNode:
			return nil, fmt.Errorf("%s: %s is not a single value", path, k.Name)
		case k.Secret:
			r.Value, r.Set = Hidden, true
		default:
			r.Value, r.Set = v.Value, true
		}
		if r.Set {
			r.Source = SourceFile
		}
		if v := os.Getenv(Variable(id, k.Name)); id != "" && !k.ReadOnly && v != "" {
			r.Value, r.Source = Shown(k, v), SourceEnvironment
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// Shown is value as a row shows it: Hidden for a secret key.
func Shown(k Key, value string) string {
	if k.Secret {
		return Hidden
	}
	return value
}

// Read is config.yaml as a node tree, nil for a missing file or one without keys.
func Read(path string) (*yaml.Node, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: expected keys at the top", path)
	}
	return &doc, nil
}

// Value is the node of key, nil when the file does not have it; confirm.<type> is <type> inside confirm:.
func Value(doc *yaml.Node, key string) *yaml.Node {
	_, v := Pair(doc, key)
	return v
}

// Pair is the key and value nodes of key in doc, in either form of the file (spec's in the Resource form), nil when the file does not have it; confirm.<type> is <type> inside confirm:, and every other key is a top-level one, dots and all.
func Pair(doc *yaml.Node, key string) (k, v *yaml.Node) {
	if doc == nil {
		return nil, nil
	}
	m := configdoc.Keys(doc.Content[0])
	at := KeyPath(key)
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

// KeyPath is where the key named name sits among the app's keys: a confirm.<type> in the confirm section, any other at the top.
func KeyPath(name string) []string {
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
