// Package cli is the thing feature every app mounts at its root: `feature list`, `feature enable <id>` and `feature disable <id>`, and the same over HTTP, above features, so features imports neither serve nor ask.
package cli

import (
	"errors"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// ListKind is the kind of the `<app> feature list` answer, which enable and disable answer too; contracts mankit/v3 feature-list says what it holds.
const ListKind = "FeatureList"

// Command is the thing feature of app a, printed through serve's Printer so every app answers alike: list is the app's features, and enable and disable ask with confirm before they switch one.
func Command(a serve.App, list *features.List, confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "feature",
		Short: "List the switchable features, and switch one on or off on this machine",
		Long: "A feature is on unless something closes it: a license, this machine's NW_{PRODUCT}_FEATURE_{FEATURE}_OFF=true, the owner's switch, its start (a feature that starts off is on only once switched on), or another closer. Nothing opens what another closed.\n" +
			"`feature list` lists every feature, on or off, what closed it (BY) and what it covers;\n" +
			"`feature enable <id>` and `feature disable <id>` switch one on or off in " + a.Name() + "'s config, asking first, and print the list again.\n" +
			"An unknown feature is refused, with the list; a feature a license keeps closed, or this machine's variable keeps off, cannot be switched on.",
	}
	ls := &cobra.Command{Use: "list", Short: "List the features: each one on or off, what closed it, and what it covers", Args: cobra.NoArgs}
	lsOut := a.Printer(ls)
	ls.RunE = func(cc *cobra.Command, _ []string) error {
		if err := lsOut.Check(); err != nil {
			return err
		}
		return answer(cc, lsOut, list)
	}
	cmd.AddCommand(ls, switchCmd(a, list, confirm, true), switchCmd(a, list, confirm, false))
	return cmd
}

// switchCmd is `feature enable <id>`, or `feature disable <id>` when on is false.
func switchCmd(a serve.App, list *features.List, confirm func(*cobra.Command, ask.Action) error, on bool) *cobra.Command {
	c := &cobra.Command{Use: verb(on) + " <id>", Short: "Switch the feature id " + word(on), Args: cobra.ExactArgs(1)}
	out := a.Printer(c)
	ask.Flag(c)
	c.RunE = func(cc *cobra.Command, args []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		action, err := switching(a, list, args[0], on)
		if err != nil {
			return err
		}
		if err := confirm(cc, action); err != nil {
			return err
		}
		if err := set(list, args[0], on); err != nil {
			return err
		}
		return answer(cc, out, list)
	}
	return c
}

// switching is the question enable or disable asks before it switches the feature id, from the CLI and over HTTP alike, or the Problem why it cannot:
// not_found for an id the list does not hold, naming the ones it does, and refused for switching on a feature a lock keeps closed, the license or another (feature_locked),
// or this machine switched off with its variable, which the refusal names (feature_env_off).
func switching(a serve.App, list *features.List, id string, on bool) (ask.Action, error) {
	if err := list.Known(id); err != nil {
		return ask.Action{}, problem.Fail(problem.TypeNotFound, "", err.Error())
	}
	if on {
		lock, err := list.LockedBy(id)
		if err != nil {
			return ask.Action{}, err
		}
		if lock == features.License {
			return ask.Action{}, problem.Fail(problem.TypeRefused, features.ReasonLocked, fmt.Sprintf("the feature %s is closed by the license: no license opens it, so switching it on would change nothing; `license show` says where it is unlocked from", id))
		}
		if lock != "" {
			return ask.Action{}, problem.Fail(problem.TypeRefused, features.ReasonLocked, fmt.Sprintf("the feature %s is locked by %s: no switch opens it, so switching it on would change nothing", id, lock))
		}
		off, err := list.OffByEnv(id)
		if err != nil {
			return ask.Action{}, err
		}
		if off {
			name := a.FeatureOffVariable(id)
			return ask.Action{}, problem.Fail(problem.TypeRefused, features.ReasonEnvOff, fmt.Sprintf("the feature %s is off on this machine, as %s=%s says: switching it on would change nothing; unset %s and restart the server to switch it on", id, name, features.OffValue, name))
		}
	}
	return switchAction(a, id, on), nil
}

// switchAction is the one question switching the feature id asks, from the CLI and over HTTP alike, and the route's own when switching cannot make it.
func switchAction(a serve.App, id string, on bool) ask.Action {
	return ask.Action{Type: ask.Settings, Name: id, What: "switch the feature " + id + " " + word(on) + " in " + a.Name() + "'s config"}
}

// set switches the feature id; switching on without the values it needs fails, type failed and reason feature_needs_values as everywhere else, and nothing is kept.
func set(list *features.List, id string, on bool) error {
	err := list.Set(id, on)
	var nv *features.NeedsValues
	if errors.As(err, &nv) {
		return problem.Fail(problem.TypeFailed, features.ReasonNeedsValues, nv.Error())
	}
	return err
}

func verb(on bool) string { return map[bool]string{true: "enable", false: "disable"}[on] }
func word(on bool) string { return map[bool]string{true: "on", false: "off"}[on] }

// answer prints the feature list answer: the envelope with -o json or yaml, else its table.
func answer(cc *cobra.Command, out serve.Printer, list *features.List) error {
	states, err := list.States()
	if err != nil {
		return err
	}
	return out.Print(cc.OutOrStdout(), "", ListKind, features.StateList(states), func(w io.Writer) {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "FEATURE\tTIER\tON\tBY\tCOVERS")
		for _, s := range states {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.ID, s.TierOrFree(), word(s.On), s.By, s.Covers)
		}
		_ = tw.Flush()
	})
}
