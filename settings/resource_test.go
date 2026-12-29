package settings_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/internal/configdoc/configdoctest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/theme"
	"gopkg.in/yaml.v3"
)

// resource is a config.yaml in the Resource form, its keys under spec.
const resource = "apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\nspec:\n  theme: nord # mine\n  confirm:\n    delete: name\n  token: abc\n"

func writeConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// In the Resource form the keys are spec's: Load, Set, ask and theme read and write them there, and every other byte stays.
func TestTheKeysOfAResourceAreSpecs(t *testing.T) {
	path := writeConfig(t, resource)
	keys := settings.Keys("example", settings.Key{Name: "token", Secret: true})
	if r := row(t, path, "theme"); r.Value != "nord" || !r.Set {
		t.Fatalf("theme = %+v", r)
	}
	if rows, err := settings.Load(path, []settings.Key{settings.Confirm(ask.Delete)}); err != nil || rows[0].Value != "name" || !rows[0].Set {
		t.Fatalf("confirm.delete = %+v, %v", rows, err)
	}
	if c, err := theme.LoadConfig(path); err != nil || c.Theme != "nord" {
		t.Fatalf("theme.LoadConfig = %+v, %v", c, err)
	}
	if styles, err := ask.Load(path); err != nil || styles[ask.Delete] != ask.Name {
		t.Fatalf("ask.Load = %v, %v", styles, err)
	}
	if err := settings.Set(path, keys, "theme", "gruvbox"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(path, keys, "background", "dark"); err != nil {
		t.Fatal(err)
	}
	// The first set writes the config in full; the second changes background's line alone.
	want := strings.Replace(configdoctest.InFull(strings.Replace(resource, "theme: nord # mine", "theme: gruvbox # mine", 1)), "  background: auto\n", "  background: dark\n", 1)
	if got := text(t, path); got != want {
		t.Fatalf("after set:\n%s\nwant:\n%s", got, want)
	}
	if err := ask.Set(path, ask.Edit, ask.Never); err != nil {
		t.Fatal(err)
	}
	if styles, _ := ask.Load(path); styles[ask.Edit] != ask.Never || !strings.HasPrefix(text(t, path), "apiVersion: naywee/example/config/v1\n") {
		t.Fatalf("after ask.Set:\n%s", text(t, path))
	}
}

// A Resource whose spec is empty takes its first key under spec.
func TestAnEmptySpecTakesItsFirstKey(t *testing.T) {
	for _, spec := range []string{"spec: {}\n", "spec:\n"} {
		path := writeConfig(t, "apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\n"+spec)
		if err := settings.Set(path, settings.Keys("example"), "theme", "nord"); err != nil {
			t.Fatalf("%q: %v", spec, err)
		}
		if got := text(t, path); !strings.HasSuffix(got, configdoctest.InFull("\nspec:\n  theme: nord\n")) {
			t.Fatalf("%q:\n%s", spec, got)
		}
		if r := row(t, path, "theme"); r.Value != "nord" {
			t.Fatalf("%q: %+v", spec, r)
		}
	}
}

// The door hides a secret under spec as it does at the top.
func TestTheDoorHidesASecretUnderSpec(t *testing.T) {
	path := writeConfig(t, resource)
	door := settings.Door{Path: func() string { return path }, Keys: settings.Keys("example", settings.Key{Name: "token", Secret: true})}
	f, err := door.Read()
	if err != nil || strings.Contains(f.Text, "abc") || !strings.Contains(f.Text, "token: "+settings.Hidden) {
		t.Fatalf("read = %+v, %v", f, err)
	}
}

// The files mankit writes meet contracts mankit/v3 app-config: a first write, and a door write of a Resource and of a bare text with every key mankit owns, features and queue among them.
func TestWrittenFilesMeetTheAppConfigSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "example", "config.yaml")
	if err := settings.Set(path, settings.Keys("example"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if err := ask.Set(path, ask.Delete, ask.Name); err != nil {
		t.Fatal(err)
	}
	door := settings.Door{Path: func() string { return path }, Keys: settings.Keys("example"), Schema: "mankit/v3/app-config.schema.json"}
	for _, sent := range []string{text(t, path), "theme: gruvbox\nconfirm:\n  edit: never\nfeatures:\n  off: [export]\n  on: [telemetry]\nqueue.wait: 45s\n"} {
		if err := door.Write(context.Background(), []byte(sent), settings.AnyVersion); err != nil {
			t.Fatal(err)
		}
		doc := map[string]any{}
		if err := yaml.Unmarshal([]byte(text(t, path)), &doc); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(doc)
		if err := contracts.Validate("mankit/v3/app-config.schema.json", raw); err != nil {
			t.Fatalf("%v\n%s", err, text(t, path))
		}
	}
}

// A door with a Schema refuses a text the schema refuses, bare or a Resource, at the first problem's line of the text as sent, and writes nothing; a secret's value never shows in the refusal.
func TestADoorWithASchemaRefusesAtTheLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	door := settings.Door{Path: func() string { return path }, Keys: settings.Keys("example", settings.Key{Name: "token", Secret: true}), Schema: "mankit/v3/app-config.schema.json"}
	for sent, line := range map[string]int{
		"token: Abc-9\ntheme: Nord Abc-9\n": 2,
		"apiVersion: naywee/example/config/v1\nkind: Config\nmetadata:\n  id: example\nspec:\n  confirm:\n    edit: sometimes\n": 7,
	} {
		err := door.Write(context.Background(), []byte(sent), settings.AnyVersion)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].Line != line || p.At[0].File != "config.yaml" {
			t.Errorf("%q: %v (%+v), want a refusal at line %d", sent, err, p, line)
			continue
		}
		if strings.Contains(p.Detail, "Abc-9") {
			t.Errorf("the secret shows: %s", p.Detail)
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q: a file was written", sent)
		}
	}
}

// A config of comments and no key keeps its comments when the first key is written: it stays bare, so nothing is dropped.
func TestTheFirstKeyKeepsACommentOnlyFilesComments(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("# my settings\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(path, settings.Keys("example"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); got != configdoctest.InFull("# my settings\ntheme: nord\n") {
		t.Fatalf("file:\n%s", got)
	}
}

// inExample is a config.yaml with text in a folder named example, the id a Resource there takes.
func inExample(t *testing.T, text string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Prepare, which an app's Apply hook relies on, refuses a text the schema refuses at its line and returns nothing.
func TestPrepareRefusesATextTheSchemaRefuses(t *testing.T) {
	path := inExample(t, "theme: nord\n")
	door := settings.Door{Path: func() string { return path }, Keys: settings.Keys("example"), Schema: "mankit/v3/app-config.schema.json"}
	full, err := door.Prepare([]byte("theme: nord\nconfirm:\n  edit: sometimes\n"), settings.AnyVersion)
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].Line != 3 || full != nil {
		t.Fatalf("prepare = %q, %v, want a refusal at line 3", full, err)
	}
}

// A secret changed while the app's Apply ran is checked against the schema as it is then, so the write refuses it and leaves the file as it is.
func TestTheWriteChecksTheSecretsItPutsBack(t *testing.T) {
	path := inExample(t, "theme: nord\n")
	door := settings.Door{Path: func() string { return path }, Keys: settings.Keys("example", settings.Key{Name: "theme", Secret: true}), Schema: "mankit/v3/app-config.schema.json"}
	changed := "theme: Nord Bad\n"
	door.Apply = func(_ context.Context, full []byte, write func([]byte) error) error {
		if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
		return write(full)
	}
	err := door.Write(context.Background(), []byte("theme: "+settings.Hidden+"\n"), settings.AnyVersion)
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused {
		t.Fatalf("write = %v, want a refusal", err)
	}
	if got := text(t, path); got != changed {
		t.Fatalf("file:\n%s", got)
	}
}

// config set of a retention key writes a whole number bare, so the file meets contracts mankit/v5 app-config, which types the keys as integers, and still meets mankit/v4's; it reads back as set.
func TestRetentionKeysAreWrittenAsWholeNumbers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	keys := settings.Keys("example")
	door := settings.Door{Path: func() string { return path }, Keys: keys, Schema: "mankit/v5/app-config.schema.json"}
	for _, set := range [][2]string{{"retention.logs.days", "60"}, {"retention.events.size-mb", "300"}, {"retention.logs.days", "61"}} {
		if err := door.Set(keys, set[0], set[1]); err != nil {
			t.Fatalf("%s %s: %v", set[0], set[1], err)
		}
	}
	if got := text(t, path); !strings.Contains(got, "retention.logs.days: 61\n") || !strings.Contains(got, "retention.events.size-mb: 300\n") {
		t.Fatalf("not bare:\n%s", got)
	}
	doc := map[string]any{}
	if err := yaml.Unmarshal([]byte(text(t, path)), &doc); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(doc)
	for _, schema := range []string{"mankit/v5/app-config.schema.json", "mankit/v4/app-config.schema.json"} {
		if err := contracts.Validate(schema, raw); err != nil {
			t.Errorf("%s: %v\n%s", schema, err, raw)
		}
	}
	rows, err := settings.Load(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Key == "retention.logs.days" && (r.Value != "61" || r.Source != settings.SourceFile) {
			t.Errorf("read back %+v", r)
		}
	}
}

// A Number key writes a value bare only when it is all digits: one its Check let through that YAML reads as another type, such as 0x1F, is quoted and reads back as set.
func TestANumberKeyWritesBareOnlyAllDigits(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	keys := []settings.Key{{Name: "count", Number: true}}
	door := settings.Door{Path: func() string { return path }, Keys: keys}
	if err := door.Set(keys, "count", "0x1F"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); strings.Contains(got, "count: 0x1F\n") {
		t.Fatalf("written bare:\n%s", got)
	}
}
