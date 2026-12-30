package disk

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go.naywee.com/mankit/v5/home"
)

// Named names a place in the data folder relative to it, the folder itself "the data folder", and leaves any other place as given; Says names a path or link error's places so (R21).
func TestNamedAndSays(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "data"))
	root, err := home.Data()
	if err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(root, "..") + string(filepath.Separator) + ".." + string(filepath.Separator) + "other"
	for _, c := range []struct{ name, at, want string }{
		{"inside", filepath.Join(root, "acme", "reports", "r.json"), "acme/reports/r.json"},
		{"equal", root, "the data folder"},
		{"equal, with a slash", root + string(filepath.Separator), "the data folder"},
		{"next to it", root + "2" + string(filepath.Separator) + "acme", root + "2" + string(filepath.Separator) + "acme"},
		{"a ../ escape", escape, escape},
		{"..foo inside", filepath.Join(root, "..foo"), "..foo"},
		{"relative", "acme/config.yaml", "acme/config.yaml"},
	} {
		if got := Named(c.at); got != c.want {
			t.Errorf("%s: Named(%q) = %q, want %q", c.name, c.at, got, c.want)
		}
	}
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"a path error", &fs.PathError{Op: "open", Path: filepath.Join(root, "acme"), Err: ErrLink}, "open acme: leads through a link"},
		{"a path error with no Err", &fs.PathError{Op: "open", Path: root}, "open the data folder: <nil>"},
		{"a link error", &os.LinkError{Op: "rename", Old: filepath.Join(root, "acme", "a"), New: "b", Err: fs.ErrExist}, "rename acme/a b: " + fs.ErrExist.Error()},
		{"a link error with no Err", &os.LinkError{Op: "rename", Old: root, New: filepath.Join(root, "acme")}, "rename the data folder acme: <nil>"},
		{"another error", fs.ErrNotExist, fs.ErrNotExist.Error()},
		{"nil", nil, "<nil>"},
		{"a nil path error", (*fs.PathError)(nil), "<nil>"},
		{"a nil link error", (*os.LinkError)(nil), "<nil>"},
	} {
		if got := Says(c.err); got != c.want {
			t.Errorf("%s: Says = %q, want %q", c.name, got, c.want)
		}
	}
}
