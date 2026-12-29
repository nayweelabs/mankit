package configdoc

import (
	"cmp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Moves is what config migrate would do to a config doc to move it to this build's contracts release (Plan): the facts migrate and config check both read, kept here once. Nothing is written.
// A plan with nothing in it is "settings up to date" (UpToDate); a file newer than the app is its own result (Newer).
type Moves struct {
	// From is the file's metadata.contracts, "" when it names none: such a file is the oldest.
	From string
	// To is the version migrate writes, this build's contracts release; "" when the build names none, such as a pseudo-version, and migrate refuses.
	To string
	// Newer is true when the file names a newer contracts release than To: the app is older, so nothing is planned.
	Newer bool
	// Defaults is each key the file never sets whose default changed since From: migrate asks whether to keep the old one (D884, D890).
	Defaults []Changed
	// Asked is each key the file sets whose value a new major's upgrade step would change: migrate asks, the step's suggestion preselected (D904).
	Asked []Ask
	// Renames is each key the file sets that its schema marks x-nw-replaced: it moves to By, its value kept, with no question (D904), unless By is set to another value too (Conflict).
	Renames []Rename
	// Removals is each key the file sets that the schema drops in an x-nw-removed map (D887).
	Removals []Removed
}

// Changed is a key the file never sets whose default changed: Old is the default it reads as in the file's version (D895), New today's.
type Changed struct {
	Key      string
	Path     []string
	Old, New any
}

// Ask is a key the file sets, at Path, whose value a new major's upgrade step would change: Value is the file's, Suggested the step's.
type Ask struct {
	Path             []string
	Value, Suggested any
}

// Rename is a key the file sets that x-nw-replaced moves to By, the dotted name of the key in its place; Value is the file's, kept as it is.
// When the file sets By too, to the same value, the move is silent and the old key is dropped; to another value, ByValue, Conflict is true and migrate asks which one to keep: the plan decides nothing.
type Rename struct {
	Key      string
	Path     []string
	By       string
	Value    any
	ByValue  any
	Conflict bool
}

// Removed is a key the file sets that the schema's major drops, as its x-nw-removed note says: By takes its place, In is the major that drops it, such as config/v2.
type Removed struct {
	Key, By, In string
	Value       any
}

// UpToDate reports whether m holds nothing to do: config check says "settings up to date", and migrate changes nothing, not even metadata.contracts.
func (m Moves) UpToDate() bool {
	return !m.Newer && len(m.Defaults) == 0 && len(m.Asked) == 0 && len(m.Renames) == 0 && len(m.Removals) == 0
}

// Plan is what config migrate would do to the config doc of the app id, a document node (nil for no file), with the schema at root ("" is MankitSchema), to move it to this build's contracts release. It is the same for every app (the schema is the app's) and writes nothing.
// A metadata.contracts that is no release is refused, as every reader refuses it (fileContracts). A missing file plans nothing: it reads today's defaults.
func Plan(root, id string, doc *yaml.Node) (Moves, error) {
	s, err := schemaOf(root)
	if err != nil {
		return Moves{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := read(id, doc)
	if err != nil {
		return Moves{}, err
	}
	var m Moves
	if r.has {
		m.From = r.at.String()
	}
	if app, known := appContracts(); known {
		m.To = app.String()
	}
	if _, _, ok := newer(doc); ok {
		m.Newer = true
		return m, nil
	}
	today, err := s.today(r)
	if err != nil {
		return Moves{}, err
	}
	for name, o := range s.olden(r) {
		var now any
		if holder := under(today, o.path); holder != nil {
			now = holder[o.path[len(o.path)-1]]
		}
		if !sameValue(o.value, now) {
			m.Defaults = append(m.Defaults, Changed{Key: name, Path: o.path, Old: o.value, New: now})
		}
	}
	// Asked: filled by a new major's upgrade step (CT-RULE-3); config/v1 has none.
	for name, n := range s.notes.replaced {
		v, ok := valueIn(r.spec, n.path)
		if !ok {
			continue
		}
		move := Rename{Key: name, Path: n.path, By: n.by, Value: v}
		if by, set := valueIn(r.spec, strings.Split(n.by, ".")); set {
			move.ByValue, move.Conflict = by, !sameValue(v, by)
		}
		m.Renames = append(m.Renames, move)
	}
	for name, n := range s.notes.removed {
		if v, ok := valueIn(r.spec, strings.Split(name, ".")); ok {
			n.Value = v
			m.Removals = append(m.Removals, n)
		}
	}
	slices.SortFunc(m.Defaults, func(a, b Changed) int { return cmp.Compare(a.Key, b.Key) })
	slices.SortFunc(m.Renames, func(a, b Rename) int { return cmp.Compare(a.Key, b.Key) })
	slices.SortFunc(m.Removals, func(a, b Removed) int { return cmp.Compare(a.Key, b.Key) })
	return m, nil
}
