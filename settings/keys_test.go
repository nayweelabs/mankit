package settings_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// KeysIn finds an app's keys under spec in a Resource and at the top of a bare file, gives an empty spec a mapping to fill, and refuses a spec that holds no keys.
func TestKeysInFindsTheKeysInEitherForm(t *testing.T) {
	for name, c := range map[string]struct{ text, key string }{
		"resource": {"apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  projects: []\n", "projects"},
		"bare":     {"projects: []\n", "projects"},
		"empty":    {"apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(c.text), &doc); err != nil {
				t.Fatal(err)
			}
			keys, err := settings.KeysIn(doc.Content[0])
			if err != nil || keys == nil || keys.Kind != yaml.MappingNode {
				t.Fatalf("KeysIn = %v, %v", keys, err)
			}
			if c.key != "" && (len(keys.Content) != 2 || keys.Content[0].Value != c.key) {
				t.Fatalf("keys = %+v", keys.Content)
			}
		})
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte("apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec: [1]\n"), &doc); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.KeysIn(doc.Content[0]); err == nil || !strings.Contains(err.Error(), "line 5") {
		t.Fatalf("a spec of no keys: %v", err)
	}
}

// Form writes a bare text at an app's path in that app's Resource form, keeps a Resource, and refuses another app's.
func TestFormWritesTheAppsResource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	got, err := settings.Form(path, []byte("projects: []\n"))
	if err != nil || string(got) != "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  projects: []\n" {
		t.Fatalf("Form = %q, %v", got, err)
	}
	if again, err := settings.Form(path, got); err != nil || string(again) != string(got) {
		t.Fatalf("a Resource changed: %q, %v", again, err)
	}
	if _, err := settings.Form(path, []byte("apiVersion: naywee/other/config/v1\nkind: Config\nmetadata:\n  id: other\nspec: {}\n")); err == nil {
		t.Fatal("another app's Resource was taken")
	}
}

// A key's own Problem that CheckText refuses keeps its type and reason and carries its line in its place, its text the same; the key's Problem itself is left as it was.
func TestCheckTextKeepsAKeysProblemAtItsLine(t *testing.T) {
	own := problem.Fail(problem.TypeRefused, "wrong_type", "wait takes 1s")
	keys := []settings.Key{{Name: "wait", Check: func(settings.Key, string) error { return own }}}
	text := "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  wait: 2s\n"
	err := settings.CheckText(filepath.Join(t.TempDir(), "config.yaml"), []byte(text), keys)
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != "wrong_type" || len(p.At) != 1 || p.At[0].Line != 6 {
		t.Fatalf("want refused wrong_type at line 6, got %#v (%v)", p, err)
	}
	if err.Error() != "line 6: wait takes 1s" || len(own.At) != 0 {
		t.Fatalf("text %q, key's Problem %#v", err, own)
	}
}

// CheckText refuses a value Set would refuse, or a list where one value goes, naming its line in either form, and takes a key left out or empty.
func TestCheckTextRefusesWhatSetRefusesAtItsLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	keys := []settings.Key{
		{Name: "theme", Values: []string{"nord", "dracula"}},
		{Name: "wait", Check: func(k settings.Key, v string) error {
			if v != "1s" {
				return fmt.Errorf("%s takes 1s", k.Name)
			}
			return nil
		}},
	}
	head := "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n"
	for text, want := range map[string]string{
		"theme: nord\nwait: 1s\n":                        "",
		head + "  theme:\n  other: [1]\n":                "",
		"theme: solar\n":                                 "line 1: theme: \"solar\" is not one of nord, dracula",
		head + "  wait: 2s\n":                            "line 6: wait takes 1s",
		head + "  theme: [nord]\n":                       "line 6: theme is not a single value",
		"apiVersion: naywee/acme/config/v1\nspec: [1]\n": "line 2: spec is not a map of keys",
	} {
		err := settings.CheckText(path, []byte(text), keys)
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}
