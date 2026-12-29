package configdoc

import (
	"encoding/json"
	"os"
	"testing"

	"go.naywee.com/mankit/v5/problem"
	"gopkg.in/yaml.v3"
)

// acme is the invented schema of testdata/acme-config.schema.json, read as schemaOf reads a contracts one.
func acme(t *testing.T) string {
	t.Helper()
	const root = "test/acme/config/v1"
	text, err := os.ReadFile("testdata/acme-config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	const address = "https://schemas.example.test/acme/config/v1/config.schema.json"
	s, err := newSchema(address, map[string]json.RawMessage{address: text})
	if err != nil {
		t.Fatal(err)
	}
	loading.Lock()
	schemas[root] = s
	loading.Unlock()
	return root
}

func docOf(t *testing.T, text string) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	return &doc
}

func resource(contracts, spec string) string {
	meta := "metadata:\n  id: acme\n"
	if contracts != "" {
		meta += "  contracts: " + contracts + "\n"
	}
	return "apiVersion: naywee/acme/config/v1\nkind: Config\n" + meta + "spec:\n" + spec
}

// mankit's own keys are read from contracts mankit/config/v1, the schema every app's config/v1 shares.
func TestMankitKeysAreReadFromConfigV1(t *testing.T) {
	if MankitSchema != "mankit/config/v1/config.schema.json" {
		t.Fatalf("MankitSchema is %s", MankitSchema)
	}
	if got := Default("queue", "wait"); got != "30s" {
		t.Fatalf("queue.wait default %q", got)
	}
}

// D895: a key a file never sets reads as the default of the file's metadata.contracts: the oldest x-nw-default-history entry of that version or later, else the schema's.
func TestANeverSetKeyReadsAsItsVersionsDefault(t *testing.T) {
	root := acme(t)
	for _, c := range []struct{ name, text, size string }{
		{"no metadata.contracts is the oldest", resource("", "  shape: square\n"), "small"},
		{"a bare file is the oldest", "shape: square\n", "small"},
		{"older than every entry", resource("2.39.0", "  shape: square\n"), "small"},
		{"the version of an entry has its old value", resource("2.40.0", "  shape: square\n"), "small"},
		{"between entries", resource("2.41.0", "  shape: square\n"), "medium"},
		{"the newest entry's version", resource("2.44.0", "  shape: square\n"), "medium"},
		{"newer than every entry", resource("2.44.1", "  shape: square\n"), "large"},
		{"a key written empty is never set", resource("2.41.0", "  size:\n"), "medium"},
		{"a set key reads as written", resource("", "  size: large\n"), "large"},
	} {
		spec, err := Filled(root, "acme", docOf(t, c.text))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if spec["size"] != c.size {
			t.Errorf("%s: size %v, want %s", c.name, spec["size"], c.size)
		}
	}
	spec, err := Filled(root, "acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	if spec["size"] != "large" || spec["shape"] != "round" {
		t.Errorf("no file reads today's defaults: %v", spec)
	}
}

// A command that writes a file in full writes a key it never set with its version's default, so the write moves no default (G-CODE-9); a set to that default changes nothing.
func TestAWriteKeepsTheVersionsDefault(t *testing.T) {
	root := acme(t)
	doc := docOf(t, resource("2.41.0", "  shape: square\n"))
	fields, err := Full(root, "acme", doc)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range fields {
		if f.Key == "size" {
			found = true
			if f.Value != "medium" {
				t.Errorf("size written as %q, want medium", f.Value)
			}
		}
	}
	if !found {
		t.Errorf("size not written: %v", fields)
	}
	if changes, err := Changes(root, "acme", doc, []string{"size"}, "medium"); err != nil || changes {
		t.Errorf("set to the version's default: changes %v, %v", changes, err)
	}
	if changes, err := Changes(root, "acme", doc, []string{"size"}, "large"); err != nil || !changes {
		t.Errorf("set to today's default: changes %v, %v", changes, err)
	}
}

// A metadata.contracts that is no release is refused, so nothing is read from a guess.
func TestAMetadataContractsThatIsNoReleaseIsRefused(t *testing.T) {
	root := acme(t)
	for _, v := range []string{"v2.44.0", "2.44", "latest"} {
		if _, err := Filled(root, "acme", docOf(t, resource(v, "  shape: square\n"))); err == nil {
			t.Errorf("%s read", v)
		}
	}
}

// A file a newer release of the app moved is never written, not even by a set; a write that changes nothing, and an older file, pass.
func TestAFileNewerThanTheAppIsNotWritten(t *testing.T) {
	old := []byte(resource("99.0.0", "  shape: square\n"))
	out := []byte(resource("99.0.0", "  shape: round\n"))
	build := appContracts
	t.Cleanup(func() { appContracts = build })
	appContracts = func() (release, bool) { return release{2, 44, 0}, true }
	err := Unchanged("config.yaml", old, out)
	if !problem.Is(err, problem.TypeRefused) {
		t.Fatalf("newer file written: %v", err)
	}
	if err := Unchanged("config.yaml", old, nil); !problem.Is(err, problem.TypeRefused) {
		t.Fatalf("newer file replaced: %v", err)
	}
	if err := Unchanged("config.yaml", old, old); err != nil {
		t.Fatalf("no change refused: %v", err)
	}
	older := []byte(resource("2.40.0", "  shape: square\n"))
	if err := Unchanged("config.yaml", older, out); err != nil {
		t.Fatalf("older file refused: %v", err)
	}
	if err := Unchanged("config.yaml", []byte("shape: square\n"), out); err != nil {
		t.Fatalf("a file with no version refused: %v", err)
	}
	appContracts = func() (release, bool) { return release{}, false }
	if err := Unchanged("config.yaml", old, out); err != nil {
		t.Fatalf("a build that names no release refused: %v", err)
	}
}

// The app's contracts release is the build's; a pseudo-version or a local replace names none, which is never guessed.
func TestAReleaseIsOnlyAReleaseNumber(t *testing.T) {
	for text, want := range map[string]bool{"2.44.0": true, "v2.44.0": true, "v2.44.1-0.20261229100000-abcdef123456": false, "(devel)": false, "": false, "02.44.0": false} {
		if _, ok := parseRelease(text); ok != want {
			t.Errorf("%q: %v", text, ok)
		}
	}
}

// An app's config/vN schema builds on mankit/config/v1, as designer/config/v1 does; one that does not is refused, and a schema in no config folder is the app's own.
func TestAConfigSchemaBuildsOnMankitConfigV1(t *testing.T) {
	for _, schema := range []string{"designer/config/v1/config.schema.json", MankitSchema, "mankit/v7/app-config.schema.json"} {
		if err := SharesMankit(schema); err != nil {
			t.Errorf("%s: %v", schema, err)
		}
	}
	text, err := os.ReadFile("testdata/acme-config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	const address = "https://schemas.example.test/acme/config/v1/config.schema.json"
	files := map[string]json.RawMessage{address: text}
	if ok, err := reaches(address, files, "https://schemas.naywee.com/mankit/config/v1/config.schema.json"); err != nil || ok {
		t.Errorf("acme reaches mankit/config/v1: %v, %v", ok, err)
	}
	if ok, err := reaches(address, files, address); err != nil || !ok {
		t.Errorf("acme does not reach itself: %v, %v", ok, err)
	}
}
