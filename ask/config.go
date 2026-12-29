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
	"go.naywee.com/mankit/v5/internal/configwrite"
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
	return stylesIn(path, doc)
}

// LoadText is Load of text, a whole config.yaml about to be written at path, in either form, such as an app's check of what its config door was sent; a refusal names the line.
func LoadText(path string, text []byte) (map[Type]Style, error) {
	doc, err := configdoc.Parse(path, text)
	if err != nil {
		return nil, err
	}
	return stylesIn(path, doc)
}

// stylesIn reads the confirm: styles of doc, the config at path.
func stylesIn(path string, doc *yaml.Node) (map[Type]Style, error) {
	set := map[Type]Style{}
	var confirm *yaml.Node
	if keys := configdoc.Keys(doc.Content[0]); keys != nil {
		confirm = configdoc.Lookup(keys, Section)
	}
	if confirm == nil || confirm.Tag == "!!null" {
		return set, nil
	}
	if confirm.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: line %d: %s is not a map of type: style", path, confirm.Line, Section)
	}
	for i := 0; i+1 < len(confirm.Content); i += 2 {
		k, v := confirm.Content[i].Value, confirm.Content[i+1].Value
		if !ValidType(k) {
			return nil, fmt.Errorf("%s: line %d: %s.%s is not a type of change", path, confirm.Content[i].Line, Section, k)
		}
		s, err := ParseStyle(v)
		if err != nil {
			return nil, fmt.Errorf("%s: line %d: %s.%s: %w", path, confirm.Content[i].Line, Section, k, err)
		}
		set[Type(k)] = s
	}
	return set, nil
}

// Remember saves never for t in the config file at path, after the user asked to stop asking for it.
// It writes without the app's config door, in full as SetAll writes; an app with one keeps the answer through prefs.Asker.Remember, which the door checks.
func Remember(path string, t Type) error { return SetAll(path, []Pick{Remembered(t)}) }

// Remembered is the pick "Remember my answer" keeps for t: never; the one home of a remembered answer's value.
func Remembered(t Type) Pick { return Pick{Type: t, Style: Never} }

// Keep keeps the answer only once the change worked, the one moment every door keeps it at: when worked and remember are set, keep is not nil
// and a is not a change to the system itself, keep saves the answer for a.Type, such as with Remember; otherwise it keeps nothing, so the question stays on.
func Keep(a Action, remember, worked bool, keep func(Type) error) error {
	if !worked || !remember || keep == nil || a.System {
		return nil
	}
	return keep(a.Type)
}

// Set writes style s for t into path's confirm: section, in either form of the file (spec's in the Resource form), keeping every other key; an empty s removes t, so its default holds.
// It goes through the store (store.EditFile): inside a change that holds the folder's turn, such as remembering an answer in an app's change of its config folder, it joins that change.
func Set(path string, t Type, s Style) error { return SetAll(path, []Pick{{t, s}}) }

// Pick is one type's style for SetAll; an empty Style removes the type, so its default holds.
type Pick struct {
	Type  Type
	Style Style
}

// SetAll is Set for each of picks, in one edit of the file: all are written or none.
// A change is written in full, as a config door with no Schema writes it (configwrite.Full of mankit's schema, G-CODE-9 bullet 3, D480): each of mankit's keys the file leaves out is added with its default.
func SetAll(path string, picks []Pick) error {
	edit, err := EditAll(path, picks)
	if err != nil {
		return err
	}
	if path == "" {
		return errors.New("no config folder on this system")
	}
	// Read, changed and written in the file's turn, so a change made meanwhile is never lost (ADR-S22).
	return store.EditFile(path, func(old []byte, there bool) ([]byte, error) {
		out, err := edit(old, there)
		if err != nil || out == nil || there && bytes.Equal(out, old) {
			return out, err
		}
		return configwrite.Full("", path, old, out)
	})
}

// EditAll is SetAll's change of the file at path, as store.EditFile takes it, for a writer that checks the whole file before it is written (settings.Door.Edit); a pick that is not a type and a style is refused before any edit.
func EditAll(path string, picks []Pick) (func(old []byte, there bool) ([]byte, error), error) {
	for _, p := range picks {
		if !ValidType(string(p.Type)) {
			return nil, fmt.Errorf("%q is not a type of change", p.Type)
		}
		if p.Style != "" {
			if _, err := ParseStyle(string(p.Style)); err != nil {
				return nil, err
			}
		}
	}
	adds := slices.ContainsFunc(picks, func(p Pick) bool { return p.Style != "" })
	return func(old []byte, _ bool) ([]byte, error) {
		start := old
		if len(bytes.TrimSpace(old)) == 0 && adds {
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
		confirm := configdoc.Lookup(root, Section)
		switch {
		case confirm == nil && !adds:
			return old, nil
		case confirm == nil:
			confirm = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			root.Content = append(root.Content, configdoc.Scalar(Section), confirm)
		case confirm.Tag == "!!null":
			*confirm = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		case confirm.Kind != yaml.MappingNode:
			return nil, fmt.Errorf("%s: %s is not a map of type: style", path, Section)
		}
		for _, p := range picks {
			at := configdoc.KeyAt(confirm, string(p.Type))
			switch {
			case p.Style == "" && at >= 0:
				confirm.Content = slices.Delete(confirm.Content, at, at+2)
			case p.Style == "":
			case at >= 0:
				confirm.Content[at+1] = configdoc.Scalar(string(p.Style))
			default:
				confirm.Content = append(confirm.Content, configdoc.Scalar(string(p.Type)), configdoc.Scalar(string(p.Style)))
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
	}, nil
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
	return configdoc.Parse(path, b)
}
