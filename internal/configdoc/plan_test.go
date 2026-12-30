package configdoc

import (
	"encoding/json"
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

// release2440 makes this build carry contracts 2.44.0 for the test.
func release2440(t *testing.T) {
	t.Helper()
	build := appContracts
	t.Cleanup(func() { appContracts = build })
	appContracts = func() (release, bool) { return release{2, 44, 0}, true }
}

// Each key a file never sets whose default changed since its metadata.contracts is planned, with the default it reads as now and today's, at any depth (D895, R1, R5); a file with no metadata.contracts is the oldest.
func TestPlanAsksAboutEachChangedDefault(t *testing.T) {
	release2440(t)
	root := acme(t)
	size := func(old string) Changed { return Changed{Key: "size", Path: []string{"size"}, Old: old, New: "large"} }
	port := Changed{Key: "serve.port", Path: []string{"serve", "port"}, Old: json.Number("7070"), New: json.Number("8080")}
	for _, c := range []struct {
		name, text, from string
		want             []Changed
	}{
		{"no metadata.contracts is the oldest", resource("", "  serve: {}\n"), "", []Changed{port, size("small")}},
		{"a bare file is the oldest", "serve: {}\n", "", []Changed{port, size("small")}},
		{"a nested key's entry version", resource("2.42.0", "  serve: {}\n"), "2.42.0", []Changed{port, size("medium")}},
		{"the equal version keeps the old default", resource("2.44.0", "  serve: {}\n"), "2.44.0", []Changed{size("medium")}},
		{"no object holds the nested key, as the reader fills none", resource("", "  shape: square\n"), "", []Changed{size("small")}},
	} {
		m, err := Plan(root, "acme", docOf(t, c.text))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if m.From != c.from || m.To != "2.44.0" || m.Newer || !reflect.DeepEqual(m.Defaults, c.want) {
			t.Errorf("%s: from %q to %q newer %v defaults %v, want from %q to 2.44.0 and %v", c.name, m.From, m.To, m.Newer, m.Defaults, c.from, c.want)
		}
		if m.UpToDate() {
			t.Errorf("%s: up to date", c.name)
		}
	}
}

// A key the file sets to a value other than its version's default is never asked about, whatever its version (D901); in config/v1 no step changes a set value either. The file is behind only as it names no metadata.contracts.
func TestPlanNeverAsksAboutAKeySetByYou(t *testing.T) {
	release2440(t)
	for _, text := range []string{resource("", "  size: medium\n  serve:\n    port: 9090\n"), resource("", "  size: medium\n  serve.port: 9090\n")} {
		m, err := Plan(acme(t), "acme", docOf(t, text))
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Defaults) != 0 || len(m.Asked) != 0 || !m.Unstamped || m.UpToDate() {
			t.Errorf("%q: %+v", text, m)
		}
	}
}

// A set key whose value differs from its version's default, and whose default changed since that version, is Kept, with the file's value and today's default (D901, M8, D1113); one whose default did not change, or whose version has today's, is not.
func TestPlanKeepsASetKeyWhoseDefaultChanged(t *testing.T) {
	release2440(t)
	root := acme(t)
	size := Kept{Key: "size", Path: []string{"size"}, Value: "medium", New: "large"}
	port := Kept{Key: "serve.port", Path: []string{"serve", "port"}, Value: 9090, New: json.Number("8080")}
	for _, c := range []struct {
		name, text string
		want       []Kept
	}{
		{"nested", resource("", "  size: medium\n  shape: round\n  serve:\n    port: 9090\n"), []Kept{port, size}},
		{"flat", resource("", "  size: medium\n  serve.port: 9090\n"), []Kept{port, size}},
		{"the version after port's change", resource("2.43.0", "  size: small\n  serve:\n    port: 7070\n"), []Kept{{Key: "size", Path: []string{"size"}, Value: "small", New: "large"}}},
		{"the version with today's defaults", resource("2.44.1", "  size: small\n"), nil},
	} {
		m, err := Plan(root, "acme", docOf(t, c.text))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !reflect.DeepEqual(m.Kept, c.want) {
			t.Errorf("%s: kept %#v, want %#v", c.name, m.Kept, c.want)
		}
	}
}

// A key the file holds at its version's old default is not set by you, so migrate keeps it only as a key never set: it is asked about in Defaults, Held, and not Kept (D1113), in either form of the file.
func TestPlanAsksAboutAKeyHeldAtItsOldDefault(t *testing.T) {
	release2440(t)
	want := []Changed{
		{Key: "serve.port", Path: []string{"serve", "port"}, Old: 7070, New: json.Number("8080"), Held: true},
		{Key: "size", Path: []string{"size"}, Old: "small", New: "large", Held: true},
	}
	for _, text := range []string{resource("", "  size: small\n  serve:\n    port: 7070\n"), resource("", "  size: small\n  serve.port: 7070\n")} {
		m, err := Plan(acme(t), "acme", docOf(t, text))
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Kept) != 0 || len(m.Defaults) != 2 || m.UpToDate() {
			t.Fatalf("%q: %+v", text, m)
		}
		for i, c := range m.Defaults {
			if c.Key != want[i].Key || !reflect.DeepEqual(c.Path, want[i].Path) || !sameValue(c.Old, want[i].Old) || !sameValue(c.New, want[i].New) || !c.Held {
				t.Errorf("%q: defaults[%d] %#v, want %#v", text, i, c, want[i])
			}
		}
	}
}

// A key x-nw-replaced marks moves to the key in its place with its value, in either form of the file, and asks nothing (D904).
func TestPlanMovesARenamedKey(t *testing.T) {
	release2440(t)
	want := []Rename{{Key: "serve.open", Path: []string{"serve", "open"}, By: "serve.browser", Value: true}}
	for _, text := range []string{resource("2.44.0", "  size: small\n  serve:\n    open: true\n"), resource("2.44.0", "  size: small\n  serve.open: true\n")} {
		m, err := Plan(acme(t), "acme", docOf(t, text))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(m.Renames, want) || len(m.Defaults) != 0 || m.UpToDate() {
			t.Errorf("%q: %+v", text, m)
		}
	}
	m, err := Plan(acme(t), "acme", docOf(t, resource("2.44.0", "  size: small\n  serve:\n    open:\n")))
	if err != nil || len(m.Renames) != 0 {
		t.Errorf("a key written empty is not set, so nothing moves: %+v, %v", m, err)
	}
}

// When the file sets the key in a renamed key's place too, the same value moves silently and another is a conflict, both values kept for migrate to ask: the plan decides nothing.
func TestPlanOfARenameWhoseKeyIsSetToo(t *testing.T) {
	release2440(t)
	for _, c := range []struct {
		name, browser string
		conflict      bool
	}{{"the same value", "true", false}, {"another value", "firefox", true}} {
		m, err := Plan(acme(t), "acme", docOf(t, resource("2.44.0", "  size: small\n  serve:\n    open: true\n    browser: "+c.browser+"\n")))
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Renames) != 1 || m.Renames[0].Conflict != c.conflict || m.Renames[0].Value != true || Text(m.Renames[0].ByValue) != c.browser {
			t.Errorf("%s: %+v", c.name, m.Renames)
		}
	}
}

// A key the file sets that the schema's major drops is planned with its x-nw-removed note (D887), from the root's map or that of a file it builds on, as mankit/config/vN notes the shared keys; the root's note on a key wins.
func TestPlanNamesARemovedKey(t *testing.T) {
	release2440(t)
	root := testSchema(t, "v2", "testdata/acme-config-v2.schema.json", "testdata/shared-config-v2.schema.json")
	m, err := Plan(root, "acme", docOf(t, resource("2.44.0", "  colour: red\n  shape: square\n  queue.depth: 4\n")))
	if err != nil {
		t.Fatal(err)
	}
	want := []Removed{{Key: "colour", By: "shape", In: "config/v2", Value: "red"}, {Key: "queue.depth", By: "queue.wait", In: "config/v2", Value: 4}}
	if !reflect.DeepEqual(m.Removals, want) || m.UpToDate() {
		t.Errorf("%+v", m)
	}
	if m, err := Plan(root, "acme", docOf(t, resource("2.44.0", "  shape: square\n"))); err != nil || !m.UpToDate() {
		t.Errorf("no removed key held: %+v, %v", m, err)
	}
}

// A file newer than the app is its own result: nothing is planned, as the app is older.
func TestPlanOfANewerFileIsNothing(t *testing.T) {
	release2440(t)
	m, err := Plan(acme(t), "acme", docOf(t, resource("2.45.0", "  serve:\n    open: true\n")))
	if err != nil {
		t.Fatal(err)
	}
	if !m.Newer || m.From != "2.45.0" || m.To != "2.44.0" || len(m.Defaults)+len(m.Renames)+len(m.Removals)+len(m.Asked) != 0 || m.UpToDate() {
		t.Errorf("%+v", m)
	}
}

// A file whose version has every default, a stamped one that sets every key, and a missing file, which reads today's defaults, are up to date; a build with no known release plans with no version to write, and migrate refuses on it.
func TestPlanUpToDate(t *testing.T) {
	release2440(t)
	appContracts = func() (release, bool) { return release{2, 44, 1}, true }
	root := acme(t)
	for name, text := range map[string]string{"newer than every entry": resource("2.44.1", "  serve: {}\n"), "every key set": resource("2.40.0", "  size: large\n  serve:\n    port: 8080\n")} {
		if m, err := Plan(root, "acme", docOf(t, text)); err != nil || !m.UpToDate() {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
	}
	if m, err := Plan(root, "acme", nil); err != nil || !m.UpToDate() || m.To != "2.44.1" {
		t.Errorf("no file: %+v, %v", m, err)
	}
	if m, err := Plan("designer/config/v1/config.schema.json", "designer", docOf(t, resource("2.44.1", "  projects_home: /work\n"))); err != nil || !m.UpToDate() {
		t.Errorf("contracts designer/config/v1, which has no history yet: %+v, %v", m, err)
	}
	if m, err := Plan("", "designer", docOf(t, resource("", "  projects_home: /work\n"))); err != nil || m.Unstamped || !m.UpToDate() {
		t.Errorf("no schema named, which takes no metadata.contracts: %+v, %v", m, err)
	}
	appContracts = func() (release, bool) { return release{}, false }
	m, err := Plan(root, "acme", docOf(t, resource("99.0.0", "  serve: {}\n")))
	if err != nil || m.To != "" || m.Newer {
		t.Errorf("a build with no release: %+v, %v", m, err)
	}
	if _, err := Plan(root, "acme", docOf(t, resource("latest", "  serve: {}\n"))); err == nil {
		t.Error("a metadata.contracts that is no release planned")
	}
}

// A file that names no metadata.contracts is behind, from none, on a schema that takes the field (TakesContracts), even with no key to move: migrate stamps it. A stamped file and a missing one are not; nor is an unstamped file on a schema that does not take the field, an app-config one or "".
func TestPlanOfAnUnstampedFileIsBehind(t *testing.T) {
	release2440(t)
	for name, c := range map[string]struct {
		root, id, text string
	}{
		"the mankit sample":        {MankitSchema, "garden", resource("", "  theme: nord\n")},
		"a bare file":              {MankitSchema, "garden", "theme: nord\n"},
		"a schema with no history": {"designer/config/v1/config.schema.json", "designer", resource("", "  projects_home: /work\n")},
		"a test schema":            {acme(t), "acme", resource("", "  size: large\n  shape: round\n  serve:\n    port: 8080\n")},
	} {
		m, err := Plan(c.root, c.id, docOf(t, c.text))
		if err != nil || !m.Unstamped || m.UpToDate() || m.From != "" || m.To != "2.44.0" || len(m.Defaults)+len(m.Renames)+len(m.Removals)+len(m.Asked) != 0 {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
	}
	for name, c := range map[string]struct {
		root string
		doc  *yaml.Node
	}{
		"stamped at the release": {MankitSchema, docOf(t, resource("2.44.0", "  theme: nord\n"))},
		"no file":                {MankitSchema, nil},
		"an app-config schema":   {"mankit/v5/app-config.schema.json", docOf(t, "theme: nord\n")},
		"no schema":              {"", docOf(t, "theme: nord\n")},
	} {
		if m, err := Plan(c.root, "acme", c.doc); err != nil || m.Unstamped || !m.UpToDate() {
			t.Errorf("%s: %+v, %v", name, m, err)
		}
	}
}

// A schema that takes no metadata.contracts (TakesContracts), an app-config one or "", plans only To, so check says up to date as migrate turns its door away: even for an unstamped file that sets an old key, which on mankit/config/v1 is behind (mankit/config/v1 has no default history, so the stamp is its only move). A file a newer release wrote is still Newer, as every writer refuses it.
func TestPlanOfASchemaThatTakesNoContractsIsOnlyTo(t *testing.T) {
	release2440(t)
	text := resource("", "  theme: nord\n  queue.wait: 10s\n")
	if m, err := Plan(MankitSchema, "garden", docOf(t, text)); err != nil || m.UpToDate() {
		t.Fatalf("on mankit/config/v1 the file is not behind: %+v, %v", m, err)
	}
	for _, root := range []string{"mankit/v5/app-config.schema.json", ""} {
		if m, err := Plan(root, "garden", docOf(t, text)); err != nil || !reflect.DeepEqual(m, Moves{To: "2.44.0"}) || !m.UpToDate() {
			t.Errorf("%q: %+v, %v; want only To", root, m, err)
		}
		newer := resource("99.0.0", "  theme: nord\n")
		if m, err := Plan(root, "garden", docOf(t, newer)); err != nil || !reflect.DeepEqual(m, Moves{From: "99.0.0", To: "2.44.0", Newer: true}) || m.UpToDate() {
			t.Errorf("%q, written by a newer release: %+v, %v; want Newer", root, m, err)
		}
	}
}
