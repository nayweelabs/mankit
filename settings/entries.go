package settings

import (
	"bytes"
	"errors"
	"fmt"
	"slices"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/store"
)

// SetEntry writes value, a scalar or a small map such as {letter, color}, as entry of the map key in config.yaml at path, such as keys: <command id>: <key>; the map is made when missing.
// Like Set, it reads the file in its app's form and writes it whole in the file's turn; the other keys and their comments stay, though yaml.v3 may respace a line.
func SetEntry(path, key, entry string, value any) error {
	v := &yaml.Node{}
	if err := v.Encode(value); err != nil {
		return fmt.Errorf("%s.%s: %w", key, entry, err)
	}
	return editEntry(path, key, entry, v)
}

// UnsetEntry removes entry from the map key in config.yaml at path, and the map when that leaves it empty; a missing entry changes nothing.
func UnsetEntry(path, key, entry string) error { return editEntry(path, key, entry, nil) }

// editEntry sets entry of the map key to v, or removes it when v is nil.
func editEntry(path, key, entry string, v *yaml.Node) error {
	switch {
	case path == "":
		return ErrNoConfigDir
	case key == "" || entry == "":
		return errors.New("a map entry needs the map's key and its own")
	}
	// Read, changed and written in the file's turn, so a change made meanwhile is never lost (ADR-S22).
	return store.EditFile(path, func(old []byte, _ bool) ([]byte, error) {
		start := old
		if len(bytes.TrimSpace(old)) == 0 && v != nil {
			var err error
			if start, err = configdoc.Form(path, old); err != nil { // a new file is a Resource
				return nil, err
			}
		}
		doc, err := configdoc.Parse(path, start)
		if err != nil {
			return nil, err
		}
		resource := configdoc.IsResource(doc.Content[0])
		root, err := configdoc.Writable(doc.Content[0])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		m := configdoc.Lookup(root, key)
		switch {
		case m == nil && v == nil:
			return old, nil
		case m == nil:
			m = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			root.Content = append(root.Content, configdoc.Scalar(key), m)
		case m.Tag == "!!null":
			*m = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", LineComment: m.LineComment}
		case m.Kind != yaml.MappingNode:
			return nil, fmt.Errorf("%s: %s is not a map; change it in the file by hand", path, key)
		}
		at := configdoc.KeyAt(m, entry)
		switch {
		case v == nil && at < 0:
			return old, nil
		case v == nil:
			m.Content = slices.Delete(m.Content, at, at+2)
		case at >= 0:
			was := m.Content[at+1]
			v.HeadComment, v.LineComment, v.FootComment = was.HeadComment, was.LineComment, was.FootComment
			m.Content[at+1] = v
		default:
			if len(m.Content) == 0 {
				m.Style = 0 // {} takes its first entry in block style
			}
			m.Content = append(m.Content, configdoc.Scalar(entry), v)
		}
		if len(m.Content) == 0 {
			i := slices.Index(root.Content, m)
			root.Content = slices.Delete(root.Content, i-1, i+1)
		}
		if len(root.Content) == 0 && !resource {
			return []byte{}, nil
		}
		return encode.YAML(doc)
	})
}
