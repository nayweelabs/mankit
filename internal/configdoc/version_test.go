package configdoc

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/problem"
	"gopkg.in/yaml.v3"
)

// acme is the invented schema of testdata/acme-config.schema.json, read as schemaOf reads a contracts one.
func acme(t *testing.T) string {
	t.Helper()
	return testSchema(t, "v1", "testdata/acme-config.schema.json")
}

// testSchema is the invented acme/config/<major> schema in file, with the files it reaches, read as schemaOf reads a contracts one, by its root; each file's address is its $id.
func testSchema(t *testing.T, major, file string, reached ...string) string {
	t.Helper()
	root := "test/acme/config/" + major
	var texts [][]byte
	for _, f := range append([]string{file}, reached...) {
		text, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, text)
	}
	if err := Register(root, texts...); err != nil {
		t.Fatal(err)
	}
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

// Register takes only a root under test/, so a test never replaces a contracts schema; any other root is refused in one line.
func TestRegisterTakesOnlyATestRoot(t *testing.T) {
	text, err := os.ReadFile("testdata/acme-config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{MankitSchema, "mankit/config/v1", "acme/config/v1", "", "tests/acme/config/v1"} {
		if err := Register(root, text); err == nil || !strings.Contains(err.Error(), "only a test schema, under test/") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: %v", root, err)
		}
	}
	// A test root is clean, so the name registered is the name read.
	for _, root := range []string{"test/../mankit/config/v1", "test/a..b/config/v1", "test/acme/config/v1#/x", "test/acme//config/v1", "test/./acme/config/v1", "test/acme/config/v1/"} {
		if err := Register(root, text); err == nil || !strings.Contains(err.Error(), "the schema "+root+" is not registered: a test root is a clean name") || strings.Contains(err.Error(), "\n") {
			t.Errorf("%q: %v", root, err)
		}
	}
	if _, err := schemaOf(MankitSchema); err != nil {
		t.Fatal(err)
	}
	// A test root never registered reads as such, as Validate says it.
	if _, err := schemaOf("test/never/config/v1"); err == nil || err.Error() != "the schema test/never/config/v1 is not registered" {
		t.Errorf("an unregistered test root: %v", err)
	}
	if err := Register("test/register/config/v1", text); err != nil {
		t.Errorf("a test root: %v", err)
	}
}

// Validate checks a test root against the files Register got and a contracts path against contracts' own, even with another schema held under that path: a file with no spec, which acme's schema takes and mankit/config/v1 refuses, is refused there as contracts.Validate refuses it.
func TestValidateOfAContractsPathIgnoresTheRegistry(t *testing.T) {
	root := acme(t)
	noSpec := []byte(`{"apiVersion": "naywee/acme/config/v1", "kind": "Config", "metadata": {"id": "acme"}}`)
	if err := Validate(root, noSpec); err != nil {
		t.Fatalf("the test root: %v", err)
	}
	if err := Validate(root+"#/$defs/spec", []byte(`{"size": "huge"}`)); !errors.As(err, new(*contracts.Invalid)) {
		t.Fatalf("a pointer into the test root: %v", err)
	}
	loading.Lock()
	held, had := schemas[MankitSchema]
	schemas[MankitSchema] = schemas[root]
	loading.Unlock()
	t.Cleanup(func() {
		loading.Lock()
		defer loading.Unlock()
		if had {
			schemas[MankitSchema] = held
		} else {
			delete(schemas, MankitSchema)
		}
	})
	want := contracts.Validate(MankitSchema, noSpec)
	var invalid *contracts.Invalid
	if !errors.As(want, &invalid) {
		t.Fatalf("contracts.Validate takes a file with no spec: %v", want)
	}
	err := Validate(MankitSchema, noSpec)
	var got *contracts.Invalid
	if !errors.As(err, &got) || len(got.Failures) != len(invalid.Failures) {
		t.Fatalf("Validate %v, contracts.Validate %v", err, want)
	}
	for i, f := range got.Failures {
		if f.Location != invalid.Failures[i].Location || f.Message != invalid.Failures[i].Message {
			t.Errorf("failure %d: %+v, contracts.Validate %+v", i, f, invalid.Failures[i])
		}
	}
	if err := Validate("test/never/config/v1", noSpec); err == nil || errors.As(err, new(*contracts.Invalid)) {
		t.Errorf("a test root not registered: %v", err)
	}
}

// mankit's own keys are read from contracts mankit/config/v1, the schema every app's config/v1 shares.
func TestMankitKeysAreReadFromConfigV1(t *testing.T) {
	if MankitSchema != "mankit/config/v1/config.schema.json" {
		t.Fatalf("MankitSchema is %s", MankitSchema)
	}
	if got := Default("queue.wait"); got != "30s" {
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

// A full write never writes a history default: a key whose version's default is an older one is left out, so the file reads the same (G-CODE-9, D895); a set to that default changes nothing.
func TestAWriteWritesNoHistoryDefault(t *testing.T) {
	root := acme(t)
	doc := docOf(t, resource("2.41.0", "  size: small\n"))
	fields, err := Full(root, "acme", doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		if f.Key == "size" || f.Key == "serve" {
			t.Errorf("%s written as %q", f.Key, f.Value)
		}
	}
	doc = docOf(t, resource("2.41.0", "  shape: square\n"))
	fields, err = Full(root, "acme", doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fields {
		if f.Key == "size" {
			t.Errorf("size, never set and medium in 2.41.0, written as %q", f.Value)
		}
	}
	if changes, err := Changes(root, "acme", doc, []string{"size"}, "medium"); err != nil || changes {
		t.Errorf("set to the version's default: changes %v, %v", changes, err)
	}
	if changes, err := Changes(root, "acme", doc, []string{"size"}, "large"); err != nil || !changes {
		t.Errorf("set to today's default: changes %v, %v", changes, err)
	}
}

// D895 holds at every depth: serve.port, nested in the schema, reads its version's default in Filled and Changes.
func TestANestedKeyReadsAsItsVersionsDefault(t *testing.T) {
	root := acme(t)
	port := func(spec map[string]any) any {
		serve, _ := spec["serve"].(map[string]any)
		return serve["port"]
	}
	for _, c := range []struct {
		name, text string
		want       string
	}{
		{"no metadata.contracts is the oldest", resource("", "  serve: {}\n"), "7070"},
		{"the entry's version", resource("2.42.0", "  serve: {}\n"), "7070"},
		{"newer than the entry", resource("2.43.0", "  serve: {}\n"), "8080"},
		{"no object holds it, as the reader fills none", resource("", "  shape: square\n"), ""},
		{"an object written null holds nothing", resource("", "  serve:\n"), ""},
		{"set nested", resource("", "  serve:\n    port: 9090\n"), "9090"},
	} {
		spec, err := Filled(root, "acme", docOf(t, c.text))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := port(spec)
		if Text(got) != c.want {
			t.Errorf("%s: serve.port %v, want %s", c.name, got, c.want)
		}
	}
	for name, text := range map[string]string{"no serve object": resource("", "  shape: square\n"), "serve written null": resource("", "  serve:\n")} {
		if changes, err := Changes(root, "acme", docOf(t, text), []string{"serve", "port"}, json.Number("7070")); err != nil || !changes {
			t.Errorf("%s: a set of serve.port to 7070 changes %v, %v, want a change", name, changes, err)
		}
	}
	doc := docOf(t, resource("2.41.0", "  serve: {}\n"))
	if changes, err := Changes(root, "acme", doc, []string{"serve", "port"}, json.Number("7070")); err != nil || changes {
		t.Errorf("set to the version's default: changes %v, %v", changes, err)
	}
	if changes, err := Changes(root, "acme", doc, []string{"serve", "port"}, json.Number("8080")); err != nil || !changes {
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

// A file mankit creates names this build's contracts release, so it reads today's defaults; a build with none writes none, and a text with a version or no Resource is given back as it is.
func TestACreatedFileNamesTheBuildsRelease(t *testing.T) {
	build := appContracts
	t.Cleanup(func() { appContracts = build })
	appContracts = func() (release, bool) { return release{2, 44, 0}, true }
	created, err := Form("/cfg/acme/config.yaml", []byte("size: small\nserve: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(Created(created))
	if !strings.Contains(got, "metadata:\n  id: acme\n  contracts: 2.44.0\n") || got != strings.Replace(string(created), "  id: acme\n", "  id: acme\n  contracts: 2.44.0\n", 1) {
		t.Fatalf("created:\n%s", got)
	}
	spec, err := Filled(acme(t), "acme", docOf(t, got))
	serve, _ := spec["serve"].(map[string]any)
	if err != nil || spec["size"] != "small" || Text(serve["port"]) != "8080" {
		t.Errorf("created file reads %v, %v", spec, err)
	}
	for _, text := range []string{resource("2.40.0", "  size: small\n"), "size: small\n"} {
		if got := string(Created([]byte(text))); got != text {
			t.Errorf("changed %q to %q", text, got)
		}
	}
	appContracts = func() (release, bool) { return release{}, false }
	if got := Created(created); string(got) != string(created) {
		t.Errorf("a build with no release wrote %q", got)
	}
}

// A missing or empty file has no version, so it reads today's defaults, as Filled(nil) does: a set to a key's oldest history default changes it, so the set writes (R7).
func TestAMissingFileReadsTodaysDefaults(t *testing.T) {
	root := acme(t)
	for name, doc := range map[string]*yaml.Node{"no file": nil, "empty node": {}, "empty file": docOf(t, ""), "blank file": docOf(t, "\n\n")} {
		spec, err := Filled(root, "acme", doc)
		if err != nil || spec["size"] != "large" || spec["serve"] != nil {
			t.Errorf("%s reads %v, %v", name, spec, err)
		}
		if doc == nil {
			continue
		}
		if changes, err := Changes(root, "acme", doc, []string{"size"}, "small"); err != nil || !changes {
			t.Errorf("%s: a set to the oldest default changes %v, %v", name, changes, err)
		}
		if changes, err := Changes(root, "acme", doc, []string{"serve", "port"}, json.Number("7070")); err != nil || !changes {
			t.Errorf("%s: a set of serve.port to its old default changes %v, %v", name, changes, err)
		}
	}
}

// History entries are read newest first whatever the order the schema writes them in, so a key reads its version's default either way (R1).
func TestHistoryInAnyOrderReadsTheSame(t *testing.T) {
	newestFirst, err := entriesOf([]any{map[string]any{"version": "2.44.0", "value": "medium"}, map[string]any{"version": "2.40.0", "value": "small"}})
	if err != nil {
		t.Fatal(err)
	}
	oldestFirst, err := entriesOf([]any{map[string]any{"version": "2.40.0", "value": "small"}, map[string]any{"version": "2.44.0", "value": "medium"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   release
		has  bool
		want any
	}{{release{}, false, "small"}, {release{2, 40, 0}, true, "small"}, {release{2, 41, 0}, true, "medium"}, {release{2, 44, 0}, true, "medium"}, {release{2, 44, 1}, true, nil}} {
		a, _ := was(newestFirst, c.at, c.has)
		b, _ := was(oldestFirst, c.at, c.has)
		if a != c.want || b != c.want {
			t.Errorf("at %v (has %v): newest first %v, oldest first %v, want %v", c.at, c.has, a, b, c.want)
		}
	}
}

// TakesContracts gives the error of a schema that cannot be read, for the writer to report it; a registered test schema takes the field, as the app's config/vN schema it stands in for does.
func TestTakesContractsGivesTheSchemasError(t *testing.T) {
	if ok, err := TakesContracts(acme(t)); !ok || err != nil {
		t.Errorf("a test schema: %v, %v", ok, err)
	}
	if ok, err := TakesContracts(""); ok || err != nil {
		t.Errorf("no schema: %v, %v", ok, err)
	}
	if ok, err := TakesContracts(MankitSchema); !ok || err != nil {
		t.Errorf("mankit/config/v1: %v, %v", ok, err)
	}
	if ok, err := TakesContracts("mankit/v3/app-config.schema.json"); ok || err != nil {
		t.Errorf("an old app-config schema: %v, %v", ok, err)
	}
	if ok, err := TakesContracts("nosuch/config/v1/config.schema.json"); ok || err == nil || strings.Contains(err.Error(), "\n") {
		t.Errorf("a schema that cannot be read: %v, %v", ok, err)
	}
}
