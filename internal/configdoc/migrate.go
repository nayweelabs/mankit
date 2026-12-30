package configdoc

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/problem"
)

// Answers is what config migrate was told about a Plan's questions, by key; a question a map does not name is not answered yet (M7).
// Keep is each changed default (Changed.Key): true keeps the old value, written in the file as a set value; false takes the new default.
// OldKey is each rename Conflict (Rename.Key): true keeps the old key's value, written under By; false keeps By's value. Either way the old key is dropped.
type Answers struct {
	Keep   map[string]bool
	OldKey map[string]bool
}

// Refusal is the one-line refusal (G-CODE-8) of a migrate of m, a plan of the config.yaml at path, that must not write: a file newer than the app, or a build with no contracts release, which cannot tell what to move the file to (R6); nil when migrate may go on.
func (m Moves) Refusal(path string) error {
	if m.To == "" {
		return problem.FailAt(problem.TypeRefused, "", filepath.Base(path), "this build names no contracts release, so it cannot migrate; use a released build")
	}
	if m.Newer {
		return NewerFile(path, m.From, m.To)
	}
	return nil
}

// NewerFile is the refusal of path, a config.yaml written by a newer release of its app (contracts file; this build has app): the one line Unchanged, migrate and config check give, on the CLI and over HTTP alike.
// It names the app by the product ID its folder names (IDOf), "the app" when the folder names none, and the file by its name only, as every settings problem does, since a problem's place is never an absolute path (problem/v1).
func NewerFile(path, file, app string) error {
	name := IDOf(path)
	if name == "" {
		name = "the app"
	}
	return problem.FailAt(problem.TypeRefused, "", filepath.Base(path), fmt.Sprintf("your settings were moved by a newer %s (contracts %s; this one has %s): update the app first; nothing was changed", name, file, app))
}

// Migrated is text, the config.yaml at path, moved as m plans with a's answers, for config migrate to write once: each kept old default written as a set value, each renamed key moved to its By with its value (a Conflict's value as a says) and dropped,
// each removed key dropped, and, when stamp is set (the file's schema takes it, TakesContracts), metadata.contracts set to m.To. A bare file that is stamped is put in the Resource form first (Form), as only a Resource holds metadata.
// When a leaves a question unanswered (M7), only the answers are written, each taken new default too, as a set value, so the next Plan no longer asks it; nothing else moves and nothing is stamped, so the next run plans the rest.
// m is refused as Refusal refuses it. Asked is empty in config/v1: a new major's upgrade step fills it, and migrate then asks each with its Suggested preselected (D904).
func Migrated(path string, text []byte, m Moves, a Answers, stamp bool) ([]byte, error) {
	if err := m.Refusal(path); err != nil {
		return nil, err
	}
	done := !slices.ContainsFunc(m.Defaults, func(c Changed) bool { _, ok := a.Keep[c.Key]; return !ok }) &&
		!slices.ContainsFunc(m.Renames, func(r Rename) bool { _, ok := a.OldKey[r.Key]; return r.Conflict && !ok }) &&
		len(m.Asked) == 0 // Answers holds no answer to an upgrade step's question yet, so a plan with one is never done
	stamp = stamp && done
	if stamp {
		var err error
		if text, err = Form(path, text); err != nil {
			return nil, err
		}
	}
	doc, err := Parse(path, text)
	if err != nil {
		return nil, err
	}
	top := doc.Content[0]
	keys, err := Writable(top)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, c := range m.Defaults {
		keep, answered := a.Keep[c.Key]
		value := c.Old
		switch {
		case !answered:
			continue
		case !keep && done && !c.Held:
			continue // the new default: the file follows it without the key, and the stamped write's Full writes today's value (D480)
		case !keep:
			value = c.New
		}
		holder, name, err := holderOf(keys, c.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: %s cannot be written: %w", path, c.Key, err)
		}
		if err := setValue(holder, name, value, -1); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", path, c.Key, err)
		}
	}
	for _, r := range m.Renames {
		if _, answered := a.OldKey[r.Key]; !done && !(r.Conflict && answered) {
			continue
		}
		holder, at, prefix := entryOf(keys, r.Path)
		if holder == nil {
			return nil, fmt.Errorf("%s: %s is no longer in the file", path, r.Key)
		}
		holder.Content = slices.Delete(holder.Content, at, at+2)
		switch {
		case r.Conflict && a.OldKey[r.Key]:
			by, i, _ := entryOf(keys, strings.Split(r.By, "."))
			if by == nil {
				return nil, fmt.Errorf("%s: %s is no longer in the file", path, r.By)
			}
			if err := setValue(by, by.Content[i].Value, r.Value, i); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, r.By, err)
			}
		case r.Conflict, r.ByValue != nil:
			// By is present, its own value kept (a Conflict answered new-key, a null too, or the same value): the old key is dropped, nothing else changes.
		default:
			// By goes in the form the file holds it: in its object when the file sets that object (holderOf); else where the old key was, in the same form, when they share the object that holds it; else flat at the top of spec, as config set writes a key.
			parts := strings.Split(r.By, ".")
			target, name, place := keys, r.By, -1
			if h, i, _ := entryOf(keys, parts[:len(parts)-1]); h != nil && h.Content[i+1].Kind == yaml.MappingNode {
				if target, name, err = holderOf(keys, parts); err != nil {
					return nil, fmt.Errorf("%s: %s cannot be written: %w", path, r.By, err)
				}
			} else if rest, ok := strings.CutPrefix(r.By, prefix); ok {
				target, name = holder, rest
			}
			if target == holder {
				place = at
			}
			if err := setValue(target, name, r.Value, place); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, r.By, err)
			}
		}
	}
	for _, r := range m.Removals {
		if !done {
			break
		}
		if holder, at, _ := entryOf(keys, strings.Split(r.Key, ".")); holder != nil {
			holder.Content = slices.Delete(holder.Content, at, at+2)
		}
	}
	if stamp && IsResource(top) {
		if err := setContracts(top, m.To); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return encode.YAML(doc)
}

// entryOf is the mapping of keys, a config's keys as written, that sets the key of parts with a value, and the index of its key there, found as valueIn finds it, in any form: flat, nested or mixed; prefix is the dotted name of the objects above it, ending in a dot, "" at the top. holder is nil when it is not set.
func entryOf(keys *yaml.Node, parts []string) (holder *yaml.Node, at int, prefix string) {
	for i := 1; i <= len(parts); i++ {
		name := strings.Join(parts[:i], ".")
		k := KeyAt(keys, name)
		if k < 0 {
			continue
		}
		v := keys.Content[k+1]
		switch {
		case v.Kind == yaml.ScalarNode && v.Tag == "!!null":
		case i == len(parts):
			return keys, k, ""
		case v.Kind == yaml.MappingNode:
			if h, at, p := entryOf(v, parts[i:]); h != nil {
				return h, at, name + "." + p
			}
		}
	}
	return nil, 0, ""
}

// holderOf is the mapping of keys, a config's keys as written, to write the key of parts in, and its name there, in the form the file uses: under each object that holds it, nested or dotted (notify.toast: {...});
// an object that is missing or null is made a mapping, nested, unless the file holds its keys flat beside it (serve.browser: x), where the key is written flat too, dots and all, as config set writes it. An object that holds something else is refused.
func holderOf(keys *yaml.Node, parts []string) (*yaml.Node, string, error) {
	holder, rest := keys, parts[:len(parts)-1]
walk:
	for len(rest) > 0 {
		for i := len(rest); i >= 1; i-- {
			if v := Lookup(holder, strings.Join(rest[:i], ".")); v != nil && v.Kind == yaml.MappingNode {
				holder, rest = v, rest[i:]
				continue walk
			}
		}
		k := KeyAt(holder, rest[0])
		if k >= 0 && holder.Content[k+1].Tag != "!!null" {
			return nil, "", fmt.Errorf("%s is not a map", rest[0])
		}
		if k < 0 && flatIn(holder, rest[0]) {
			return holder, strings.Join(append(slices.Clone(rest), parts[len(parts)-1]), "."), nil
		}
		m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if k >= 0 {
			holder.Content[k+1] = m
		} else {
			holder.Content = append(holder.Content, Scalar(rest[0]), m)
		}
		holder, rest = m, rest[1:]
	}
	return holder, parts[len(parts)-1], nil
}

// flatIn reports whether the mapping m holds a key of the object name flat, as name.<key>.
func flatIn(m *yaml.Node, name string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if strings.HasPrefix(m.Content[i].Value, name+".") {
			return true
		}
	}
	return false
}

// setValue sets key in the mapping m to value, a JSON value as the reader gives it: in place when m holds key, else at index at of m's entries, or at its end when at is -1.
func setValue(m *yaml.Node, key string, value any, at int) error {
	n, err := nodeOf(value)
	if err != nil {
		return err
	}
	if i := KeyAt(m, key); i >= 0 {
		m.Content[i+1] = n
		return nil
	}
	if at < 0 || at > len(m.Content) {
		at = len(m.Content)
	}
	m.Content = slices.Insert(m.Content, at, Scalar(key), n)
	return nil
}

// nodeOf is v, a JSON value as the reader gives it, as a node of a config written from its node tree: a json.Number written bare, as it was.
func nodeOf(v any) (*yaml.Node, error) {
	switch v := v.(type) {
	case json.Number:
		tag := "!!int"
		if _, err := v.Int64(); err != nil {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: v.String()}, nil
	case map[string]any:
		m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		names := make([]string, 0, len(v))
		for k := range v {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, k := range names {
			n, err := nodeOf(v[k])
			if err != nil {
				return nil, err
			}
			m.Content = append(m.Content, Scalar(k), n)
		}
		return m, nil
	case []any:
		s := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for _, e := range v {
			n, err := nodeOf(e)
			if err != nil {
				return nil, err
			}
			s.Content = append(s.Content, n)
		}
		return s, nil
	}
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return nil, err
	}
	return &n, nil
}

// setContracts sets metadata.contracts of top, a Resource's top mapping, to version, adding metadata before spec when the file has none.
func setContracts(top *yaml.Node, version string) error {
	meta := Lookup(top, "metadata")
	switch {
	case meta == nil:
		meta = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		at := KeyAt(top, "spec")
		if at < 0 {
			at = len(top.Content)
		}
		top.Content = slices.Insert(top.Content, at, Scalar("metadata"), meta)
	case meta.Kind == yaml.ScalarNode && meta.Tag == "!!null":
		*meta = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	case meta.Kind != yaml.MappingNode:
		return fmt.Errorf("metadata is not a map, so metadata.contracts cannot be written")
	}
	return setValue(meta, "contracts", version, -1)
}
