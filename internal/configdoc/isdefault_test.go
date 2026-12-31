package configdoc

import (
	"strings"
	"testing"
)

// A key reads as default unless the file holds it with a value that differs from the default of the file's version: its history entry for that version, else the schema's; a key the schema does not name compares with the app's own default (D1113, D1135).
func TestIsDefaultComparesWithTheVersionsDefault(t *testing.T) {
	root := acme(t)
	for _, c := range []struct {
		name, text, key, own string
		setByYou             bool // the flip of IsDefault
	}{
		{"the oldest file at its old default", resource("", "  size: small\n"), "size", "", false},
		{"the oldest file at today's default", resource("", "  size: large\n"), "size", "", true},
		{"a nested key at its old default", resource("", "  serve:\n    port: 7070\n"), "serve.port", "", false},
		{"a flat key at its old default", resource("", "  serve.port: 7070\n"), "serve.port", "", false},
		{"a nested key changed", resource("", "  serve:\n    port: 9090\n"), "serve.port", "", true},
		{"a version with today's defaults, at today's", resource("2.44.1", "  size: large\n"), "size", "", false},
		{"a version with today's defaults, at an old one", resource("2.44.1", "  size: small\n"), "size", "", true},
		{"a key with no history at its default", resource("2.44.1", "  shape: round\n"), "shape", "", false},
		{"a key with no history changed", resource("2.44.1", "  shape: square\n"), "shape", "", true},
		{"a key the file does not hold", resource("2.44.1", "  shape: square\n"), "size", "", false},
		{"a key held empty", resource("2.44.1", "  size:\n"), "size", "", false},
		{"a key the schema does not name, at the app's default", resource("2.44.1", "  colour: blue\n"), "colour", "blue", false},
		{"a key the schema does not name, changed", resource("2.44.1", "  colour: red\n"), "colour", "blue", true},
	} {
		got, err := IsDefault(root, "acme", docOf(t, c.text), strings.Split(c.key, "."), c.own)
		if err != nil || got != !c.setByYou {
			t.Errorf("%s: is default %v, %v; want %v", c.name, got, err, !c.setByYou)
		}
	}
}
