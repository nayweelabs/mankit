package settings_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// The app formtwo names config form v2, as hubman does in its init.
func init() { settings.ConfigForm("formtwo", 2) }

// appConfig is the path of config.yaml in a folder named for the app id, holding text unless it is empty.
func appConfig(t *testing.T, id, text string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if text != "" {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// An app that names no form still writes config/v1.
func TestAConfigFormIsV1ByDefault(t *testing.T) {
	path := appConfig(t, "formone", "")
	if err := settings.Set(path, settings.Keys("formone"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); !strings.HasPrefix(got, "apiVersion: naywee/formone/config/v1\n") {
		t.Fatalf("file = %q", got)
	}
}

// An app that names v2 writes a new file in v2 and reads and writes it in that form.
func TestAnAppNamingV2ReadsAndWritesV2(t *testing.T) {
	path := appConfig(t, "formtwo", "")
	keys := settings.Keys("formtwo")
	if err := settings.Set(path, keys, "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if err := ask.Set(path, ask.Delete, ask.Never); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(path, keys, "background", "dark"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); !strings.HasPrefix(got, "apiVersion: naywee/formtwo/config/v2\n") {
		t.Fatalf("file = %q", got)
	}
	if r := row(t, path, "background"); r.Value != "dark" || !r.Set {
		t.Fatalf("background = %+v", r)
	}
	if styles, err := ask.Load(path); err != nil || styles[ask.Delete] != ask.Never {
		t.Fatalf("ask.Load = %v, %v", styles, err)
	}
}

// A file in an older form than the app's is refused, naming the file and the form, and left as it was.
func TestAnOlderConfigFormIsRefused(t *testing.T) {
	for name, old := range map[string]string{
		"v1":   "apiVersion: naywee/formtwo/config/v1\nkind: Config\nmetadata:\n  id: formtwo\nspec:\n  theme: nord\n",
		"bare": "theme: nord\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := appConfig(t, "formtwo", old)
			keys := settings.Keys("formtwo")
			_, err := settings.Load(path, keys)
			if !problem.Is(err, problem.TypeRefused) || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "naywee/formtwo/config/v2") {
				t.Fatalf("Load = %v", err)
			}
			if err := settings.Set(path, keys, "theme", "gruvbox"); !problem.Is(err, problem.TypeRefused) {
				t.Fatalf("Set = %v", err)
			}
			if err := ask.Set(path, ask.Delete, ask.Never); !problem.Is(err, problem.TypeRefused) {
				t.Fatalf("ask.Set = %v", err)
			}
			if got := text(t, path); got != old {
				t.Fatalf("file rewritten: %q", got)
			}
		})
	}
}
