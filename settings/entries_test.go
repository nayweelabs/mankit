package settings_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/settings"
)

// configFile is a config.yaml holding text in a folder of the test's own, which names no app.
func configFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Setting and unsetting an entry changes that entry alone: the other keys, their comments and their order stay.
func TestSetAndUnsetAnEntryKeepTheRest(t *testing.T) {
	path := configFile(t, "# my config\ntheme: nord # the colours\nkeys:\n  # open a repo\n  open: o\n  sync: s\nprefix: x\n")
	if err := settings.SetEntry(path, "keys", "sync", "z"); err != nil {
		t.Fatal(err)
	}
	if err := settings.SetEntry(path, "markers", "dirty", map[string]string{"letter": "M", "color": "red"}); err != nil {
		t.Fatal(err)
	}
	if err := settings.UnsetEntry(path, "keys", "open"); err != nil {
		t.Fatal(err)
	}
	want := "# my config\ntheme: nord # the colours\nkeys:\n  sync: z\nprefix: x\nmarkers:\n  dirty:\n    color: red\n    letter: M\n"
	if got := text(t, path); got != want {
		t.Fatalf("file = %q, want %q", got, want)
	}
}

// A missing map is made, and a missing file too, in its app's Resource form.
func TestSetEntryMakesTheMap(t *testing.T) {
	path := appConfig(t, "formone", "")
	if err := settings.SetEntry(path, "keys", "open", "o"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); !strings.HasSuffix(got, "spec:\n  keys:\n    open: o\n") {
		t.Fatalf("file = %q", got)
	}
}

// Removing the last entry removes the map; removing a missing one changes nothing.
func TestUnsetEntryRemovesAnEmptyMap(t *testing.T) {
	path := configFile(t, "theme: nord\nkeys:\n  open: o\n")
	if err := settings.UnsetEntry(path, "keys", "open"); err != nil {
		t.Fatal(err)
	}
	if err := settings.UnsetEntry(path, "markers", "dirty"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); got != "theme: nord\n" {
		t.Fatalf("file = %q", got)
	}
}

// An app that names config form v2 gets its entries written in v2, and a file in an older form is refused and left as it was.
func TestEntriesAreWrittenInTheAppsForm(t *testing.T) {
	path := appConfig(t, "formtwo", "")
	if err := settings.SetEntry(path, "keys", "open", "o"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); !strings.HasPrefix(got, "apiVersion: naywee/formtwo/config/v2\n") || !strings.HasSuffix(got, "  keys:\n    open: o\n") {
		t.Fatalf("file = %q", got)
	}
	old := "theme: nord\n"
	path = appConfig(t, "formtwo", old)
	if err := settings.SetEntry(path, "keys", "open", "o"); err == nil {
		t.Fatal("SetEntry wrote a file in the older form")
	}
	if got := text(t, path); got != old {
		t.Fatalf("file rewritten: %q", got)
	}
}

// A key that holds no map is refused and the file is left as it was; an empty map or null key takes the entry; unsetting in a missing file makes none.
func TestEntryRefusalsKeepTheFile(t *testing.T) {
	scalar := "keys: x\n"
	path := configFile(t, scalar)
	if err := settings.SetEntry(path, "keys", "open", "o"); err == nil {
		t.Fatal("SetEntry wrote into a key that is no map")
	}
	if got := text(t, path); got != scalar {
		t.Fatalf("file rewritten: %q", got)
	}
	for _, in := range []string{"keys:\n", "keys: {}\n"} {
		path = configFile(t, in)
		if err := settings.SetEntry(path, "keys", "open", "o"); err != nil {
			t.Fatal(err)
		}
		if got := text(t, path); got != "keys:\n  open: o\n" {
			t.Fatalf("%q gave %q", in, got)
		}
	}
	if err := settings.SetEntry(path, "keys", "", "o"); err == nil {
		t.Fatal("SetEntry took an empty entry")
	}
	missing := filepath.Join(t.TempDir(), "config.yaml")
	if err := settings.UnsetEntry(missing, "keys", "open"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("UnsetEntry made a file")
	}
}
