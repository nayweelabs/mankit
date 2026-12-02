// Package configdoc is the form of an app's config.yaml: a Resource (contracts mankit/v3 app-config) whose spec holds the keys, or the bare file before it, with the same keys at the top.
// Every package that reads or writes the keys finds them through Keys, so both forms read alike.
package configdoc

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"go.naywee.com/mankit/v5/home"
	"gopkg.in/yaml.v3"
)

// Kind is the kind of an app's config file.
const Kind = "Config"

// APIVersion is the form of the config file of the app whose product ID is id: naywee/<id>/config/v1, one per app (contracts apiversion/v1 forms.yaml).
func APIVersion(id string) string { return "naywee/" + id + "/config/v1" }

// idForm is the form of a product ID.
var idForm = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// IDOf is the product ID of the app whose config.yaml path is: the name of its folder (home.ID of home.Folder), as an app's folders are named by its ID; "" when that is no product ID, such as a test's own folder.
func IDOf(path string) string {
	if id := home.ID(filepath.Base(filepath.Dir(path))); idForm.MatchString(id) {
		return id
	}
	return ""
}

// Form is b, a config.yaml about to be written at path, in the Resource form of path's app: a bare text, an empty one too, is wrapped (Wrap); b stays as it is when it already is a Resource, or when path names no app (IDOf).
func Form(path string, b []byte) ([]byte, error) {
	id := IDOf(path)
	if id == "" {
		return b, nil
	}
	return Wrap(b, id)
}

// IsResource reports whether root, a file's top mapping, is the Resource form: it has apiVersion and spec.
func IsResource(root *yaml.Node) bool {
	return root != nil && root.Kind == yaml.MappingNode && lookup(root, "apiVersion") != nil && hasKey(root, "spec")
}

// Keys is the mapping that holds the app's keys in root, a file's top mapping: spec in the Resource form, root itself in the bare one; nil for a Resource whose spec is empty or not a mapping, which holds no key.
func Keys(root *yaml.Node) *yaml.Node {
	if !IsResource(root) {
		return root
	}
	if spec := lookup(root, "spec"); spec != nil && spec.Kind == yaml.MappingNode {
		return spec
	}
	return nil
}

// Writable is Keys for a change to the node tree: a Resource whose spec is empty or null gets a mapping there, which it gives back.
func Writable(root *yaml.Node) *yaml.Node {
	if keys := Keys(root); keys != nil {
		if len(keys.Content) == 0 {
			keys.Style = 0 // spec: {} takes its first key in block style
		}
		return keys
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "spec" {
			root.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			return root.Content[i+1]
		}
	}
	return root
}

// Map is the keys of m, a file decoded as a map: spec's in the Resource form, m's in the bare one.
func Map(m map[string]any) map[string]any {
	if _, ok := m["apiVersion"]; !ok {
		return m
	}
	spec, ok := m["spec"]
	if !ok {
		return m
	}
	keys, _ := spec.(map[string]any)
	if keys == nil {
		keys = map[string]any{}
	}
	return keys
}

// Decode decodes the keys of b, a config.yaml in either form, into v; an empty file decodes nothing.
func Decode(b []byte, v any) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return nil
	}
	keys := Keys(doc.Content[0])
	if keys == nil {
		return nil
	}
	return keys.Decode(v)
}

// Wrap is the bare config b in the Resource form of the app id, every line of it, comments too, under spec; a file already a Resource is given back as it is.
func Wrap(b []byte, id string) ([]byte, error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) > 0 {
		root := doc.Content[0]
		if root.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("expected keys at the top")
		}
		if IsResource(root) {
			return b, nil
		}
		if root.Style&yaml.FlowStyle != 0 {
			return nil, fmt.Errorf("the keys are written in {braces}")
		}
	}
	nl := "\n"
	if i := bytes.IndexByte(b, '\n'); i > 0 && b[i-1] == '\r' {
		nl = "\r\n"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "apiVersion: %s%skind: %s%smetadata:%s  id: %s%sspec:", APIVersion(id), nl, Kind, nl, nl, id, nl)
	lines := strings.SplitAfter(strings.TrimSuffix(string(b), nl), "\n")
	if len(doc.Content) == 0 || len(lines) == 1 && lines[0] == "" {
		out.WriteString(" {}" + nl)
		return []byte(out.String()), nil
	}
	out.WriteString(nl)
	for _, line := range lines {
		if strings.TrimSpace(line) == "---" {
			continue
		}
		if strings.TrimRight(line, "\r\n") != "" {
			out.WriteString("  ")
		}
		out.WriteString(line)
	}
	out.WriteString(nl)
	return []byte(out.String()), nil
}

// KeysText is the keys of b, a config.yaml in either form, as a bare text of their own, for a reader that decodes strictly; an empty file is empty.
func KeysText(b []byte) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return b, nil
	}
	keys := Keys(doc.Content[0])
	if keys == nil || len(keys.Content) == 0 {
		return nil, nil
	}
	return yaml.Marshal(keys)
}

// AppendKeys is cur, a config.yaml in either form, with add, bare keys, added after its keys: at the end of a bare file, or at the end of a Resource whose spec is its last part, two spaces in; ok is false when they cannot be added so.
func AppendKeys(cur, add []byte) (out []byte, ok bool) {
	var doc yaml.Node
	if yaml.Unmarshal(cur, &doc) != nil {
		return nil, false
	}
	merged := append(bytes.TrimRight(cur, "\n"), '\n', '\n')
	if len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return append(merged, add...), true
	}
	top := doc.Content[0]
	keys := Keys(top)
	if top.Content[len(top.Content)-2].Value != "spec" || keys == nil || keys.Style&yaml.FlowStyle != 0 || len(keys.Content) == 0 {
		return nil, false
	}
	indent := strings.Repeat(" ", keys.Content[0].Column-1)
	for _, line := range strings.SplitAfter(string(add), "\n") {
		if strings.TrimSpace(line) != "" {
			merged = append(merged, indent...)
		}
		merged = append(merged, line...)
	}
	return merged, true
}

func hasKey(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return true
		}
	}
	return false
}

func lookup(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}
