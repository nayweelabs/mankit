package settings

import (
	"errors"
	"fmt"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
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
		return configdoc.EditMap(path, old, key, v != nil, "a map; change it in the file by hand", func(m *yaml.Node) bool {
			return configdoc.PutEntry(m, entry, v)
		})
	})
}
