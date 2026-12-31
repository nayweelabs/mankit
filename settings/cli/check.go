package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// CheckKind is the kind of the `config check` answer, Check.
const CheckKind = "ConfigCheck"

// UpToDate is what `config check` says when migrate would change nothing, not even metadata.contracts.
const UpToDate = "settings up to date"

// Check is the `config check` answer: what `config migrate` would ask or move in the app's config.yaml, the facts of the migrate plan (configdoc.Plan), only printed; each secret's value shown as settings.Hidden.
type Check struct {
	File string `json:"file" yaml:"file"`
	// UpToDate is true when migrate would change nothing; every list is then empty.
	UpToDate bool `json:"upToDate" yaml:"upToDate"`
	// From is the file's metadata.contracts, "" when it names none: such a file is read as the oldest.
	From string `json:"from" yaml:"from"`
	// To is the contracts release migrate would write, "" when this build is not a release and cannot migrate.
	To       string         `json:"to" yaml:"to"`
	Defaults []CheckDefault `json:"defaults" yaml:"defaults"`
	Asked    []CheckAsked   `json:"asked" yaml:"asked"`
	Renames  []CheckRename  `json:"renames" yaml:"renames"`
	Removals []CheckRemoval `json:"removals" yaml:"removals"`
}

// CheckDefault is a key the file never sets whose default changed: Old is the one it reads as now, New today's; migrate asks which to keep.
type CheckDefault struct {
	Key string `json:"key" yaml:"key"`
	Old string `json:"old" yaml:"old"`
	New string `json:"new" yaml:"new"`
}

// CheckAsked is a key the file sets whose value a new major's upgrade step would change: migrate asks, Suggested preselected.
type CheckAsked struct {
	Key       string `json:"key" yaml:"key"`
	Value     string `json:"value" yaml:"value"`
	Suggested string `json:"suggested" yaml:"suggested"`
}

// CheckRename is a key the file sets that moves to By with its value kept; Conflict is true when the file sets By to another value, ByValue, and migrate asks which one to keep.
type CheckRename struct {
	Key      string `json:"key" yaml:"key"`
	By       string `json:"by" yaml:"by"`
	Value    string `json:"value" yaml:"value"`
	ByValue  string `json:"byValue,omitempty" yaml:"byValue,omitempty"`
	Conflict bool   `json:"conflict" yaml:"conflict"`
}

// CheckRemoval is a key the file sets that the major In drops, By taking its place.
type CheckRemoval struct {
	Key   string `json:"key" yaml:"key"`
	By    string `json:"by" yaml:"by"`
	In    string `json:"in" yaml:"in"`
	Value string `json:"value" yaml:"value"`
}

// plan is configdoc.Plan, the migrate plan check prints; a test of this package gives it one of its own.
var plan = configdoc.Plan

// checkConfig is `config check`: it reads the config.yaml, plans its migrate (configdoc.Plan, the one home of those facts) and prints the plan; it writes nothing. short is the -o shorthand, "" for none.
// Exit 0 when the settings are up to date and when migrate has something to do, as the answer says which; 1 for a file newer than the app, refused, and for any other failure.
func checkConfig(a serve.App, keys []settings.Key, d settings.Door, short string) *cobra.Command {
	c := &cobra.Command{
		Use:   "check",
		Short: `Say what config migrate would ask or move in config.yaml, or "settings up to date"; writes nothing`,
		Args:  cobra.NoArgs,
	}
	out := a.PrinterShort(c, short)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		check, err := checked(d, a.ID, secrets(d.Keys))
		if err != nil {
			return err
		}
		return printCheck(cmd.OutOrStdout(), out, cmd.Root().Name(), check)
	}
	return c
}

// checked is the Check of d's config.yaml, the one answer `config check` prints and GET CheckPath gives: the migrate plan for the app the config's folder names (configdoc.IDOf), else the product ID fallback, so the CLI and HTTP plan alike; each value secret names shown settings.Hidden; it writes nothing.
// A file a newer release moved is refused as every writer refuses it (configdoc.NewerFile).
func checked(d settings.Door, fallback string, secret func(string) bool) (Check, error) {
	p := ""
	if d.Path != nil {
		p = d.Path()
	}
	if p == "" {
		return Check{}, settings.ErrNoConfigDir
	}
	doc, err := settings.Doc(p)
	if err != nil {
		return Check{}, err
	}
	id := idOf(d, fallback)
	m, err := planOf(d, id)(doc)
	if err != nil {
		return Check{}, fmt.Errorf("%s: %w", p, err)
	}
	if m.Newer {
		return Check{}, configdoc.NewerFile(p, m.From, m.To)
	}
	// What migrate would ask next: not the keys the open run of the file answered (plannedFor).
	if text, err := os.ReadFile(p); err == nil && !m.UpToDate() {
		_, done, err := openRun(id, text, m)
		if err != nil {
			return Check{}, err // the reports cannot be listed, so what migrate would ask is not known
		}
		m = without(m, done)
	}
	return checkOf(p, m, secret), nil
}

// secrets reports whether a key, by its dotted name, is shown Hidden: a Secret key of keys, the door's Keys, the one home of Secret, or one named like a secret, as `config list` hides it.
func secrets(keys []settings.Key) func(string) bool {
	return func(name string) bool {
		for _, k := range keys {
			if k.Name == name && k.Secret {
				return true
			}
		}
		return redact.Name(name)
	}
}

// checkOf is m, the migrate plan of the config.yaml at path, as the Check answer: each value as the file shows it, a secret's as settings.Hidden.
func checkOf(path string, m configdoc.Moves, secret func(string) bool) Check {
	c := Check{File: path, UpToDate: m.UpToDate(), From: m.From, To: m.To, Defaults: []CheckDefault{}, Asked: []CheckAsked{}, Renames: []CheckRename{}, Removals: []CheckRemoval{}}
	if c.UpToDate {
		return c
	}
	for _, d := range m.Defaults {
		c.Defaults = append(c.Defaults, CheckDefault{Key: d.Key, Old: shownValue(d.Old, secret(d.Key)), New: shownValue(d.New, secret(d.Key))})
	}
	for _, q := range m.Asked {
		key := strings.Join(q.Path, ".")
		c.Asked = append(c.Asked, CheckAsked{Key: key, Value: shownValue(q.Value, secret(key)), Suggested: shownValue(q.Suggested, secret(key))})
	}
	for _, r := range m.Renames {
		hide := secret(r.Key) || secret(r.By)
		move := CheckRename{Key: r.Key, By: r.By, Value: shownValue(r.Value, hide), Conflict: r.Conflict}
		if r.ByValue != nil {
			move.ByValue = shownValue(r.ByValue, hide)
		}
		c.Renames = append(c.Renames, move)
	}
	for _, r := range m.Removals {
		c.Removals = append(c.Removals, CheckRemoval{Key: r.Key, By: r.By, In: r.In, Value: shownValue(r.Value, secret(r.Key) || secret(r.By))})
	}
	return c
}

// shownValue is v as config.yaml shows it (configdoc.Text), a list or an object as JSON, "none" for no value; settings.Hidden when hide is set and there is a value.
func shownValue(v any, hide bool) string {
	switch {
	case v == nil:
		return "none"
	case hide:
		return settings.Hidden
	}
	if s := configdoc.Text(v); s != "" || v == "" {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// printCheck prints c as CheckKind, or as lines: "settings up to date", or the versions, one line per thing migrate would ask or move, and how to run it, or, when the stamp is migrate's only work, that it stamps metadata.contracts; app is the command that runs migrate.
func printCheck(w io.Writer, out serve.Printer, app string, c Check) error {
	return out.Print(w, "", CheckKind, c, func(tw io.Writer) {
		if c.UpToDate {
			fmt.Fprintln(w, UpToDate)
			return
		}
		from, to := "contracts "+c.From, c.To
		if c.From == "" {
			from = "no metadata.contracts, read as the oldest"
		}
		if to == "" {
			to = "this build, which is not a release"
		}
		fmt.Fprintf(w, "file: %s\nYour settings: %s → %s\n\n", c.File, from, to)
		if len(c.Defaults)+len(c.Asked)+len(c.Renames)+len(c.Removals) == 0 && c.To != "" {
			fmt.Fprintf(w, "Nothing else moves: migrate stamps metadata.contracts with %s. Run `%s config migrate` to stamp it.\n", c.To, app)
			return
		}
		for _, d := range c.Defaults {
			fmt.Fprintf(tw, "  %s\tdefault changed %s → %s (you never set it): migrate asks to keep %s or take %s\n", d.Key, d.Old, d.New, d.Old, d.New)
		}
		for _, q := range c.Asked {
			fmt.Fprintf(tw, "  %s\tset by you to %s, a new major changes it to %s: migrate asks\n", q.Key, q.Value, q.Suggested)
		}
		for _, r := range c.Renames {
			if r.Conflict {
				fmt.Fprintf(tw, "  %s\trenamed → %s, which you set too: %s here, %s there; migrate asks which one to keep\n", r.Key, r.By, r.Value, r.ByValue)
				continue
			}
			fmt.Fprintf(tw, "  %s\trenamed → %s: migrate moves it, value kept (%s)\n", r.Key, r.By, r.Value)
		}
		for _, r := range c.Removals {
			fmt.Fprintf(tw, "  %s\tremoved in %s, %s takes its place: migrate drops it (%s)\n", r.Key, r.In, r.By, r.Value)
		}
		if err := flusher(tw); err != nil {
			return
		}
		if c.To == "" {
			fmt.Fprintf(w, "\nThis build cannot migrate: it is not a release. Install a released %s, then run `%s config migrate`.\n", app, app)
			return
		}
		fmt.Fprintf(w, "\nRun `%s config migrate` to move them.\n", app)
	})
}

// flusher flushes tw, the table writer Print hands rows, so the lines after the table follow it.
func flusher(tw io.Writer) error {
	if f, ok := tw.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}
