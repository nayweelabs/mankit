// Package prefs is what an app keeps beside mankit's settings: asking in the confirm styles of its config.yaml, and where its files are.
package prefs

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
)

// UseDefault, given as a style, removes the type, so its default holds.
const UseDefault = "default"

// Asker asks before a change, in the style resolved for its type, and saves never in the app's config when the user asks to stop asking.
type Asker struct {
	Config  func() string                                                   // the app's config.yaml, where a remembered answer is saved
	Read    func() string                                                   // where the styles are read until Migrate ran, e.g. home.Current; nil is Config
	Change  func(*cobra.Command, ask.Action, ask.Style) (ask.Answer, error) // nil is ask.Change
	Migrate func() error                                                    // copies the app's old files once, after the yes and before anything is written; nil for none
}

// Ask asks before cmd makes a: the app's style for its type, else a's default; a no is an ask.ErrRefused and writes nothing.
// A dry run (--dry-run) asks nothing and writes nothing, as the change it is about is not made.
//
// Deprecated: Ask keeps "never ask again" at the yes, before the change runs, so a change that then fails still stops the question; use Make.
func (k Asker) Ask(cmd *cobra.Command, a ask.Action) error {
	return k.Make(cmd, a, func() error { return nil })
}

// Make asks before cmd makes a, as Ask does, then makes it with change and keeps "never ask again" only once change worked (ask.Keep), as serve does:
// a change that fails keeps nothing, so the question stays on, and Make returns its error. A no is an ask.ErrRefused and change does not run.
// A dry run (--dry-run) asks nothing and keeps nothing, and change runs, to show what it would do.
func (k Asker) Make(cmd *cobra.Command, a ask.Action, change func() error) error {
	if dryRun(cmd) {
		return change()
	}
	style, _, err := resolve(k.read(), a)
	if err != nil {
		return err
	}
	asker := k.Change
	if asker == nil {
		asker = ask.Change
	}
	answer, err := asker(cmd, a, style)
	if err != nil {
		return err
	}
	if k.Migrate != nil {
		if err := k.Migrate(); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: old files not copied: %v\n", err)
		}
	}
	var made error
	path := k.Config()
	_ = ask.Keep(a, answer.Remember, func() bool { made = change(); return made == nil }, func(t ask.Type) error {
		if err := ask.Remember(path, t); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s will still ask: %v\n", t, err)
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "%s no longer asks (set in %s)\n", t, path)
		return nil
	})
	return made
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
