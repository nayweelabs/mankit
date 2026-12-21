// Package cli is `<app> config list` and `<app> config set <key> <value>`, to see and change an app's config.yaml.
package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// AddTo is AddToE that never fails (keeps an existing `config list` or `config set`, drops a taken -o); call it after the app defines its flags.
func AddTo(root *cobra.Command, a serve.App, keys []settings.Key, path func() string) {
	_ = add(root, a, keys, settings.Door{Path: path}, false)
}

// AddDoorTo is AddTo over the app's config door, whose Path is the config.yaml: `config set` writes through the door's Set, so a file its Schema or Check refuses is refused, type refused, and nothing is written.
func AddDoorTo(root *cobra.Command, a serve.App, keys []settings.Key, d settings.Door) {
	_ = add(root, a, keys, d, false)
}

// AddToE adds `config list` and `config set` under root's config (made when missing), after the app's flags, each answering ListKind through a's Printer; a clash adds nothing.
func AddToE(root *cobra.Command, a serve.App, keys []settings.Key, path func() string) error {
	return add(root, a, keys, settings.Door{Path: path}, true)
}

// add puts list and set under the thing config; strict refuses clashes, else it works around them.
func add(root *cobra.Command, a serve.App, keys []settings.Key, d settings.Door, strict bool) error {
	if d.Path == nil {
		d.Path = func() string { return "" }
	}
	verbs := []struct {
		name  string
		build func(serve.App, []settings.Key, settings.Door, string) *cobra.Command
	}{{"list", listConfig}, {"set", setConfig}}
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

// ListKind is the kind of the `config list` answer, and of `config set`'s with the key it set; contracts mankit/v3 config-list says what each field of List means.
const ListKind = "ConfigList"

// List is the `config list` answer: the app's config.yaml and one row per key.
type List struct {
	File string         `json:"file" yaml:"file"`
	Rows []settings.Row `json:"rows" yaml:"rows"`
}

// listConfig is `config list`; short is the -o shorthand, "" for none.
func listConfig(a serve.App, keys []settings.Key, d settings.Door, short string) *cobra.Command {
	c := &cobra.Command{
		Use:   "list",
		Short: "Show every key of config.yaml, its value and whether it is set or the default",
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
		rows, err := settings.Load(p, keys)
		if err != nil {
			return err
		}
		return printList(cmd.OutOrStdout(), out, p, rows)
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
		rows, err := settings.Load(p, []settings.Key{k})
		if err != nil {
			return err
		}
		return printList(cmd.OutOrStdout(), out, p, rows)
	}
	return c
}

// printList prints rows as ListKind, or as an aligned table under the file's path.
func printList(w io.Writer, out serve.Printer, path string, rows []settings.Row) error {
	return out.Print(w, "", ListKind, List{File: path, Rows: rows}, func(tw io.Writer) {
		fmt.Fprintf(w, "file: %s\n", path)
		fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE\tHELP")
		for _, r := range rows {
			source := "default"
			if r.Set {
				source = "set"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Key, r.Value, source, r.Help)
		}
	})
}
