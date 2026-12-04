package settings_test

import (
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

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
