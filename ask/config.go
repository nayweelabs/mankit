package ask

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/store"
)

// Section is the key of an app's config.yaml that holds a style per type: confirm: {delete: name, move: never}.
const Section = "confirm"

// Load reads the confirm: styles of the config file at path; a missing file or section sets nothing.
func Load(path string) (map[Type]Style, error) {
	doc, err := read(path)
	if err != nil {
		return nil, err
	}
	set := map[Type]Style{}
	var confirm *yaml.Node
	if keys := configdoc.Keys(doc.Content[0]); keys != nil {
		confirm = lookup(keys, Section)
	}
	if confirm == nil || confirm.Tag == "!!null" {
		return set, nil
	}
	if confirm.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: %s is not a map of type: style", path, Section)
	}
	for i := 0; i+1 < len(confirm.Content); i += 2 {
		k, v := confirm.Content[i].Value, confirm.Content[i+1].Value
		if !ValidType(k) {
			return nil, fmt.Errorf("%s: %s.%s is not a type of change", path, Section, k)
		}
		s, err := ParseStyle(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %s.%s: %w", path, Section, k, err)
		}
		set[Type(k)] = s
	}
	return set, nil
}

// Remember saves never for t in the config file at path, after the user asked to stop asking for it.
func Remember(path string, t Type) error { return Set(path, t, Never) }

// Set writes style s for t into path's confirm: section, in either form of the file (spec's in the Resource form), keeping every other key; an empty s removes t, so its default holds.
// It goes through the store (store.EditFile): inside a change that holds the folder's turn, such as remembering an answer in an app's change of its config folder, it joins that change.
func Set(path string, t Type, s Style) error { return SetAll(path, []Pick{{t, s}}) }

// Pick is one type's style for SetAll; an empty Style removes the type, so its default holds.
type Pick struct {
	Type  Type
	Style Style
}

// SetAll is Set for each of picks, in one edit of the file: all are written or none.
func SetAll(path string, picks []Pick) error {
	for _, p := range picks {
		if !ValidType(string(p.Type)) {
			return fmt.Errorf("%q is not a type of change", p.Type)
		}
		if p.Style != "" {
			if _, err := ParseStyle(string(p.Style)); err != nil {
				return err
			}
		}
	}
	if path == "" {
		return errors.New("no config folder on this system")
	}
	adds := slices.ContainsFunc(picks, func(p Pick) bool { return p.Style != "" })
	// Read, changed and written in the file's turn, so a change made meanwhile is never lost (ADR-S22).
	return store.EditFile(path, func(old []byte, _ bool) ([]byte, error) {
		start := old
		if len(bytes.TrimSpace(old)) == 0 && s != "" {
			var err error
			if start, err = configdoc.Form(path, old); err != nil { // a new file is a Resource
				return nil, err
			}
		}
		doc, err := parse(path, start)
		if err != nil {
			return nil, err
		}
		resource := configdoc.IsResource(doc.Content[0])
		root := configdoc.Writable(doc.Content[0])
		confirm := lookup(root, Section)
		switch {
		case confirm == nil && !adds:
			return old, nil
		case confirm == nil:
			confirm = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			root.Content = append(root.Content, scalar(Section), confirm)
		case confirm.Tag == "!!null":
			*confirm = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		case confirm.Kind != yaml.MappingNode:
			return nil, fmt.Errorf("%s: %s is not a map of type: style", path, Section)
		}
		for _, p := range picks {
			at := keyAt(confirm, string(p.Type))
			switch {
			case p.Style == "" && at >= 0:
				confirm.Content = slices.Delete(confirm.Content, at, at+2)
			case p.Style == "":
			case at >= 0:
				confirm.Content[at+1] = scalar(string(p.Style))
			default:
				confirm.Content = append(confirm.Content, scalar(string(p.Type)), scalar(string(p.Style)))
			}
		}
		if len(confirm.Content) == 0 {
			i := slices.Index(root.Content, confirm)
			root.Content = slices.Delete(root.Content, i-1, i+1)
		}
		if len(root.Content) == 0 && !resource {
			return []byte{}, nil
		}
		return encode.YAML(doc)
	})
}

// read parses path into a document whose first node is a mapping; a missing or empty file is an empty one.
func read(path string) (*yaml.Node, error) {
	if path == "" {
		return nil, errors.New("no config folder on this system")
	}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return parse(path, b)
}

// parse is the config.yaml at path as b holds it: keys at the top, an empty file an empty map.
func parse(path string, b []byte) (*yaml.Node, error) {
	doc := &yaml.Node{}
	if err := yaml.Unmarshal(b, doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		doc = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: expected keys at the top", path)
	}
	return doc, nil
}

// keyAt is the index of key in mapping m, or -1.
func keyAt(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// lookup is the value of key in mapping m, or nil.
func lookup(m *yaml.Node, key string) *yaml.Node {
	if i := keyAt(m, key); i >= 0 {
		return m.Content[i+1]
	}
	return nil
}

func scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }
