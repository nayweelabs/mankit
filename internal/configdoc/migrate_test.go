package configdoc

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"go.naywee.com/contracts/v2"
)

// acmePath is a config.yaml of the invented app acme, which Form wraps a bare file for.
const acmePath = "acme/config.yaml"

// migrated is text, acme's config.yaml, planned against root and moved with a, stamped as a schema that takes metadata.contracts stamps it.
func migrated(t *testing.T, root, text string, a Answers) string {
	t.Helper()
	m, err := Plan(root, "acme", docOf(t, text))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Migrated(acmePath, []byte(text), m, a, true)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// Keep old writes each changed default's old value as a set value, in the object that holds it; take new writes nothing; either way the file is stamped with this build's release.
func TestMigratedKeepsOrTakesEachDefault(t *testing.T) {
	release2440(t)
	text := resource("", "  serve:\n    browser: firefox\n")
	for _, c := range []struct {
		name string
		keep map[string]bool
		want string
	}{
		{"keep old for all", map[string]bool{"size": true, "serve.port": true}, resource("2.44.0", "  serve:\n    browser: firefox\n    port: 7070\n  size: small\n")},
		{"take new for all", map[string]bool{"size": false, "serve.port": false}, resource("2.44.0", "  serve:\n    browser: firefox\n")},
		{"keep one, take the other", map[string]bool{"serve.port": true, "size": false}, resource("2.44.0", "  serve:\n    browser: firefox\n    port: 7070\n")},
	} {
		if got := migrated(t, acme(t), text, Answers{Keep: c.keep}); got != c.want {
			t.Errorf("%s:\n%s\nwant:\n%s", c.name, got, c.want)
		}
	}
}

// A key held at its old default is asked about like a never-set one (D1113): taking the new default writes the new value, keeping the old one keeps it, and either way the file is stamped.
func TestMigratedAsksAboutAKeyHeldAtItsOldDefault(t *testing.T) {
	release2440(t)
	text := resource("", "  size: small\n  serve:\n    port: 7070\n")
	m, err := Plan(acme(t), "acme", docOf(t, text))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Kept) != 0 || len(m.Defaults) != 2 {
		t.Fatalf("plan: kept %+v, defaults %+v", m.Kept, m.Defaults)
	}
	for _, c := range []struct {
		name string
		keep map[string]bool
		want string
	}{
		{"take new for all", map[string]bool{"size": false, "serve.port": false}, resource("2.44.0", "  size: large\n  serve:\n    port: 8080\n")},
		{"keep old for all", map[string]bool{"size": true, "serve.port": true}, resource("2.44.0", "  size: small\n  serve:\n    port: 7070\n")},
	} {
		if got := migrated(t, acme(t), text, Answers{Keep: c.keep}); got != c.want {
			t.Errorf("%s:\n%s\nwant:\n%s", c.name, got, c.want)
		}
	}
}

// With a question not answered yet, only the answers are written, a taken new default too, and the file is not stamped, so the next Plan asks the rest and the answer after it finishes it (M7).
func TestMigratedWritesTheAnswersSoFar(t *testing.T) {
	release2440(t)
	text := resource("", "  serve:\n    browser: firefox\n")
	first := migrated(t, acme(t), text, Answers{Keep: map[string]bool{"serve.port": false}})
	if want := resource("", "  serve:\n    browser: firefox\n    port: 8080\n"); first != want {
		t.Fatalf("the first answer:\n%s\nwant:\n%s", first, want)
	}
	m, err := Plan(acme(t), "acme", docOf(t, first))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Defaults) != 1 || m.Defaults[0].Key != "size" {
		t.Fatalf("the next plan: %+v", m.Defaults)
	}
	if got, want := migrated(t, acme(t), first, Answers{Keep: map[string]bool{"size": true}}), resource("2.44.0", "  serve:\n    browser: firefox\n    port: 8080\n  size: small\n"); got != want {
		t.Errorf("the second answer:\n%s\nwant:\n%s", got, want)
	}
	conflict := resource("", "  serve:\n    open: true\n    browser: firefox\n")
	if got, want := migrated(t, acme(t), conflict, Answers{Keep: map[string]bool{"size": true, "serve.port": true}}), resource("", "  serve:\n    open: true\n    browser: firefox\n    port: 7070\n  size: small\n"); got != want {
		t.Errorf("a conflict not answered yet:\n%s\nwant:\n%s", got, want)
	}
}

// A plan with an upgrade step's question (Asked) is never done, as Answers holds no answer to it: the answers are written and nothing is stamped.
func TestMigratedNeverStampsWithAnAskedQuestion(t *testing.T) {
	release2440(t)
	text := resource("", "  serve:\n    browser: firefox\n")
	m, err := Plan(acme(t), "acme", docOf(t, text))
	if err != nil {
		t.Fatal(err)
	}
	m.Asked = []Ask{{Path: []string{"shape"}, Value: "round", Suggested: "square"}}
	out, err := Migrated(acmePath, []byte(text), m, Answers{Keep: map[string]bool{"size": true, "serve.port": true}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := resource("", "  serve:\n    browser: firefox\n    port: 7070\n  size: small\n"); string(out) != want {
		t.Errorf("%s\nwant:\n%s", out, want)
	}
}

// A key the file sets is never asked about and never touched, even when Keep names it (D901).
func TestMigratedNeverTouchesASetKey(t *testing.T) {
	release2440(t)
	text := resource("", "  size: medium\n  serve:\n    browser: firefox\n")
	want := resource("2.44.0", "  size: medium\n  serve:\n    browser: firefox\n    port: 7070\n")
	if got := migrated(t, acme(t), text, Answers{Keep: map[string]bool{"size": true, "serve.port": true}}); got != want {
		t.Errorf("%s\nwant:\n%s", got, want)
	}
}

// An answer whose object is missing or null makes it a mapping, nested; one whose object the file holds flat (serve.browser: x) is written flat beside it, as config set writes it: kept old, or a taken new in a partial run.
func TestMigratedWritesAKeyWhoseObjectIsMissing(t *testing.T) {
	release2440(t)
	port := Changed{Key: "serve.port", Path: []string{"serve", "port"}, Old: json.Number("7070"), New: json.Number("8080")}
	size := Changed{Key: "size", Path: []string{"size"}, Old: "small", New: "large"}
	for _, c := range []struct{ spec, kept, taken string }{
		{"  shape: square\n", "  shape: square\n  serve:\n    port: 7070\n", "  shape: square\n  serve:\n    port: 8080\n"},
		{"  serve: null\n", "  serve:\n    port: 7070\n", "  serve:\n    port: 8080\n"},
		{"  serve.browser: firefox\n", "  serve.browser: firefox\n  serve.port: 7070\n", "  serve.browser: firefox\n  serve.port: 8080\n"},
	} {
		text := []byte(resource("", c.spec))
		kept, err := Migrated(acmePath, text, Moves{To: "2.44.0", Defaults: []Changed{port}}, Answers{Keep: map[string]bool{"serve.port": true}}, true)
		if want := resource("2.44.0", c.kept); err != nil || string(kept) != want {
			t.Errorf("%q, keep old: %v\n%s\nwant:\n%s", c.spec, err, kept, want)
		}
		taken, err := Migrated(acmePath, text, Moves{To: "2.44.0", Defaults: []Changed{port, size}}, Answers{Keep: map[string]bool{"serve.port": false}}, true)
		if want := resource("", c.taken); err != nil || string(taken) != want {
			t.Errorf("%q, take new in a partial run: %v\n%s\nwant:\n%s", c.spec, err, taken, want)
		}
	}
	if _, err := Migrated(acmePath, []byte(resource("", "  serve: on\n")), Moves{To: "2.44.0", Defaults: []Changed{port}}, Answers{Keep: map[string]bool{"serve.port": true}}, true); err == nil || !strings.Contains(err.Error(), "serve is not a map") {
		t.Errorf("an object that holds a value: %v", err)
	}
}

// A renamed key moves to the key in its place with its value, where it was and in the same form, and the old key is dropped; nothing is asked.
func TestMigratedMovesARenamedKey(t *testing.T) {
	release2440(t)
	for spec, want := range map[string]string{
		"  size: small\n  serve:\n    open: true\n": "  size: small\n  serve:\n    browser: true\n",
		"  size: small\n  serve.open: true\n":       "  size: small\n  serve.browser: true\n",
	} {
		if got := migrated(t, acme(t), resource("2.44.0", spec), Answers{}); got != resource("2.44.0", want) {
			t.Errorf("%q:\n%s", spec, got)
		}
	}
}

// A rename Conflict keeps the value the answer names under the key in its place, and drops the old key either way (M2).
func TestMigratedSettlesARenameConflict(t *testing.T) {
	release2440(t)
	text := resource("2.44.0", "  size: small\n  serve:\n    open: true\n    browser: firefox\n")
	for _, c := range []struct {
		name string
		old  bool
		want string
	}{
		{"the old key's value", true, "  size: small\n  serve:\n    browser: true\n"},
		{"the new key's value", false, "  size: small\n  serve:\n    browser: firefox\n"},
	} {
		if got := migrated(t, acme(t), text, Answers{OldKey: map[string]bool{"serve.open": c.old}}); got != resource("2.44.0", c.want) {
			t.Errorf("%s:\n%s", c.name, got)
		}
	}
}

// A rename whose old key is set flat beside a nested object that holds the key in its place writes it in that object, as the file holds it, not flat at the top.
func TestMigratedMovesARenamedKeyIntoItsNestedObject(t *testing.T) {
	release2440(t)
	spec := "  size: small\n  serve.open: true\n  serve:\n    port: 7070\n"
	if got, want := migrated(t, acme(t), resource("2.44.0", spec), Answers{}), resource("2.44.0", "  size: small\n  serve:\n    port: 7070\n    browser: true\n"); got != want {
		t.Errorf("%s\nwant:\n%s", got, want)
	}
}

// A rename Conflict whose key in its place is set to null, answered new-key, keeps the null and drops the old key: By is present, so the old value is not moved over it.
func TestMigratedKeepsANullNewKeyWhenAnswered(t *testing.T) {
	release2440(t)
	text := resource("2.44.0", "  size: small\n  serve:\n    open: true\n    browser: null\n")
	m, err := Plan(acme(t), "acme", docOf(t, text))
	if err != nil {
		t.Fatal(err)
	}
	m.Renames = []Rename{{Key: "serve.open", Path: []string{"serve", "open"}, By: "serve.browser", Value: true, Conflict: true}}
	out, err := Migrated(acmePath, []byte(text), m, Answers{OldKey: map[string]bool{"serve.open": false}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := resource("2.44.0", "  size: small\n  serve:\n    browser: null\n"); string(out) != want {
		t.Errorf("%s\nwant:\n%s", out, want)
	}
}

// A key the schema's major removed is dropped, flat or nested, from the root's note or a reached file's.
func TestMigratedDropsARemovedKey(t *testing.T) {
	release2440(t)
	root := testSchema(t, "v2", "testdata/acme-config-v2.schema.json", "testdata/shared-config-v2.schema.json")
	text := resource("2.44.0", "  colour: red\n  shape: square\n  queue:\n    depth: 4\n    wait: 10s\n")
	if got, want := migrated(t, root, text, Answers{}), resource("2.44.0", "  shape: square\n  queue:\n    wait: 10s\n"); got != want {
		t.Errorf("%s\nwant:\n%s", got, want)
	}
}

// Without stamp, as for a schema that does not take metadata.contracts (R4b), nothing writes metadata.contracts and a bare file stays bare; with it, a bare file is put in the Resource form to hold it.
func TestMigratedStampsOnlyWhenTheSchemaTakesIt(t *testing.T) {
	release2440(t)
	keep := Answers{Keep: map[string]bool{"size": true}}
	for _, text := range []string{resource("", "  shape: square\n"), "shape: square\n"} {
		m, err := Plan(acme(t), "acme", docOf(t, text))
		if err != nil {
			t.Fatal(err)
		}
		out, err := Migrated(acmePath, []byte(text), m, keep, false)
		if err != nil || strings.Contains(string(out), "contracts") || !strings.Contains(string(out), "size: small") {
			t.Errorf("%q, no stamp: %s, %v", text, out, err)
		}
	}
	var got struct {
		APIVersion string `yaml:"apiVersion"`
		Metadata   struct{ ID, Contracts string }
		Spec       map[string]string
	}
	if err := yaml.Unmarshal([]byte(migrated(t, acme(t), "shape: square\n", keep)), &got); err != nil {
		t.Fatal(err)
	}
	if got.APIVersion != "naywee/acme/config/v1" || got.Metadata.ID != "acme" || got.Metadata.Contracts != "2.44.0" || !reflect.DeepEqual(got.Spec, map[string]string{"shape": "square", "size": "small"}) {
		t.Errorf("a bare file, stamped: %+v", got)
	}
}

// A file newer than the app and a build that names no contracts release are refused in one line, and nothing is migrated.
func TestMigratedRefusesANewerFileAndABuildWithNoRelease(t *testing.T) {
	release2440(t)
	root := acme(t)
	newer := resource("2.45.0", "  shape: square\n")
	appContracts = func() (release, bool) { return release{}, false }
	text := resource("", "  shape: square\n")
	m, err := Plan(root, "acme", docOf(t, text))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := Migrated(acmePath, []byte(text), m, Answers{}, true); out != nil || err == nil || !strings.Contains(err.Error(), "this build names no contracts release, so it cannot migrate; use a released build") {
		t.Errorf("no release: %s, %v", out, err)
	}
	release2440(t)
	if m, err = Plan(root, "acme", docOf(t, newer)); err != nil {
		t.Fatal(err)
	}
	out, err := Migrated(acmePath, []byte(newer), m, Answers{}, true)
	if out != nil || err == nil || !strings.Contains(err.Error(), "your settings were moved by a newer acme (contracts 2.45.0; this one has 2.44.0): update the app first; nothing was changed") || strings.Contains(err.Error(), "\n") {
		t.Errorf("a newer file: %s, %v", out, err)
	}
}

// sample is the contracts mankit/config/v1 sample config, of the app garden.
func sample(t *testing.T) []byte {
	t.Helper()
	b, err := contracts.FS.ReadFile("mankit/config/v1/samples/config.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Done-when box 3 (M3): the mankit sample against mankit/config/v1, which has no history yet, is up to date, so migrate writes nothing; without its theme, against a schema whose theme default changed, it migrates both ways, stamped, every other key as it was.
func TestTheMankitSampleMigratesBothWays(t *testing.T) {
	release2440(t)
	text := sample(t)
	if m, err := Plan(MankitSchema, "garden", docOf(t, string(text))); err != nil || !m.UpToDate() || m.From != "2.43.1" || m.To != "2.44.0" {
		t.Fatalf("the sample against mankit/config/v1: %+v, %v", m, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(text, &doc); err != nil {
		t.Fatal(err)
	}
	spec := doc["spec"].(map[string]any)
	delete(spec, "theme")
	without, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	root := testSchema(t, "v1", "testdata/garden-config.schema.json")
	m, err := Plan(root, "garden", docOf(t, string(without)))
	if err != nil {
		t.Fatal(err)
	}
	if want := []Changed{{Key: "theme", Path: []string{"theme"}, Old: "dawn", New: "nord"}}; !reflect.DeepEqual(m.Defaults, want) || m.From != "2.43.1" {
		t.Fatalf("%+v", m)
	}
	for _, c := range []struct {
		name  string
		keep  bool
		theme any
	}{{"keep old", true, "dawn"}, {"take new", false, nil}} {
		out, err := Migrated("garden/config.yaml", without, m, Answers{Keep: map[string]bool{"theme": c.keep}}, true)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got map[string]any
		if err := yaml.Unmarshal(out, &got); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		gotSpec := got["spec"].(map[string]any)
		if gotSpec["theme"] != c.theme || got["metadata"].(map[string]any)["contracts"] != "2.44.0" {
			t.Errorf("%s:\n%s", c.name, out)
		}
		delete(gotSpec, "theme")
		var was map[string]any
		if err := yaml.Unmarshal(without, &was); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(gotSpec, was["spec"]) {
			t.Errorf("%s: the other keys changed:\n%s", c.name, out)
		}
	}
}
