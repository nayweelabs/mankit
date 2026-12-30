package configdoc

import (
	"strings"

	"gopkg.in/yaml.v3"
)

// IsDefault reports whether the key at path of the config doc of the app id, a document node (nil for no file), read with the schema at root ("" is MankitSchema), reads as its default: the doc does not hold it, holds it empty, or holds the default of the file's version (D1113, D1135).
// It is the flip of "set by you", the one compare that config list, the values route (isDefault) and config migrate's Kept (setByYou) all ask.
// That default is the key's x-nw-default-history entry for the file's metadata.contracts (was, D884, D895), else the schema's today; own, the key's default as the app gives it, such as settings.Key.Default, stands in when the schema gives none, such as for an app's key mankit's schema does not name.
// A value equal to that default reads as default, even when a full write put it there (G-CODE-9).
func IsDefault(root, id string, doc *yaml.Node, path []string, own string) (bool, error) {
	s, err := schemaOf(root)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := read(id, doc)
	if err != nil {
		return false, err
	}
	mine, err := s.setByYou(id, r, path, own)
	return !mine, err
}

// setByYou is the flip of IsDefault on r, read already, for a caller that holds s.mu, such as Plan: the file holds the key at another value than its version's default.
func (s *schema) setByYou(id string, r reading, path []string, own string) (bool, error) {
	v, set := valueIn(r.spec, path)
	if !set || v == "" {
		return false, nil
	}
	def, err := s.versionDefault(id, r, path)
	if err != nil {
		return false, err
	}
	if def == nil {
		// The schema gives no default: the app's own, as a config.yaml shows it; a value with no such text, such as a list, differs.
		return Text(v) == "" || Text(v) != own, nil
	}
	return !sameValue(v, def), nil
}

// versionDefault is the default the key at path reads as in r's version: its x-nw-default-history entry for the file's metadata.contracts (was), else today's (defaultOf); nil when the schema gives none.
func (s *schema) versionDefault(id string, r reading, path []string) (any, error) {
	if h, ok := s.historyOf(path); ok {
		if then, changed := was(h.entries, r.at, r.has); changed {
			return then, nil
		}
	}
	return s.defaultOf(id, path)
}

// historyOf is the x-nw-default-history of the key at path, by its dotted name, so a flat key and a nested one are one key.
func (s *schema) historyOf(path []string) (history, bool) {
	h, ok := s.notes.history[strings.Join(path, ".")]
	return h, ok
}
