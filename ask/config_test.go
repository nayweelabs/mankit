package ask_test

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/ask"
)

func TestLoadAMissingFileSetsNothing(t *testing.T) {
	got, err := ask.Load(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil || len(got) != 0 {
		t.Fatalf("Load = %v, %v; want nothing set", got, err)
	}
}

func TestRememberSavesNeverAndKeepsTheRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("theme: nord # mine\nconfirm:\n  move: name\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ask.Remember(path, ask.Delete); err != nil {
		t.Fatal(err)
	}
	got, err := ask.Load(path)
	if want := map[ask.Type]ask.Style{ask.Move: ask.Name, ask.Delete: ask.Never}; err != nil || !maps.Equal(got, want) {
		t.Fatalf("Load = %v, %v; want %v", got, err, want)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "theme: nord # mine") {
		t.Errorf("the other keys changed:\n%s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600 kept", fi.Mode().Perm())
	}
}

func TestSetEmptyRemovesTheTypeAndAnEmptySection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := ask.Set(path, ask.Delete, ask.Name); err != nil {
		t.Fatal(err)
	}
	if err := ask.Set(path, ask.Delete, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "confirm") {
		t.Fatalf("file = %q, want no confirm section", b)
	}
}

func TestSetAndLoadRefuseWhatIsNotAStyle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := ask.Set(path, ask.Delete, "always"); err == nil {
		t.Error("Set took an unknown style")
	}
	if err := ask.Set(path, "drop", ask.Never); err == nil {
		t.Error("Set took an unknown type")
	}
	if err := os.WriteFile(path, []byte("confirm: {delete: always}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ask.Load(path); err == nil || !strings.Contains(err.Error(), "confirm.delete") {
		t.Errorf("Load = %v, want an error naming confirm.delete", err)
	}
}

// SetAll writes every pick in one edit of the file, or none when one is no style.
func TestSetAllWritesEveryPickOrNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := ask.SetAll(path, []ask.Pick{{ask.Delete, ask.Never}, {ask.Edit, ask.Name}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := ask.Load(path); got[ask.Delete] != ask.Never || got[ask.Edit] != ask.Name {
		t.Fatalf("styles = %v", got)
	}
	if err := ask.SetAll(path, []ask.Pick{{ask.Delete, ask.YesNo}, {ask.Edit, "sometimes"}}); err == nil {
		t.Fatal("a pick that is no style was taken")
	}
	if got, _ := ask.Load(path); got[ask.Delete] != ask.Never {
		t.Fatalf("a refused SetAll wrote: %v", got)
	}
}

// LoadText reads confirm: from a text in either form, as Load reads the file, and a refusal names the line.
func TestLoadTextReadsTheStylesAndNamesTheLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	got, err := ask.LoadText(path, []byte("apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  confirm:\n    delete: never\n"))
	if err != nil || got[ask.Delete] != ask.Never {
		t.Fatalf("LoadText = %v, %v", got, err)
	}
	for text, want := range map[string]string{
		"confirm:\n  delete: maybe\n":  "line 2: confirm.delete",
		"confirm:\n  nothing: never\n": "line 2: confirm.nothing is not a type of change",
		"confirm: [never]\n":           "line 1: confirm is not a map",
	} {
		if _, err := ask.LoadText(path, []byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

// Set, with no door and so no schema of the app's, writes the style alone: it never adds a key the app may refuse, as Designer refuses theme.
func TestSetAddsNoKeyTheAppMayRefuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "designer", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const text = "apiVersion: naywee/designer/config/v1\nkind: Config\nmetadata:\n  id: designer\nspec:\n  queue.wait: 30s\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ask.Set(path, ask.Edit, ask.Never); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != text+"  confirm:\n    edit: never\n" {
		t.Fatalf("wrote more than the style:\n%s", b)
	}
}

// SetAll writes nothing to a config.yaml a newer release of the app wrote, its metadata.contracts newer than this build's.
func TestSetAllWritesNothingToANewerFile(t *testing.T) {
	const newer = "apiVersion: naywee/app/config/v1\nkind: Config\nmetadata:\n  id: app\n  contracts: 99.0.0\nspec:\n  theme: nord\n"
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ask.SetAll(path, []ask.Pick{{Type: ask.Delete, Style: ask.Never}}); err == nil || !strings.Contains(err.Error(), "your settings were moved by a newer") {
		t.Fatalf("SetAll = %v, want refused as newer", err)
	}
	if b, _ := os.ReadFile(path); string(b) != newer {
		t.Fatalf("written: %q", b)
	}
}
