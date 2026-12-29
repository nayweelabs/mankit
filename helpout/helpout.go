// Package helpout gives a cobra app the shared help layout (H-1) for `<app> help` and `<app> --help`, for `<app> <thing> help` at every level, and for a usage mistake.
package helpout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/mattn/go-runewidth"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/diagnose"
	"go.naywee.com/mankit/v5/settings"
)

// Info is what an app says about itself; the commands and flags come from cobra.
type Info struct {
	What  string   // one line: what the app is
	Start []string // how to start it and where to run it
	More  string   // the repository URL
	// Answer, when set, gives c the app's -o and --contract flags and prints c's answer as the app's other commands do, so help -o json is the app's envelope: an app passes func(c *cobra.Command) helpout.Answerer { return app.Printer(c) }; it must not hold its root (use c.Root()), or that root is kept for good.
	Answer func(c *cobra.Command) Answerer
}

// applied is the Info Apply was given for each root, so Execute gives a thing added after Apply the same help verb; the key is weak, so a root that is done is not kept.
var applied sync.Map // weak.Pointer[cobra.Command] → Info

// Apply makes the help and usage of root and of every thing under it, a command with commands of its own, the H-1 layout, and gives help -o json and yaml; a verb's own help stays cobra's.
func Apply(root *cobra.Command, info Info) {
	key := weak.Make(root)
	if _, had := applied.Swap(key, info); !had {
		runtime.AddCleanup(root, func(k weak.Pointer[cobra.Command]) { applied.Delete(k) }, key)
	}
	answerHelp(root, info)
	addThingHelp(root, info)
	verbHelp, verbUsage := root.HelpFunc(), root.UsageFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		if !laidOut(root, c) {
			verbHelp(c, args)
			return
		}
		write(c.OutOrStdout(), root, c, info)
	})
	root.SetUsageFunc(func(c *cobra.Command) error {
		if !laidOut(root, c) {
			return verbUsage(c)
		}
		write(c.OutOrStderr(), root, c, info)
		return nil
	})
}

// laidOut says whether c's help is the layout: root's, and every thing's.
func laidOut(root, c *cobra.Command) bool { return c == root || c.HasAvailableSubCommands() }

// mistake is a usage mistake on cmd: the arguments do not fit it.
type mistake struct {
	cmd *cobra.Command
	err error
}

func (m *mistake) Error() string { return m.err.Error() }

// Printed is a failure the command has already given in full, in its answer: Execute exits 1 and nothing more is printed, so an -o json answer stays one envelope.
type Printed struct{ Err error }

func (p Printed) Error() string { return p.Err.Error() }
func (p Printed) Unwrap() error { return p.Err }

// Execute runs root: 0 when it went well, 2 after printing a usage mistake and its usage to stderr, 3 and the error for an ask refusal, 1 and no error for a failure already Printed, 1 and the run-time error otherwise.
// Every command takes --diagnose (diagnose.Flag): the run also writes a report and names its path on stderr, at the end.
// In human output a run-time error ends with diagnose.Hint, or with the report's path when one was written; it still wraps the error, so errors.Is and errors.As find it. With -o json or yaml it is untouched.
func Execute(ctx context.Context, root *cobra.Command) (code int, err error) {
	diagnose.AddFlag(root)
	run := diagnose.Begin()
	defer run.End()
	cmd, code, err, ran := runRoot(ctx, root)
	return diagnosed(run, cmd, code, err, ran)
}

// runRoot is Execute's run of root, before the report: the command found, the code and error as Execute gives them, and the error the command ran into.
func runRoot(ctx context.Context, root *cobra.Command) (_ *cobra.Command, code int, err, ran error) {
	root.SilenceErrors, root.SilenceUsage = true, true
	root.InitDefaultHelpCmd()
	info, _ := applied.Load(weak.Make(root))
	given, _ := info.(Info)
	addThingHelp(root, given)
	root.SetFlagErrorFunc(func(c *cobra.Command, err error) error { return &mistake{c, err} })
	wrapArgs(root)
	if help, _, err := root.Find([]string{"help"}); err == nil && help != root {
		rejectUnknownTopics(root, help)
	}
	cmd, err := root.ExecuteContextC(ctx)
	if cmd == nil {
		cmd = root
	}
	var m *mistake
	switch {
	case err == nil:
		return cmd, 0, nil, nil
	case errors.As(err, &m):
		cmd = m.cmd
	case errors.Is(err, ask.ErrRefused):
		return cmd, 3, err, err
	case errors.As(err, new(Printed)):
		return cmd, 1, nil, err
	case cmd != root || !root.TraverseChildren || !isFlagError(err):
		return cmd, 1, err, err
	}
	w := cmd.ErrOrStderr()
	fmt.Fprintln(w, "error:", err)
	fmt.Fprint(w, cmd.UsageString())
	return cmd, 2, nil, err
}

// diagnosed writes run's report when cmd was given --diagnose, and ends a human run-time error with the hint or the report's path.
func diagnosed(run *diagnose.Run, cmd *cobra.Command, code int, err, ran error) (int, error) {
	human := !machine(cmd)
	if !diagnose.Asked(cmd) {
		if code == 1 && err != nil && human {
			err = hinted{err, diagnose.Hint}
		}
		return code, err
	}
	line := "diagnostics report: "
	path, werr := run.Write(cmd, code, ran)
	if werr != nil {
		line = "diagnostics report not written: "
		path = werr.Error()
	}
	// After the error, as the app prints it after Execute returns; else last on stderr now.
	if err != nil && human {
		return code, hinted{err, line + path}
	}
	fmt.Fprintln(cmd.ErrOrStderr(), line+path)
	return code, err
}

// machine says whether cmd answers in JSON or YAML (-o), where an error is never changed.
func machine(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup("output")
	if f == nil {
		f = cmd.Flags().ShorthandLookup("o")
	}
	return f != nil && (f.Value.String() == "json" || f.Value.String() == "yaml")
}

// hinted is a run-time error with one more line for the person reading it; errors.Is and errors.As see the error it holds.
type hinted struct {
	err  error
	line string
}

func (h hinted) Error() string { return h.err.Error() + "\n" + h.line }
func (h hinted) Unwrap() error { return h.err }

// wrapArgs makes every command's Args error a usage mistake; a command with verbs takes no other word unless its Args says so.
// A command with verbs and no Run gets one that shows its help, so its PersistentPreRun hooks now run first.
func wrapArgs(c *cobra.Command) {
	if c.HasSubCommands() {
		if c.Args == nil {
			c.Args = noVerb
		}
		if !c.Runnable() {
			c.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
		}
	}
	// Every command's, as cobra checks the arguments once they and the flags are parsed, before the command runs: its secrets are kept out of the logs from then on.
	check := c.Args
	c.Args = func(cmd *cobra.Command, args []string) error {
		diagnose.HideSecrets(cmd)
		if check == nil {
			return nil
		}
		if err := check(cmd, args); err != nil {
			return &mistake{cmd, err}
		}
		return nil
	}
	for _, sub := range c.Commands() {
		wrapArgs(sub)
	}
}

// noVerb refuses any word: it names the first and, as cobra does, the verbs it may have meant.
func noVerb(c *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	msg := fmt.Sprintf("unknown command %q for %q", args[0], c.CommandPath())
	if s := c.SuggestionsFor(args[0]); len(s) > 0 && !c.Root().DisableSuggestions {
		msg += "\n\nDid you mean this?\n\t" + strings.Join(s, "\n\t")
	}
	return errors.New(msg)
}

// addThingHelp gives every thing under root that has none a help verb, so `<app> <thing> help` shows the thing's layout as `<app> help <thing>` does, and with -o json or yaml the same answer through info.Answer.
// Apply gives them with the app's Info, and Execute, with the Info Apply kept for root, to a thing added after Apply.
func addThingHelp(root *cobra.Command, info Info) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if sub.HasSubCommands() && child(sub, "help") == nil {
				help := &cobra.Command{
					Use:   "help",
					Short: "Help about " + sub.Name(),
					Args:  cobra.NoArgs,
					RunE:  func(c *cobra.Command, _ []string) error { return c.Parent().Help() },
				}
				giveOutput(root, help, info, func([]string) (*cobra.Command, error) { return sub, nil })
				sub.AddCommand(help)
			}
			walk(sub)
		}
	}
	walk(root)
}

// rejectUnknownTopics makes `help <topic>` a usage mistake on root when no command matches the topic.
func rejectUnknownTopics(root, help *cobra.Command) {
	run, runE := help.Run, help.RunE
	help.RunE = func(c *cobra.Command, args []string) error {
		if _, rest, err := root.Find(args); err != nil || len(rest) > 0 {
			return &mistake{root, fmt.Errorf("unknown help topic %q", strings.Join(args, " "))}
		}
		if runE != nil {
			return runE(c, args)
		}
		run(c, args)
		return nil
	}
}

// isFlagError is pflag's own error, as TraverseChildren returns it for a flag before the verb, bypassing FlagErrorFunc.
func isFlagError(err error) bool {
	switch err.(type) {
	case *pflag.NotExistError, *pflag.ValueRequiredError, *pflag.InvalidValueError, *pflag.InvalidSyntaxError:
		return true
	}
	return false
}

// write prints c's layout: what, Start, Commands, Flags, Environment (root's alone), More; an empty section is left out. A thing's first line is its own short line, and Start is root's alone.
func write(w io.Writer, root, c *cobra.Command, info Info) {
	what := info.What
	if c != root {
		what = c.Short
	}
	if what == "" {
		fmt.Fprintln(w, c.CommandPath())
	} else {
		fmt.Fprintf(w, "%s: %s\n", c.CommandPath(), what)
	}
	if c == root && len(info.Start) > 0 {
		fmt.Fprint(w, "\nStart:\n")
		for _, line := range info.Start {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
	var verbs []*cobra.Command
	width := 0
	for _, sub := range c.Commands() {
		if sub.IsAvailableCommand() || sub.Name() == "help" {
			verbs = append(verbs, sub)
			width = max(width, runewidth.StringWidth(sub.Name()))
		}
	}
	if len(verbs) > 0 {
		fmt.Fprint(w, "\nCommands:\n")
		for _, sub := range verbs {
			fmt.Fprintf(w, "  %s   %s\n", runewidth.FillRight(sub.Name(), width), sub.Short)
		}
	}
	own := pflag.NewFlagSet(c.Name(), pflag.ContinueOnError)
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		switch {
		case f.Name == "help":
		case f.Name == diagnose.Flag && c == root:
			// Hidden from every verb's help, named once here.
			shown := *f
			shown.Hidden = false
			own.AddFlag(&shown)
		default:
			own.AddFlag(f)
		}
	})
	if lines := own.FlagUsages(); lines != "" {
		fmt.Fprintf(w, "\nFlags:\n%s", lines)
	}
	if c == root {
		writeEnvironment(w, root)
	}
	if info.More != "" {
		fmt.Fprintf(w, "\nMore: %s\n", info.More)
	}
}

// actorHelp is what NW_ACTOR does, as the help says it.
const actorHelp = "who runs a command, such as an agent's name; otherwise the git user, otherwise the system user; a name for the record, not a login"

// writeEnvironment prints the variables every command of the app reads: NW_ACTOR, then the own variable (settings.Variable) of each writable setting the app reads through settings.Load (Key.Loaded), from the keys it gave diagnose.Use; only names and what they do, never a value.
// They are grouped as config list groups their keys (settings.Group), a heading line over each group, NW_ACTOR under General.
func writeEnvironment(w io.Writer, root *cobra.Command) {
	a := diagnose.Used()
	rows := [][2]string{{actor.Variable, actorHelp}}
	names := []string{""}
	for _, k := range a.Keys {
		if !k.ReadOnly && k.Loaded {
			rows = append(rows, [2]string{settings.Variable(a.IDOf(root), k.Name), k.Help})
			names = append(names, k.Name)
		}
	}
	width := 0
	for _, r := range rows {
		width = max(width, runewidth.StringWidth(r[0]))
	}
	fmt.Fprint(w, "\nEnvironment:\n")
	groups, members := settings.Grouped(names)
	for g, name := range groups {
		fmt.Fprintln(w, "  "+name)
		for _, i := range members[g] {
			fmt.Fprintln(w, strings.TrimRight("    "+runewidth.FillRight(rows[i][0], width)+"   "+rows[i][1], " "))
		}
	}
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
