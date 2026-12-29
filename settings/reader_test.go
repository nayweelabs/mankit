package settings_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/settings"
)

// mankitDefaults is each of mankit's own keys a shortest config leaves out, with the value contracts mankit/v7 app-config gives it.
var mankitDefaults = map[string]string{
	"theme": "default", "background": "auto",
	"retention.events.days": "30", "retention.events.size-mb": "200", "retention.logs.days": "90", "retention.logs.size-mb": "500",
}

// shortest is the shortest config.yaml of the app acme: its form, and a spec with no key.
const shortest = "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec: {}\n"

func acmeConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// inFull is the config door of acme at path that names its app-config schema, mankit/v7's here, so a set writes the config in full (G-CODE-9 bullet 3, D480).
func inFull(path string) settings.Door {
	return settings.Door{Path: func() string { return path }, Schema: configdoc.MankitSchema}
}

func TestTheShortestConfigReadsWithMankitsDefaults(t *testing.T) {
	path := acmeConfig(t, shortest)
	rows, err := settings.Load(path, settings.Keys("acme"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, r := range rows {
		want, ok := mankitDefaults[r.Key]
		if !ok {
			continue
		}
		seen++
		if r.Value != want || r.Default != want || r.Set || r.Source != settings.SourceDefault {
			t.Errorf("%s reads %+v; want %q by default", r.Key, r, want)
		}
	}
	if seen != len(mankitDefaults) {
		t.Fatalf("got %d of mankit's keys, want %d", seen, len(mankitDefaults))
	}
}

func TestASetWritesTheConfigInFull(t *testing.T) {
	path := acmeConfig(t, shortest)
	if err := inFull(path).Set(settings.Keys("acme"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"  theme: nord\n", "  background: auto\n", "  queue.wait: 30s\n", "  queue.limit: 2m0s\n", "  retention.events.days: 30\n", "  retention.logs.size-mb: 500\n", "  notify.as.fallback: warning\n", "  notify.toast.time: 10s\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the full write lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "confirm") || strings.Contains(text, "commands") || strings.Contains(text, "features") {
		t.Errorf("a key that reads as none when missing was written:\n%s", text)
	}
	// Written in full, it reads as it did, save the key set.
	rows, err := settings.Load(path, settings.Keys("acme"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if want, ok := mankitDefaults[r.Key]; ok && r.Key != "theme" && r.Value != want {
			t.Errorf("%s reads %q after the full write, want %q", r.Key, r.Value, want)
		}
	}
}

func TestASetToTheValueAKeyReadsAsWritesNothing(t *testing.T) {
	const text = "theme: nord # mine\n"
	path := acmeConfig(t, text)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ key, value string }{
		{"theme", "nord"},             // as written
		{"background", "auto"},        // as its default gives it
		{"retention.logs.days", "90"}, // a number, by its default
		{"prefix", ""},                // taking out a key that is not there
	} {
		if err := inFull(path).Set(settings.Keys("acme", prefix), c.key, c.value); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(path)
		if string(b) != text || !fi.ModTime().Equal(old) {
			t.Fatalf("%s=%q wrote the file: %q at %s", c.key, c.value, b, fi.ModTime())
		}
	}
}

// A key written empty (null) reads as its default through the shared reader (contracts v2.43.1), and a set fills it in with its default when it writes the config in full.
func TestAKeyWrittenEmptyReadsAsItsDefault(t *testing.T) {
	path := acmeConfig(t, "theme:\nbackground: ~\nretention.logs.days:\n")
	rows, err := settings.Load(path, settings.Keys("acme"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if want, ok := mankitDefaults[r.Key]; ok && r.Value != want {
			t.Errorf("%s reads %q, want its default %q", r.Key, r.Value, want)
		}
	}
	if err := inFull(path).Set(settings.Keys("acme"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for _, want := range []string{"theme: nord\n", "background: auto\n", "retention.logs.days: 90\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the full write lacks %q:\n%s", want, b)
		}
	}
}

// A set on a file whose keys are in {braces} changes only that key: no key can be added there, so the full write waits for a write that can hold it (D480).
func TestASetOnABracesFileChangesOnlyThatKey(t *testing.T) {
	path := acmeConfig(t, "{theme: nord, background: dark}\n")
	if err := inFull(path).Set(settings.Keys("acme"), "theme", "mono"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "{theme: mono, background: dark}\n" {
		t.Fatalf("%q", b)
	}
}

// A set on a file that ends in "...", or starts with "---", changes only that key: a default cannot be added after the end marker, so the full write waits for a write that can hold it (D480).
func TestASetOnAFileEndingInDotsChangesOnlyThatKey(t *testing.T) {
	for _, text := range []string{"theme: dark\n...\n", "---\ntheme: dark\n...\n"} {
		path := acmeConfig(t, text)
		if err := inFull(path).Set(settings.Keys("acme"), "theme", "nord"); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if b, _ := os.ReadFile(path); string(b) != strings.Replace(text, "dark", "nord", 1) {
			t.Fatalf("%q: %q", text, b)
		}
	}
}

// A set on a file whose top mapping is indented changes only that key: a default cannot be added at the right indent, so the full write waits for a write that can hold it (D480).
func TestASetOnAnIndentedTopMappingChangesOnlyThatKey(t *testing.T) {
	path := acmeConfig(t, "  theme: dark\n")
	if err := inFull(path).Set(settings.Keys("acme"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "  theme: nord\n" {
		t.Fatalf("%q", b)
	}
}

// A set on a Resource whose spec is not its last part changes only that key: no key can be added at spec's end, so the full write waits for a write that can hold it (D480).
func TestASetWhereSpecIsNotLastChangesOnlyThatKey(t *testing.T) {
	const text = "apiVersion: naywee/acme/config/v1\nkind: Config\nspec:\n  theme: nord\nmetadata:\n  id: acme\n"
	path := acmeConfig(t, text)
	if err := inFull(path).Set(settings.Keys("acme"), "theme", "mono"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != strings.Replace(text, "theme: nord", "theme: mono", 1) {
		t.Fatalf("%q", b)
	}
}

// A value YAML reads as a float JSON cannot hold, .inf or .nan, does not stop the config from loading.
func TestANonFiniteValueLoads(t *testing.T) {
	path := acmeConfig(t, "theme: nord\nratio: .inf\nlow: -.inf\nodd: .nan\n")
	if _, err := settings.Load(path, settings.Keys("acme")); err != nil {
		t.Fatal(err)
	}
}

// A set through a door that names no schema writes its key alone: mankit/v7 app-config is the part every app shares and each app closes spec with its own keys, so with no schema of the app's no default is one it is known to take.
func TestASetThatNamesNoSchemaWritesOnlyItsKey(t *testing.T) {
	const text = "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  theme: dark # mine\n"
	path := acmeConfig(t, text)
	if err := settings.Set(path, settings.Keys("acme"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != strings.Replace(text, "dark", "nord", 1) {
		t.Fatalf("wrote more than its key:\n%s", b)
	}
}

// A full write adds only the keys the app's own schema takes: Designer's refuses theme, background and commands, so they are never added and the write meets it.
func TestAFullWriteAddsNoKeyTheAppsSchemaRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "designer", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("apiVersion: naywee/designer/config/v1\nkind: Config\nmetadata:\n  id: designer\nspec:\n  queue.wait: 30s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	door := settings.Door{Path: func() string { return path }, Schema: "designer/v7/app-config.schema.json"}
	if err := door.Set(settings.Keys("designer"), "retention.logs.days", "60"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	for _, refused := range []string{"theme", "background", "commands"} {
		if strings.Contains(string(b), refused+":") {
			t.Errorf("the write added %s, which Designer's schema refuses:\n%s", refused, b)
		}
	}
	if !strings.Contains(string(b), "  retention.logs.days: 60\n") || !strings.Contains(string(b), "  retention.events.days: 30\n") {
		t.Fatalf("not written in full by Designer's schema:\n%s", b)
	}
}

// A full write keeps a file's CRLF line ends, and a last line with no newline gets one before the keys it adds, so no key runs into another.
func TestAFullWriteKeepsCRLFAndAMissingNewline(t *testing.T) {
	path := acmeConfig(t, "theme: dark\r\nbackground: dark")
	if err := inFull(path).Set(settings.Keys("acme"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	text := string(b)
	if !strings.HasPrefix(text, "theme: nord\r\nbackground: dark\r\n") || !strings.Contains(text, "\r\nqueue.wait: 30s\r\n") || strings.Count(text, "\n") != strings.Count(text, "\r\n") {
		t.Fatalf("not written in full in CRLF:\n%q", text)
	}
}

// A set with no Schema to a key's default writes the key when the file does not, or writes it empty or null: the set is the only write that puts it in the file.
func TestASetWithNoSchemaToADefaultWritesTheKey(t *testing.T) {
	for text, want := range map[string]string{
		"background: dark\n":         "background: dark\ntheme: default\n",
		"theme:\nbackground: dark\n": "theme: default\nbackground: dark\n",
	} {
		path := acmeConfig(t, text)
		if err := settings.Set(path, settings.Keys("acme"), "theme", "default"); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); string(b) != want {
			t.Fatalf("on %q wrote %q, want %q", text, b, want)
		}
	}
}

// A set never writes a key twice: on a file that holds it nested or in a mixed form it is refused, to be changed by hand, and the file is kept.
func TestASetRefusesAKeyWrittenNested(t *testing.T) {
	const text = "retention:\n  logs.days: 90\n"
	path := acmeConfig(t, text)
	for _, value := range []string{"90", "60"} {
		err := settings.Set(path, settings.Keys("acme"), "retention.logs.days", value)
		if err == nil || !strings.Contains(err.Error(), "retention.logs.days is written nested") {
			t.Fatalf("%s: %v", value, err)
		}
		if b, _ := os.ReadFile(path); string(b) != text {
			t.Fatalf("%s wrote %q", value, b)
		}
	}
}
