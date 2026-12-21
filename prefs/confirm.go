// Package prefs is what an app keeps beside mankit's settings: asking in the confirm styles of its config.yaml, and where its files are.
package prefs

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/settings"
)

// UseDefault, given as a style, removes the type, so its default holds.
const UseDefault = "default"

// Asker asks before a change, in the style resolved for its type, and saves never in the app's config when the user asks to stop asking.
type Asker struct {
	Config  func() string                                                   // the app's config.yaml, where a remembered answer is saved
	Read    func() string                                                   // where the styles are read until Migrate ran, e.g. home.Current; nil is Config
	Change  func(*cobra.Command, ask.Action, ask.Style) (ask.Answer, error) // nil is ask.Change
	Migrate func() error                                                    // copies the app's old files once, after the yes and before anything is written; nil for none
	// Door is the app's config door, whose Schema and Check a remembered answer, and every confirm.<type> the routes set (Options.Asker), is checked by before it is written (settings.Door.Edit); its Path is Config. The zero Door checks against no schema.
	Door settings.Door
}

// Ask asks before cmd makes a: the app's style for its type, else a's default; a no is an ask.ErrRefused and writes nothing.
// A dry run (--dry-run) asks nothing and writes nothing, as the change it is about is not made.
//
// Deprecated: Ask keeps "never ask again" at the yes, before the change runs, so a change that then fails still stops the question; use AskDone.
func (k Asker) Ask(cmd *cobra.Command, a ask.Action) error {
	done, err := k.AskDone(cmd, a)
	if err != nil {
		return err
	}
	done(nil)
	return nil
}

// AskDone asks as Ask does but keeps nothing yet: the app makes the change and then calls done with its error, and done keeps "never ask again"
// only if that error is nil (ask.Keep), the moment serve keeps it too; a change that failed keeps nothing, so the question stays on.
// done is never nil, so the app may call it whatever happened; on a no (an ask.ErrRefused), an error or a dry run it keeps nothing.
func (k Asker) AskDone(cmd *cobra.Command, a ask.Action) (done func(error), err error) {
	none := func(error) {}
	if dryRun(cmd) {
		return none, nil
	}
	style, _, err := resolve(k.read(), a)
	if err != nil {
		return none, err
	}
	change := k.Change
	if change == nil {
		change = ask.Change
	}
	answer, err := change(cmd, a, style)
	if err != nil {
		return none, err
	}
	if k.Migrate != nil {
		if err := k.Migrate(); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: old files not copied: %v\n", err)
		}
	}
	path := k.Config()
	return func(made error) {
		_ = ask.Keep(a, answer.Remember, made == nil, func(t ask.Type) error {
			if err := k.Remember(t); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s will still ask: %v\n", t, err)
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "%s no longer asks (set in %s)\n", t, path)
			return nil
		})
	}, nil
}

// Remember keeps ask.Remembered(t) in the app's config, under its key settings.Confirm(t).Name, through the Asker's Door (settings.Door.Set):
// a file the Door's Schema or Check refuses is refused, type refused, and nothing is written. Use it where ask.Remember would write without the door, such as serve's Site.Remember.
func (k Asker) Remember(t ask.Type) error {
	p := ask.Remembered(t)
	return k.door().Set(nil, settings.Confirm(p.Type).Name, string(p.Style))
}

// door is the Asker's Door over its Config, the one way it writes the config.
func (k Asker) door() settings.Door {
	d := k.Door
	d.Path = k.Config
	return d
}

// dryRun reports whether cmd runs with --dry-run, so it changes nothing.
func dryRun(cmd *cobra.Command) bool {
	f := cmd.Flag("dry-run")
	return f != nil && f.Value.String() == "true"
}

// read is the file the styles are read from now.
func (k Asker) read() string {
	if k.Read != nil {
		return k.Read()
	}
	return k.Config()
}

// ConfirmKind is the kind of the `confirm list` answer; contracts mankit/v3 confirm-list says what each field of Confirm and Row means.
const ConfirmKind = "ConfirmList"

// Confirm is the `confirm list` answer: the file the styles are read from, and one row per type.
type Confirm struct {
	File string `json:"file" yaml:"file"`
	Rows []Row  `json:"rows" yaml:"rows"`
}

// Row is one type's style in use, where it comes from, its default, and how a change of that type to the system itself asks.
type Row struct {
	Type    ask.Type   `json:"type" yaml:"type"`
	Style   ask.Style  `json:"style" yaml:"style"`
	Source  ask.Source `json:"source" yaml:"source"`
	Default ask.Style  `json:"default" yaml:"default"`
	System  ask.Style  `json:"system,omitempty" yaml:"system,omitempty"` // only for a type in Options.System
	Note    string     `json:"note,omitempty" yaml:"note,omitempty"`
}

// Rows is the style in use for each of types: the app's config at path, else the default; system are the types some verb of which changes the system itself.
func Rows(path string, types, system []ask.Type) ([]Row, error) {
	product, err := ask.Load(path)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(types))
	for _, t := range types {
		a := ask.Action{Type: t}
		s, src := ask.Resolve(a, product)
		r := Row{Type: t, Style: s, Source: src, Default: ask.Default(a)}
		if slices.Contains(system, t) {
			r.System, _ = ask.Resolve(ask.Action{Type: t, System: true}, product)
			r.Note = systemNote(s, src)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// systemNote is how a change to the system itself asks when the type's style does not hold for it: by default, and over a never.
func systemNote(s ask.Style, src ask.Source) string {
	switch {
	case s == ask.Never:
		return "a change to the system itself still asks for the name"
	case src == ask.FromDefault:
		return "a change to the system itself asks for the name"
	}
	return ""
}

// text is the style as a table shows it, with its note.
func (r Row) text() string {
	if r.Note == "" {
		return string(r.Style)
	}
	return string(r.Style) + " — " + r.Note
}

// resolve is the style in use for a and where it comes from.
func resolve(path string, a ask.Action) (ask.Style, ask.Source, error) {
	product, err := ask.Load(path)
	if err != nil {
		return "", "", err
	}
	s, src := ask.Resolve(a, product)
	return s, src, nil
}
