package settings

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
)

// CheckText refuses text, a whole config.yaml about to be written at path, in either form, where one of keys holds a value Set would refuse, or more than one value, naming the line; a key the text leaves out or empties takes its default.
// Its errors name the file by its name, or open with the line, never its path: the door puts the file in the place it names (refusedAt), so a detail never shows the absolute path.
// An app's config door check (Door.Check) calls it on mankit's keys it uses, such as the queue's, beside ask.LoadText for confirm: and the features store's Check, before it checks its own keys.
func CheckText(path string, text []byte, keys []Key) error {
	doc, err := configdoc.Parse(fileOf(path), text)
	if err != nil {
		return err
	}
	if err := configdoc.CheckSpec(doc.Content[0]); err != nil {
		return err
	}
	m := configdoc.Keys(doc.Content[0])
	if m == nil {
		return nil
	}
	for _, k := range keys {
		v := configdoc.Lookup(m, k.Name)
		// A ReadOnly key is skipped, not compared with the file on disk: the door sends the whole file, so the key comes back as it was read, and its own command (such as `command edit` for commands) is what checks and changes it.
		switch {
		case configdoc.Unset(v) || k.ReadOnly:
		case v.Kind != yaml.ScalarNode:
			return fmt.Errorf("line %d: %s is not a single value", v.Line, k.Name)
		default:
			err := check(k, v.Value)
			// A key's own Problem with no place takes the line in its place, a copy, so its type and reason stay readable and its text is the same.
			if p, ok := err.(*problem.Problem); ok && len(p.At) == 0 {
				at := *p
				at.At = []problem.Place{{Line: v.Line}}
				return &at
			}
			if err != nil {
				return fmt.Errorf("line %d: %w", v.Line, err)
			}
		}
	}
	return nil
}
