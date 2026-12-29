package queue

import (
	"errors"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// SettingsKind is the kind of the answer <app> queue show, set and unset give (contracts mankit/v1 queue-settings).
const SettingsKind = "QueueSettings"

// Setting is one of the queue's two settings as the app takes it now; contracts mankit/v1 queue-settings describes each field.
type Setting struct {
	Value   string `json:"value"`
	Default string `json:"default"`
	Set     bool   `json:"set"`
}

// SettingsData is the data of <app> queue show: how long a change waits for its turn, and how long it may hold it.
type SettingsData struct {
	Wait  Setting `json:"wait"`
	Limit Setting `json:"limit"`
}

// keys are the queue's rows in an app's config.yaml.
func keys() []settings.Key { return []settings.Key{WaitKey, LimitKey} }

// Waits are queue.wait and queue.limit as the app's variable (NW_<APP>_QUEUE_WAIT, NW_<APP>_QUEUE_LIMIT) or else its config.yaml at path says them, in the form d.String() gives, empty where neither says anything; a value the queue would refuse is reported, never passed on.
func Waits(path string) (wait, limit string, err error) {
	data, given, err := load(path)
	if err != nil {
		return "", "", err
	}
	if given[WaitKey.Name] {
		wait = data.Wait.Value
	}
	if given[LimitKey.Name] {
		limit = data.Limit.Value
	}
	return wait, limit, nil
}

// Command is the thing queue: `show` shows queue.wait and queue.limit, `set <wait|limit> <duration>` sets one and `unset <wait|limit>` puts it back to its default, in the app's config.yaml at path after confirm asks.
// An app with a queue of its own adds its verbs, such as list, to the thing.
// It lives here, beside the rule Settings checks, and prints through serve's Printer, so every app shows and answers it the same way.
func Command(a serve.App, path func() string, confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	return CommandDoor(a, settings.Door{Path: path}, confirm)
}

// CommandDoor is Command over the app's config door, whose Path is the config.yaml: set and unset write through the door's Set, so a file its Schema or Check refuses is refused, type refused, and nothing is written.
func CommandDoor(a serve.App, d settings.Door, confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	path := d.Path
	if path == nil {
		path = func() string { return "" }
	}
	cmd := &cobra.Command{
		Use:   "queue",
		Short: "How long a change waits for its turn and may hold it",
		Long: "Every change to a served thing waits its turn in that thing's change queue.\n" +
			"queue.wait is how long it waits before it gives up, and queue.limit how long it\n" +
			"may hold its turn; each is at least a second. `queue set wait 45s` and\n" +
			"`queue set limit 3m` set one, `queue unset wait` puts it back.\n" +
			"A variable such as " + settings.Variable(a.ID, WaitKey.Name) + " beats config.yaml: set and unset\n" +
			"still write the file, and show the value in use.",
	}
	show := &cobra.Command{
		Use:   "show",
		Short: "Show how long a change waits for its turn and may hold it",
		Args:  cobra.NoArgs,
	}
	out := a.Printer(show)
	show.RunE = func(c *cobra.Command, args []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		data, err := settingsAt(path())
		if err != nil {
			return err
		}
		return out.Print(c.OutOrStdout(), "", SettingsKind, data, func(w io.Writer) {
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "SETTING\tVALUE\tDEFAULT\tSET")
			for _, r := range []struct {
				name string
				s    Setting
			}{{WaitKey.Name, data.Wait}, {LimitKey.Name, data.Limit}} {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%t\n", r.name, r.s.Value, r.s.Default, r.s.Set)
			}
			_ = tw.Flush()
		})
	}
	set := setCommand(a, d, path, confirm, false)
	unset := setCommand(a, d, path, confirm, true)
	cmd.AddCommand(show, set, unset)
	return cmd
}

// rows are the queue's two rows by the word set and unset take.
var rows = map[string]settings.Key{"wait": WaitKey, "limit": LimitKey}

// setCommand is `set <wait|limit> <duration>`, checked by Settings, so a value the queue would refuse is never written; unset is `unset <wait|limit>`, which puts the default back. Each writes through door's Set, at path.
func setCommand(a serve.App, door settings.Door, path func() string, confirm func(*cobra.Command, ask.Action) error, unset bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set <wait|limit> <duration>",
		Short: "Set queue.wait or queue.limit: " + WaitKey.Help + ", or " + LimitKey.Help,
		Args:  cobra.ExactArgs(2),
	}
	if unset {
		cmd.Use, cmd.Short, cmd.Args = "unset <wait|limit>", "Put queue.wait or queue.limit back to its default", cobra.ExactArgs(1)
	}
	out := a.Printer(cmd)
	ask.Flag(cmd)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		key, ok := rows[args[0]]
		if !ok {
			return problem.Fail(problem.TypeRefused, "unknown_key", fmt.Sprintf("the queue has no setting %q; it has wait and limit", args[0]))
		}
		// Written as d.String() gives it, so what the queue takes is what the contract's pattern takes.
		value, said := "", "its default"
		if !unset {
			if args[1] == "default" {
				return problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("default is no duration; `%s queue unset %s` puts the default back", a.ID, args[0]))
			}
			d, err := Duration(key, args[1])
			if err != nil {
				return err
			}
			value, said = d.String(), args[1]
		}
		what := fmt.Sprintf("set %s to %s in %s's config", key.Name, said, a.ID)
		if err := confirm(c, ask.Action{Type: ask.Settings, Name: key.Name, What: what}); err != nil {
			return err
		}
		door.Path = path
		if err := door.Set(keys(), key.Name, value); err != nil {
			if problem.Is(err, problem.TypeRefused) {
				return err // the door's refusal, at its line
			}
			return problem.Fail(problem.TypeFailed, serve.ReasonConfigUnreadable, fmt.Sprintf("%s could not be written: %v", key.Name, err))
		}
		data, err := settingsAt(path())
		if err != nil {
			return err
		}
		now := data.Limit
		if key.Name == WaitKey.Name {
			now = data.Wait
		}
		return out.Print(c.OutOrStdout(), "", SettingsKind, data, func(w io.Writer) {
			fmt.Fprintf(w, "%s is %s\n", key.Name, now.Value)
		})
	}
	return cmd
}

// settingsAt is the queue's two settings as the app's variables and config.yaml at path have them (load).
func settingsAt(path string) (SettingsData, error) {
	data, _, err := load(path)
	return data, err
}

// load is the queue's two settings as settings.Load reads them, the variable over config.yaml at path over the default, each in the form d.String() gives, and by key whether the variable or the file gave it; Set is the file's, as in config list. A value the queue would refuse is reported as the config that cannot be read.
func load(path string) (SettingsData, map[string]bool, error) {
	rows, err := settings.Load(path, keys())
	if err != nil {
		return SettingsData{}, nil, problem.Fail(problem.TypeFailed, serve.ReasonConfigUnreadable, err.Error())
	}
	var data SettingsData
	given := map[string]bool{}
	for _, r := range rows {
		key := WaitKey
		if r.Key == LimitKey.Name {
			key = LimitKey
		}
		d, err := Duration(key, r.Value)
		var p *problem.Problem
		if errors.As(err, &p) {
			return SettingsData{}, nil, problem.Fail(problem.TypeFailed, serve.ReasonConfigUnreadable, p.Detail)
		}
		given[r.Key] = r.Source != settings.SourceDefault
		s := Setting{Value: d.String(), Default: r.Default, Set: r.Set}
		switch r.Key {
		case WaitKey.Name:
			data.Wait = s
		case LimitKey.Name:
			data.Limit = s
		}
	}
	return data, given, nil
}
