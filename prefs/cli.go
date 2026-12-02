package prefs

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// confirmKey starts a key of `config set` that sets a type's style.
const confirmKey = ask.Section + "."

// Options are what AddTo and Routes need from the app.
type Options struct {
	App    serve.App     // the app: its name in the texts, its folders, and the Printer its answers go through
	Config func() string // the app's config.yaml
	Types  []ask.Type    // the types the app's changes use, in the order they are shown
	System []ask.Type    // the types some verb of which changes the system itself (System: true); nil for none
	Asker  Asker
	Extra  func() []Location // places the app keeps besides its config and data, each with its own key; nil for none
}

// AddTo adds `location list` and `confirm list`, answering LocationKind and ConfirmKind through the app's Printer, and makes mankit's `config set` (added first) ask and take `confirm.<type>`.
func AddTo(root *cobra.Command, o Options) error {
	config := child(root, "config")
	if config == nil || child(config, "set") == nil {
		return errors.New("prefs: add mankit's settings verbs first")
	}
	location := &cobra.Command{Use: "location", Short: "Where " + o.App.Name() + " keeps things"}
	location.AddCommand(locationsCmd(o))
	confirm := &cobra.Command{Use: "confirm", Short: "How each type of change asks"}
	confirm.AddCommand(confirmCmd(o))
	root.AddCommand(location, confirm)
	wrapSetConfig(child(config, "set"), o)
	return nil
}

// locations is the `location list` answer.
func (o Options) locations() ([]Location, error) {
	if o.Config() == "" {
		return nil, settings.ErrNoConfigDir
	}
	var extra []Location
	if o.Extra != nil {
		extra = o.Extra()
	}
	return Locations(o.App.HomeFolder(), o.Config(), extra...)
}

// confirmList is the `confirm list` answer.
func (o Options) confirmList() (Confirm, error) {
	path := o.Asker.read()
	if path == "" {
		return Confirm{}, settings.ErrNoConfigDir
	}
	rows, err := Rows(path, o.Types, o.System)
	return Confirm{File: path, Rows: rows}, err
}

func locationsCmd(o Options) *cobra.Command {
	c := &cobra.Command{
		Use:   "list",
		Short: "Show where " + o.App.Name() + " keeps things: its config and its data",
		Args:  cobra.NoArgs,
	}
	out := o.App.Printer(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		locs, err := o.locations()
		if err != nil {
			return err
		}
		return out.Print(cmd.OutOrStdout(), "", LocationKind, locs, func(tw io.Writer) {
			fmt.Fprintln(tw, "WHAT\tPATH\tNOTE")
			for _, l := range locs {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", l.Label, l.Path, l.Note)
			}
		})
	}
	return c
}

func confirmCmd(o Options) *cobra.Command {
	c := &cobra.Command{
		Use:   "list",
		Short: "Show how each type of change asks, and whether the style is " + o.App.Name() + "'s or the default",
		Args:  cobra.NoArgs,
	}
	out := o.App.Printer(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		list, err := o.confirmList()
		if err != nil {
			return err
		}
		w := cmd.OutOrStdout()
		return out.Print(w, "", ConfirmKind, list, func(tw io.Writer) {
			fmt.Fprintf(w, "file: %s\n", list.File)
			fmt.Fprintln(tw, "TYPE\tSTYLE\tSOURCE")
			for _, r := range list.Rows {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Type, r.text(), r.Source)
			}
		})
	}
	return c
}

// wrapSetConfig makes set ask before it writes, and take confirm.<type> only for the app's types, with default for the type's default; settings writes it and answers ConfigList.
func wrapSetConfig(set *cobra.Command, o Options) {
	if set.Flag("yes") == nil {
		set.Flags().BoolP("yes", "y", false, "make the change without asking")
	}
	set.Use = "set <key> <value>"
	set.Long = `Change a key of config.yaml; "" puts it back to its default.
confirm.<type> <style> sets how a type of change asks: name, yes-no or never;
default removes it, so the type asks in its default way again.
Types: ` + typeNames(o.Types) + `.`
	write := set.RunE
	set.RunE = func(cmd *cobra.Command, args []string) error {
		key, value := args[0], args[1]
		t, isConfirm := strings.CutPrefix(key, confirmKey)
		if isConfirm {
			if err := checkConfirm(o.Types, t, value); err != nil {
				return err
			}
		}
		what := fmt.Sprintf("set %s to %s in %s", key, value, o.Config())
		if err := o.Asker.Ask(cmd, ask.Action{Type: ask.Settings, What: what}); err != nil {
			return err
		}
		if dryRun(cmd) {
			fmt.Fprintf(cmd.OutOrStdout(), "dry run, nothing changed: %s\n", what)
			return nil
		}
		if isConfirm && value == UseDefault {
			value = "" // settings' word for the default
		}
		return write(cmd, []string{key, value})
	}
}

// checkConfirm refuses a type the app does not use or a style that is not one.
func checkConfirm(types []ask.Type, t, value string) error {
	known := false
	for _, k := range types {
		known = known || string(k) == t
	}
	if !known {
		return fmt.Errorf("unknown type %q: use %s", t, typeNames(types))
	}
	if value == UseDefault {
		return nil
	}
	if _, err := ask.ParseStyle(value); err != nil {
		return fmt.Errorf("%w, or %s", err, UseDefault)
	}
	return nil
}

func typeNames(types []ask.Type) string {
	names := make([]string, len(types))
	for i, t := range types {
		names[i] = string(t)
	}
	return strings.Join(names, ", ")
}

func outputFlag(c *cobra.Command, format *string) {
	c.Flags().StringVarP(format, "output", "o", "table", "output format: table, json or yaml")
}

// printOut writes v as JSON or YAML, or as the table rows draws.
func printOut(w io.Writer, format string, v any, rows func(io.Writer)) error {
	switch format {
	case "json", "yaml":
		return helpout.Encode(w, format, v)
	case "table":
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		rows(tw)
		return tw.Flush()
	}
	return fmt.Errorf("unknown output %q (want table, json or yaml)", format)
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
