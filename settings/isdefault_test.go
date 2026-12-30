package settings_test

import (
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/settings"
)

// A set through a door on mankit's schema writes the file in full (G-CODE-9): each key it adds holds its default, so it is in the file (Set) and yet reads as default, not set by you; the key that was set to another value is set by you (D1113, D1135).
func TestAKeyAtItsDefaultReadsDefaultAfterAFullWrite(t *testing.T) {
	path := inExample(t, "")
	d := settings.Door{Path: func() string { return path }, Keys: settings.Keys("example"), Schema: configdoc.MankitSchema}
	if err := d.Set(d.Keys, "theme", "gruvbox"); err != nil {
		t.Fatal(err)
	}
	written := text(t, path)
	if !strings.Contains(written, "background: auto") || !strings.Contains(written, "theme: gruvbox") {
		t.Fatalf("not a full write:\n%s", written)
	}
	rows, err := d.Rows("example", d.Keys)
	if err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "background"); !r.Set || !r.IsDefault || r.Value != r.Default {
		t.Errorf("background at its default after a full write: %+v, want set and default", r)
	}
	if r := rowOf(t, rows, "theme"); !r.Set || r.IsDefault {
		t.Errorf("theme changed: %+v, want set by you, not default", r)
	}
	// Put back to its default by hand, the same value reads default again.
	if err := d.Set(d.Keys, "theme", ""); err != nil {
		t.Fatal(err)
	}
	if rows, err = d.Rows("example", d.Keys); err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "theme"); !r.IsDefault {
		t.Errorf("theme reset: %+v, want default", r)
	}
}

// Without a door's Schema a key compares with its own Default: an app's key the file holds at it reads default, another value set by you, as config list reads them (LoadFor).
func TestAnAppsKeyComparesWithItsOwnDefault(t *testing.T) {
	path := inExample(t, "colour: blue\nsize: large\n")
	keys := settings.Keys("example", settings.Key{Name: "colour", Default: "blue"}, settings.Key{Name: "size", Default: "small"})
	rows, err := settings.LoadFor("example", path, keys)
	if err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "colour"); !r.Set || !r.IsDefault {
		t.Errorf("colour at its default: %+v", r)
	}
	if r := rowOf(t, rows, "size"); !r.Set || r.IsDefault {
		t.Errorf("size changed: %+v", r)
	}
}
