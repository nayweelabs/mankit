// Package diagnose is the report `--diagnose` writes: every command of every app takes the flag (helpout.Execute adds it), runs as usual,
// and leaves a report of the run, safe to share, in the app's data folder under diagnostics/, whether it worked or failed.
// An app says who it is with Use, times its work with Step and adds what only it knows with Facts, marks secret arguments with SecretArgs; nothing else is needed.
package diagnose

import (
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/settings"
)

// Flag is the flag every command takes, written only here.
const Flag = "diagnose"

// Hint is the line a failing command's error ends with in human output, so the person knows how to make a report.
const Hint = "run again with --" + Flag + " to make a report"

// Kept is how many reports each app keeps; the oldest go first.
const Kept = 10

// maxSteps caps the steps one run keeps, so a long-running server does not grow without end.
const maxSteps = 1000

// App is what an app tells the report about itself; every field may be left empty.
type App struct {
	ID      string         // the product ID: the data folder the reports go to, the folders, the variables; empty is the command's name without nw-
	Version string         // the app's version; empty is the root command's Version, else the module's
	Keys    []settings.Key // the app's settings (settings.Keys), shown with where each value came from
	Project func() string  // the project root the run works in, when the app has one
}

var (
	mu    sync.Mutex
	app   App
	facts factsHook
	run   *Run
)

// Use tells the report who the app is; the app calls it once, before helpout.Execute.
func Use(a App) {
	mu.Lock()
	defer mu.Unlock()
	app = a
}

// Used is the App the app gave Use, the one home of its ID and settings keys for every reader, such as the root help that names their variables.
func Used() App {
	a, _ := current()
	return a
}

// IDOf is the app's product ID: ID, else the name of the app's root command without nw-.
func (a App) IDOf(root *cobra.Command) string {
	if a.ID != "" {
		return a.ID
	}
	return strings.TrimPrefix(root.Name(), "nw-")
}

// factsHook is the app's facts and their form.
type factsHook struct {
	form string
	f    func() any
}

// Facts sets what only the app knows, written in every report under the app's product id beside form, the form of those facts as <org>/<app>/<family>/v<n>, such as naywee/acme/diagnose-facts/v1, so the app versions them on its own (contracts mankit/v5 diagnostics-report).
// f runs only when a report is written; what it gives is written as a JSON object, its fields beside form, and a value that is no object as the field value. A later call replaces f; nil gives none.
// Never give file contents, tokens or license keys: the report is meant to be shared.
func Facts(form string, f func() any) {
	mu.Lock()
	defer mu.Unlock()
	facts = factsHook{form, f}
}

// secretArgs is the annotation SecretArgs puts on a command.
const secretArgs = "naywee.com/diagnose-secret-args"

// SecretArgs marks every positional argument of c secret, such as a license key or the file holding one: the report writes each as [redacted].
func SecretArgs(c *cobra.Command) {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[secretArgs] = "true"
}

// HideSecrets keeps the secrets cmd was given out of every log record and event from now on (redact.Keep): the values of the app's Secret settings, from a flag, a variable or the config file, and the arguments SecretArgs marks.
// A flag or setting only named like a secret is left out, as its value may be a word every log holds; the report still hides it.
// helpout.Execute calls it once cmd's flags and arguments are parsed, before it runs.
func HideSecrets(cmd *cobra.Command) {
	a, _ := current()
	secret := slices.DeleteFunc(slices.Clone(a.Keys), func(k settings.Key) bool { return !k.Secret })
	// A config file that cannot be read holds no secret to keep; the command says so itself when it reads it.
	_, hidden, _ := settingsOf(cmd, a.IDOf(cmd.Root()), secret)
	// settingsOf shows a secret's flag Hidden, so its values, each item of a repeatable one too, are read from the flag.
	for _, k := range secret {
		if f := cmd.Flags().Lookup(strings.ReplaceAll(k.Name, ".", "-")); f != nil && f.Changed {
			hidden.Add(f.Value.String())
			hidden.Add(items(f)...)
		}
	}
	if cmd.Annotations[secretArgs] != "" {
		hidden.Add(cmd.Flags().Args()...)
	}
	redact.Keep(hidden.List()...)
}

// Step marks the start of a step of the running command; calling what it returns ends the step with its error, nil when it worked.
// Outside a run it costs nothing, so a command calls it whether --diagnose was given or not.
// Step is for a CLI run: there is one run at a time, so steps a server takes while it answers requests side by side land in whichever run is newest.
func Step(name string) (end func(err error)) {
	mu.Lock()
	r := run
	mu.Unlock()
	if r == nil {
		return func(error) {}
	}
	start := time.Now()
	return func(err error) { r.add(name, start, time.Now(), err) }
}

// Run is one command's run, from Begin to Write.
type Run struct {
	start   time.Time
	prev    *Run
	mu      sync.Mutex
	steps   []StepTime
	dropped int
}

// Begin starts recording a run's steps; helpout.Execute calls it before the command runs, and End when it is over.
func Begin() *Run {
	mu.Lock()
	defer mu.Unlock()
	r := &Run{start: time.Now(), prev: run}
	run = r
	return r
}

// End stops recording r's steps; the run that was going on before it, such as a server's around a request's, records again.
func (r *Run) End() {
	mu.Lock()
	defer mu.Unlock()
	if run == r {
		run = r.prev
	}
}

func (r *Run) add(name string, start, end time.Time, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.steps) >= maxSteps {
		r.dropped++
		return
	}
	s := StepTime{Name: name, Start: start.UTC(), Millis: end.Sub(start).Milliseconds()}
	if err != nil {
		s.Error = err.Error()
	}
	r.steps = append(r.steps, s)
}

// Asked says whether cmd was given --diagnose.
func Asked(cmd *cobra.Command) bool {
	f := cmd.Flags().Lookup(Flag)
	return f != nil && f.Changed && f.Value.String() == "true"
}

// AddFlag gives root the persistent --diagnose flag, hidden from the verbs' own help, unless root already has one; helpout's layout names it in the root's help.
func AddFlag(root *cobra.Command) {
	if root.PersistentFlags().Lookup(Flag) != nil || root.Flags().Lookup(Flag) != nil {
		return
	}
	root.PersistentFlags().Bool(Flag, false, "also write a diagnostics report of this run, safe to share")
	_ = root.PersistentFlags().MarkHidden(Flag)
}

// current is the app and its facts hook, read once per report.
func current() (App, factsHook) {
	mu.Lock()
	defer mu.Unlock()
	return app, facts
}
