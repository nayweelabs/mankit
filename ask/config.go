package ask

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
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
func Remember(path string, t Type) error { return Set(path, t, Never) }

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
		return configdoc.EditMap(path, old, Section, adds, "a map of type: style", func(confirm *yaml.Node) bool {
			for _, p := range picks {
				var v *yaml.Node
				if p.Style != "" {
					v = configdoc.Scalar(string(p.Style))
				}
				configdoc.PutEntry(confirm, string(p.Type), v)
			}
			return true
		})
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
	return configdoc.Parse(path, b)
}
