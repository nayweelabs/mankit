package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/features/config"
	"go.naywee.com/mankit/v5/internal/configdoc/configdoctest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

var all = []features.Feature{
	{ID: "export", Title: "Export", Covers: "files"},
	{ID: "tracing", Title: "Tracing", Covers: "traces", StartsOff: true},
	{ID: "sync", Title: "Sync", Covers: "copies", StartsOff: true, Tier: features.Enterprise},
}

// appPath is a config.yaml in a folder named by the product ID designer, so a new file is designer's Resource.
func appPath(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "designer")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "config.yaml")
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func lists(t *testing.T, s features.Store) (off, on []string) {
	t.Helper()
	off, err := s.Off()
	if err != nil {
		t.Fatal(err)
	}
	if on, err = s.On(); err != nil {
		t.Fatal(err)
	}
	return off, on
}

// A missing file switches nothing, and switching a feature on that is on writes no file.
func TestAMissingFileSwitchesNothing(t *testing.T) {
	path := appPath(t)
	s := config.Store(path, all)
	if off, on := lists(t, s); len(off) != 0 || len(on) != 0 {
		t.Fatalf("off %v, on %v", off, on)
	}
	if err := s.Keep("export", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a switch that changes nothing wrote the file: %v", err)
	}
}

// A feature that starts on is kept in features.off while off; switched back on, the list and then features go, and the file stays a Resource of the app.
func TestAFeatureIsKeptInOffWhileOff(t *testing.T) {
	path := appPath(t)
	s := config.Store(path, all)
	if err := s.Keep("export", true); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if !strings.Contains(got, "apiVersion: naywee/designer/config/v1") || !strings.Contains(got, "spec:\n  features:\n    off:\n      - export\n") {
		t.Fatalf("file:\n%s", got)
	}
	if off, on := lists(t, s); !reflect.DeepEqual(off, []string{"export"}) || len(on) != 0 {
		t.Fatalf("off %v, on %v", off, on)
	}
	if err := s.Keep("export", false); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); strings.Contains(got, "features") || !strings.Contains(got, "spec:") {
		t.Fatalf("file after switching back on:\n%s", got)
	}
}

// A feature that waits for the owner's on is kept only in features.on while on, and in neither list once off; an enterprise one never waits, so it is kept in off.
func TestAFeatureThatStartsOffIsKeptInOnWhileOn(t *testing.T) {
	path := appPath(t)
	s := config.Store(path, all)
	for _, step := range []struct {
		id      string
		off     bool
		wantOff []string
		wantOn  []string
	}{
		{"tracing", false, []string{}, []string{"tracing"}},
		{"sync", true, []string{"sync"}, []string{"tracing"}},
		{"tracing", true, []string{"sync"}, []string{}},
	} {
		if err := s.Keep(step.id, step.off); err != nil {
			t.Fatal(err)
		}
		if off, on := lists(t, s); !reflect.DeepEqual(off, step.wantOff) || !reflect.DeepEqual(on, step.wantOn) {
			t.Fatalf("after %s off=%v: off %v, on %v; want %v, %v", step.id, step.off, off, on, step.wantOff, step.wantOn)
		}
	}
}

// Every other key, comment and the bare form are kept.
func TestASwitchKeepsTheRestOfTheFile(t *testing.T) {
	path := appPath(t)
	if err := os.WriteFile(path, []byte("# mine\ntheme: dark # kept\nfeatures:\n  off: [tracing]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.Store(path, all).Keep("export", true); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	for _, want := range []string{"# mine", "theme: dark # kept", "tracing", "export"} {
		if !strings.Contains(got, want) {
			t.Fatalf("file lost %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "apiVersion") {
		t.Fatalf("a bare file was wrapped:\n%s", got)
	}
}

// A features key that is not a map, or a list that holds no ids, is refused naming its line, and nothing is written.
func TestABrokenFeaturesKeyIsRefused(t *testing.T) {
	for name, text := range map[string]string{
		"not a map":      "theme: dark\nfeatures: [export]\n",
		"not a list":     "features:\n  off: export\n",
		"not ids":        "features:\n  off:\n    - {id: export}\n",
		"spec not a map": "apiVersion: naywee/designer/config/v1\nkind: Config\nmetadata:\n  id: designer\nspec: [export]\n",
	} {
		path := appPath(t)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s := config.Store(path, all)
		if _, err := s.Off(); err == nil || !strings.Contains(err.Error(), "line ") {
			t.Errorf("%s: Off = %v, want a refusal naming the line", name, err)
		}
		if err := s.Keep("export", true); err == nil {
			t.Errorf("%s: Keep wrote", name)
		}
		if got := read(t, path); got != text {
			t.Errorf("%s: file changed:\n%s", name, got)
		}
	}
}

// Without a config folder every call is settings.ErrNoConfigDir.
func TestNoConfigFolder(t *testing.T) {
	s := config.Store("", all)
	if _, err := s.Off(); !errors.Is(err, settings.ErrNoConfigDir) {
		t.Fatalf("Off: %v", err)
	}
	if err := s.Keep("export", true); !errors.Is(err, settings.ErrNoConfigDir) {
		t.Fatalf("Keep: %v", err)
	}
}

// The list switched through the store reads its switches back, as feature enable and disable switch every app's.
func TestAListSwitchesThroughTheStore(t *testing.T) {
	path := appPath(t)
	list := features.New(all, config.Store(path, all))
	if err := list.Set("tracing", true); err != nil {
		t.Fatal(err)
	}
	if err := list.Set("export", false); err != nil {
		t.Fatal(err)
	}
	states, err := features.New(all, config.Store(path, all)).States()
	if err != nil {
		t.Fatal(err)
	}
	if states[0].On || states[0].By != features.Switch || !states[1].On || !states[2].On {
		t.Fatalf("states read afresh = %+v, want export off by switch, tracing and sync on", states)
	}
}

// An id written twice by hand leaves the list whole when switched back on, so no copy keeps it switched.
func TestSwitchingBackRemovesEveryCopy(t *testing.T) {
	path := appPath(t)
	if err := os.WriteFile(path, []byte("features:\n  off: [export, tracing, export]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := config.Store(path, all)
	if err := s.Keep("export", false); err != nil {
		t.Fatal(err)
	}
	if off, _ := lists(t, s); !reflect.DeepEqual(off, []string{"tracing"}) {
		t.Fatalf("off %v, want tracing alone", off)
	}
}

// Check takes what Store keeps and refuses an unknown feature or one in the wrong list, naming the line; an enterprise feature in features.on is taken.
func TestCheckRefusesAFeatureStoreWouldNotKeepThere(t *testing.T) {
	all := []features.Feature{{ID: "edit"}, {ID: "tracing", StartsOff: true}, {ID: "publishing-events", Tier: features.Enterprise}}
	path := filepath.Join(t.TempDir(), "designer", "config.yaml")
	for text, want := range map[string]string{
		"features:\n  off: [edit, publishing-events, mcp]\n  on: [tracing]\n": "",
		"features:\n  on:\n    - publishing-events\n":                         "",
		"features:\n  off:\n    - nope\n":                                     "line 3: features.off: unknown feature \"nope\"",
		"features:\n  off:\n    - tracing\n":                                  "line 3: features.off lists tracing, which belongs in features.on",
		"features:\n  on:\n    - edit\n":                                      "line 3: features.on lists edit, which belongs in features.off",
		"features: [edit]\n":                                                  "line 1: features is not a map",
	} {
		err := config.Check(path, []byte(text), all)
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
	// A list already widened, as a List's is, names mcp once in the refusal.
	err := config.Check(path, []byte("features:\n  off:\n    - nope\n"), features.WithBuiltIn(all))
	if err == nil || strings.Count(err.Error(), "mcp") != 1 {
		t.Errorf("widened list: %v, want mcp named once", err)
	}
}

// exampleDoor is the config door of the app example at path, checked against mankit's app-config schema.
func exampleDoor(path string) settings.Door {
	return settings.Door{Path: func() string { return path }, Schema: "mankit/v3/app-config.schema.json"}
}

// inExample is a config.yaml holding text in a folder named example.
func inExample(t *testing.T, text string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A switch through the door's store that leaves a file its schema refuses is refused, as feature enable and disable are, and writes nothing.
func TestADoorStoreRefusesWhatTheSchemaRefuses(t *testing.T) {
	const bad = "theme: Nord Bad\nfeatures:\n  off: [export]\n"
	for _, on := range []bool{true, false} {
		path := inExample(t, bad)
		list := features.New(all, config.DoorStore(exampleDoor(path), all))
		id := map[bool]string{true: "export", false: "tracing"}[on]
		if err := list.Set(id, on); !problem.Is(err, problem.TypeRefused) {
			t.Errorf("set %s %v = %v, want refused", id, on, err)
		}
		if got := read(t, path); got != bad {
			t.Errorf("set %s %v wrote:\n%s", id, on, got)
		}
	}
}

// A switch the door's schema takes is written.
func TestADoorStoreWritesWhatTheSchemaTakes(t *testing.T) {
	path := inExample(t, "theme: nord\nfeatures:\n  off: [export]\n")
	list := features.New(all, config.DoorStore(exampleDoor(path), all))
	if err := list.Set("export", true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != "theme: nord\n" {
		t.Fatalf("file:\n%s", got)
	}
}

// Store, with no Schema, switches as before, on a file a schema would refuse too.
func TestAStoreWithoutASchemaSwitchesAsBefore(t *testing.T) {
	path := inExample(t, "theme: Nord Bad\nfeatures:\n  off: [export]\n")
	if err := features.New(all, config.Store(path, all)).Set("export", true); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != configdoctest.InFull("theme: Nord Bad\n") {
		t.Fatalf("file:\n%s", got)
	}
}
