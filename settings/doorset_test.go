package settings_test

import (
	"errors"
	"testing"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// schemaDoor is the config door of the app example at path, checked against mankit's app-config schema.
func schemaDoor(path string) settings.Door {
	return settings.Door{Path: func() string { return path }, Schema: "mankit/v3/app-config.schema.json"}
}

// A set that leaves a file the door's schema refuses, such as one written by hand, is refused and writes nothing, a confirm.<type> too.
func TestTheDoorsSetRefusesWhatTheSchemaRefuses(t *testing.T) {
	const bad = "theme: Nord Bad\n"
	for _, kv := range [][2]string{{"background", "dark"}, {"confirm.edit", "never"}} {
		path := inExample(t, bad)
		err := schemaDoor(path).Set(settings.Keys("example"), kv[0], kv[1])
		if !problem.Is(err, problem.TypeRefused) {
			t.Errorf("set %s = %v, want refused", kv[0], err)
		}
		if got := text(t, path); got != bad {
			t.Errorf("set %s wrote:\n%s", kv[0], got)
		}
	}
}

// A set the door's schema takes is written.
func TestTheDoorsSetWritesWhatTheSchemaTakes(t *testing.T) {
	path := inExample(t, "theme: nord\n")
	if err := schemaDoor(path).Set(settings.Keys("example"), "background", "dark"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); got != "theme: nord\nbackground: dark\n" {
		t.Fatalf("file:\n%s", got)
	}
}

// The app's Check sees the whole file the set would write, and what it refuses is refused at its line, writing nothing.
func TestTheDoorsSetAsksTheAppsCheck(t *testing.T) {
	path := inExample(t, "theme: nord\n")
	var seen string
	d := settings.Door{Path: func() string { return path }, Check: func(_ string, text []byte) error {
		seen = string(text)
		return errors.New("line 2: example takes no dark background")
	}}
	err := d.Set(settings.Keys("example"), "background", "dark")
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].Line != 2 {
		t.Fatalf("set = %v (%+v), want refused at line 2", err, p)
	}
	if seen != "theme: nord\nbackground: dark\n" {
		t.Errorf("check saw:\n%s", seen)
	}
	if got := text(t, path); got != "theme: nord\n" {
		t.Errorf("file:\n%s", got)
	}
}

// Without a Schema or Check nothing changes: settings.Set and a bare door's Set write as before, on a file a schema would refuse too.
func TestASetWithoutASchemaWritesAsBefore(t *testing.T) {
	for name, set := range map[string]func(path string) error{
		"settings.Set": func(path string) error { return settings.Set(path, settings.Keys("example"), "background", "dark") },
		"Door.Set": func(path string) error {
			return settings.Door{Path: func() string { return path }}.Set(settings.Keys("example"), "background", "dark")
		},
	} {
		path := inExample(t, "theme: Nord Bad\n")
		if err := set(path); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := text(t, path); got != "theme: Nord Bad\nbackground: dark\n" {
			t.Errorf("%s wrote:\n%s", name, got)
		}
	}
}
