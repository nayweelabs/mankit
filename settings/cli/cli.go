// Package cli is `<app> config list`, `<app> config set <key> <value>`, `<app> config check` and `<app> config migrate`, to see, change and migrate an app's config.yaml and to see what `config migrate` would do to it.
package cli

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/internal/mankitset"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// AddTo is AddToE that never fails (keeps an existing `config list`, `config set`, `config check` or `config migrate`, drops a taken -o); call it after the app defines its flags.
func AddTo(root *cobra.Command, a serve.App, keys []settings.Key, path func() string) {
	_ = add(root, a, keys, settings.Door{Path: path, Keys: keys}, false)
}

// AddDoorTo is AddTo over the app's config door, whose Path is the config.yaml: `config set` writes through the door's Set, so a file its Schema or Check refuses is refused, type refused, and nothing is written.
// The door's Keys are the one home of Secret, which `config check` and `config migrate` read as the config routes do: a Secret key of keys the door's Keys do not hold Secret is a wiring
// mistake that would show its value in those commands and on the page, so AddDoorTo panics, naming it, and adds nothing.
func AddDoorTo(root *cobra.Command, a serve.App, keys []settings.Key, d settings.Door) {
	for _, k := range keys {
		if k.Secret && !slices.ContainsFunc(d.Keys, func(dk settings.Key) bool { return dk.Name == k.Name && dk.Secret }) {
			panic(fmt.Sprintf("settings/cli: AddDoorTo: %s is Secret, but the door's Keys, the one home of Secret, do not hold it Secret", k.Name))
		}
	}
	_ = add(root, a, keys, d, false)
}

// AddToE adds `config list` and `config set`, each answering ListKind, `config check`, answering CheckKind, and `config migrate` under root's config (made when missing), after the app's flags, through a's Printer; a clash adds nothing.
func AddToE(root *cobra.Command, a serve.App, keys []settings.Key, path func() string) error {
	return add(root, a, keys, settings.Door{Path: path, Keys: keys}, true)
}

// add puts list, set, check and migrate under the thing config; strict refuses clashes, else it works around them.
func add(root *cobra.Command, a serve.App, keys []settings.Key, d settings.Door, strict bool) error {
	if d.Path == nil {
		d.Path = func() string { return "" }
	}
	verbs := []struct {
		name  string
		build func(serve.App, []settings.Key, settings.Door, string) *cobra.Command
	}{{"list", listConfig}, {"set", setConfig}, {"check", checkConfig}, {"migrate", migrateConfig}}
	config := child(root, "config")
	parent := config
	if parent == nil {
		parent = root
	}
	shorthand := "o"
	if inheritsO(parent) {
		if strict {
			return fmt.Errorf("%s config: -o is already another flag", root.Name())
		}
		shorthand = ""
	}
	if config != nil {
		for _, v := range verbs {
			if child(config, v.name) != nil && strict {
				return fmt.Errorf("%s config %s already exists", root.Name(), v.name)
			}
		}
	} else {
		config = &cobra.Command{Use: "config", Short: "The settings in config.yaml"}
		root.AddCommand(config)
	}
	for _, v := range verbs {
		if child(config, v.name) != nil {
			continue // kept as it is
		}
		config.AddCommand(v.build(a, keys, d, shorthand))
	}
	return nil
}

// child is c's command named name, nil when it has none.
func child(c *cobra.Command, name string) *cobra.Command {
	for _, sub := range c.Commands() {
		if sub.Name() == name {
			return sub
		}
	}
	return nil
}

// inheritsO reports whether c or a parent has a persistent -o that is not --output.
func inheritsO(c *cobra.Command) bool {
	for ; c != nil; c = c.Parent() {
		if f := c.PersistentFlags().ShorthandLookup("o"); f != nil && f.Name != "output" {
			return true
		}
	}
	return false
}

// ListKind is the kind of the `config list` answer, and of `config set`'s with the key it set; contracts mankit/v3 config-list says what each field of List means, and mankit/v5 config-list what a row's source is.
const ListKind = "ConfigList"

// List is the `config list` answer: the app's config.yaml and one row per key.
type List struct {
	File string         `json:"file" yaml:"file"`
	Rows []settings.Row `json:"rows" yaml:"rows"`
}

// ForMankit is l as the mankit set (serve's Contract.Mankit) answers it: in mankit/v5 each row names its source and leaves a secret's value out (contracts mankit/v5 config-list),
// in mankit/v6 and v7 each row also names its group (settings.Group), the rows in the grouped order the table prints them in (settings.Grouped; contracts mankit/v6 config-list), and in mankit/v7 whether it reads as its default (settings.Row.IsDefault, D1135),
// the sets before v5 as List is (serve's inMankit), a redacted row's value written as settings.Hidden, as the table writes it, since their value is a string every row has.
func (l List) ForMankit(set string) any {
	if !mankitset.HasV5(set) {
		out := List{File: l.File, Rows: slices.Clone(l.Rows)}
		for i, r := range out.Rows {
			if r.Redacted && r.Value != "" {
				out.Rows[i].Value = settings.Hidden
			}
		}
		return out
	}
	out := listV5{File: l.File, Rows: make([]rowV5, len(l.Rows))}
	for i, r := range l.Rows {
		out.Rows[i] = rowV5{Key: r.Key, Redacted: r.Redacted, Set: r.Set, Source: r.Source, Default: r.Default, Values: r.Values, ReadOnly: r.ReadOnly, Help: r.Help}
		if !r.Redacted {
			out.Rows[i].Value = &l.Rows[i].Value
		}
		if mankitset.HasV7(set) {
			out.Rows[i].IsDefault = &l.Rows[i].IsDefault
		}
	}
	if !mankitset.HasV6(set) {
		return out
	}
	names := make([]string, len(l.Rows))
	for i, r := range l.Rows {
		names[i] = r.Key
	}
	groups, members := settings.Grouped(names)
	grouped := make([]rowV5, 0, len(out.Rows))
	for g, group := range groups {
		for _, i := range members[g] {
			r := out.Rows[i]
			r.Group = group
			grouped = append(grouped, r)
		}
	}
	out.Rows = grouped
	return out
}

// listV5 is List as mankit/v5 answers it.
type listV5 struct {
	File string  `json:"file" yaml:"file"`
	Rows []rowV5 `json:"rows" yaml:"rows"`
}

// rowV5 is a row as mankit/v5 answers it: a secret's value left out, as the diagnostics report leaves it; mankit/v6 adds its Group, and mankit/v7 IsDefault, sent false as well as true (a non-nil pointer), only there.
type rowV5 struct {
	Key       string   `json:"key" yaml:"key"`
	Group     string   `json:"group,omitempty" yaml:"group,omitempty"`
	Value     *string  `json:"value,omitempty" yaml:"value,omitempty"`
	Redacted  bool     `json:"redacted" yaml:"redacted"`
	Set       bool     `json:"set" yaml:"set"`
	IsDefault *bool    `json:"isDefault,omitempty" yaml:"isDefault,omitempty"`
	Source    string   `json:"source" yaml:"source"`
	Default   string   `json:"default" yaml:"default"`
	Values    []string `json:"values,omitempty" yaml:"values,omitempty"`
	ReadOnly  bool     `json:"readOnly" yaml:"readOnly"`
	Help      string   `json:"help" yaml:"help"`
}

// listConfig is `config list`; short is the -o shorthand, "" for none.
func listConfig(a serve.App, keys []settings.Key, d settings.Door, short string) *cobra.Command {
	c := &cobra.Command{
		Use:   "list",
		Short: "Show every key of config.yaml, its value and where it came from: flag, environment, file or default",
		Args:  cobra.NoArgs,
	}
	out := a.PrinterShort(c, short)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		p := d.Path()
		if p == "" {
			return settings.ErrNoConfigDir
		}
		rows, err := d.Rows(a.ID, keys)
		if err != nil {
			return err
		}
		return printList(cmd.OutOrStdout(), out, p, settings.Flags(rows, keys, cmd.Flags()))
	}
	return c
}

// setConfig is `config set <key> <value>`, written through d's Set; short is the -o shorthand, "" for none.
func setConfig(a serve.App, keys []settings.Key, d settings.Door, short string) *cobra.Command {
	c := &cobra.Command{
		Use:   "set <key> <value>",
		Short: `Change a key of config.yaml; "" puts it back to its default`,
		Args:  cobra.ExactArgs(2),
	}
	out := a.PrinterShort(c, short)
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		p := d.Path()
		if err := d.Set(keys, args[0], args[1]); err != nil {
			return err
		}
		k, _ := settings.Find(keys, args[0])
		rows, err := d.Rows(a.ID, []settings.Key{k})
		if err != nil {
			return err
		}
		return printList(cmd.OutOrStdout(), out, p, rows)
	}
	return c
}

// printList prints rows as ListKind, or as an aligned table under the file's path, a heading line over each group of keys (settings.Group).
func printList(w io.Writer, out serve.Printer, path string, rows []settings.Row) error {
	return out.Print(w, "", ListKind, List{File: path, Rows: rows}, func(tw io.Writer) {
		fmt.Fprintf(w, "file: %s\n", path)
		cells := [][4]string{{"KEY", "VALUE", "SOURCE", "HELP"}}
		names := make([]string, len(rows))
		for i, r := range rows {
			value := r.Value
			if r.Redacted && value != "" {
				value = settings.Hidden // a key named like a secret, as the v5 answer and the diagnostics report leave it out
			}
			cells = append(cells, [4]string{"  " + r.Key, value, r.Source, r.Help})
			names[i] = r.Key
		}
		var width [3]int
		for _, c := range cells {
			for i := range width {
				width[i] = max(width[i], runewidth.StringWidth(c[i]))
			}
		}
		line := func(c [4]string) {
			s := ""
			for i := range width {
				s += runewidth.FillRight(c[i], width[i]) + "  "
			}
			fmt.Fprintln(tw, strings.TrimRight(s+c[3], " "))
		}
		line(cells[0])
		groups, members := settings.Grouped(names)
		for g, name := range groups {
			fmt.Fprintln(tw, name)
			for _, i := range members[g] {
				line(cells[i+1])
			}
		}
	})
}
