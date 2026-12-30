package configdoc

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Moves is what config migrate would do to a config doc to move it to this build's contracts release (Plan): the facts migrate and config check both read, kept here once. Nothing is written.
// A plan with nothing in it, of a file that names its metadata.contracts, is "settings up to date" (UpToDate); a file newer than the app is its own result (Newer).
type Moves struct {
	// From is the file's metadata.contracts, "" when it names none: such a file is the oldest.
	From string
	// To is the version migrate writes, this build's contracts release; "" when the build names none, such as a pseudo-version, and migrate refuses.
	To string
	// Newer is true when the file names a newer contracts release than To: the app is older, so nothing is planned.
	Newer bool
	// Unstamped is true when the file names no metadata.contracts and its schema takes one: it is read as the oldest, so it is behind even with nothing else to move, and migrate stamps it (From "", the report's "none").
	Unstamped bool
	// Defaults is each key the file never sets whose default changed since From, and each it holds at that old default, as it is not set by you (not IsDefault, D1113): migrate asks whether to keep the old one (D884, D890).
	Defaults []Changed
	// Kept is each key set by you (not IsDefault: its value differs from its default in From) whose default changed since From: migrate never touches it, and its report lists it as "Kept, you set them" (D901, D1113).
	Kept []Kept
	// Asked is each key the file sets whose value a new major's upgrade step would change: migrate asks, the step's suggestion preselected (D904).
	Asked []Ask
	// Renames is each key the file sets that its schema marks x-nw-replaced: it moves to By, its value kept, with no question (D904), unless By is set to another value too (Conflict).
	Renames []Rename
	// Removals is each key the file sets that the schema drops in an x-nw-removed map (D887).
	Removals []Removed
}

// Changed is a key the file never sets whose default changed: Old is the default it reads as in the file's version (D895), New today's.
// Held is true when the file holds the key at Old, a value equal to its default, so it is not set by you (D1113): a migrate that takes New writes it, as the file's own Old would hold otherwise.
type Changed struct {
	Key      string
	Path     []string
	Old, New any
	Held     bool
}

// Kept is a key the file sets, at Path, whose default changed since the file's version: Value is the file's, New today's default.
type Kept struct {
	Key        string
	Path       []string
	Value, New any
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

// UpToDate reports whether m holds nothing to do: config check says "settings up to date", and migrate changes nothing, not even metadata.contracts. Kept is no work: migrate never touches it. An Unstamped file is behind: migrate stamps it.
func (m Moves) UpToDate() bool {
	return !m.Newer && !m.Unstamped && len(m.Defaults) == 0 && len(m.Asked) == 0 && len(m.Renames) == 0 && len(m.Removals) == 0
}

// Plan is what config migrate would do to the config doc of the app id, a document node (nil for no file), with the schema at root ("" is MankitSchema), to move it to this build's contracts release. It is the same for every app (the schema is the app's) and writes nothing.
// A metadata.contracts that is no release is refused, as every reader refuses it (fileContracts). A missing file plans nothing: it reads today's defaults.
// A schema that takes no metadata.contracts (TakesContracts), such as an app-config one or "", plans nothing but To, and From and Newer as for any file: it is up to date, as migrate turns such a door away, unless a newer release wrote it, which every writer refuses. On one that takes it, a file that names no metadata.contracts is Unstamped.
func Plan(root, id string, doc *yaml.Node) (Moves, error) {
	takes, err := TakesContracts(root)
	if err != nil {
		return Moves{}, err
	}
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
	if app, known := appContracts(); known {
		m.To = app.String()
	}
	if r.has {
		m.From = r.at.String()
	}
	if _, _, ok := newer(doc); ok {
		m.Newer = true
		return m, nil
	}
	if !takes {
		return m, nil
	}
	m.Unstamped = r.file && !r.has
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
	for name, h := range s.notes.history {
		v, set := valueIn(r.spec, h.path)
		if !set {
			continue
		}
		then, changed := was(h.entries, r.at, r.has)
		if !changed {
			continue
		}
		now, err := s.defaultOf(id, h.path)
		if err != nil {
			return Moves{}, err
		}
		if sameValue(then, now) {
			continue
		}
		// Only a key set by you is Kept; one the file holds at its old default is asked about as a key never set is (D1113).
		mine, err := s.setByYou(id, r, h.path, "")
		if err != nil {
			return Moves{}, err
		}
		if mine {
			m.Kept = append(m.Kept, Kept{Key: name, Path: h.path, Value: v, New: now})
		} else {
			m.Defaults = append(m.Defaults, Changed{Key: name, Path: h.path, Old: then, New: now, Held: true})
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
	slices.SortFunc(m.Kept, func(a, b Kept) int { return cmp.Compare(a.Key, b.Key) })
	slices.SortFunc(m.Renames, func(a, b Rename) int { return cmp.Compare(a.Key, b.Key) })
	slices.SortFunc(m.Removals, func(a, b Removed) int { return cmp.Compare(a.Key, b.Key) })
	return m, nil
}

// defaultOf is today's default of the key at path in the config doc of the app id, as the reader gives it to a file that holds only the objects above the key; nil when it has none.
func (s *schema) defaultOf(id string, path []string) (any, error) {
	spec := map[string]any{}
	holder := spec
	for _, p := range path[:len(path)-1] {
		sub := map[string]any{}
		holder[p], holder = sub, sub
	}
	doc := map[string]any{"kind": Kind, "spec": spec}
	if id != "" {
		doc["apiVersion"], doc["metadata"] = APIVersion(id), map[string]any{"id": id}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	today, err := s.today(reading{thing: b})
	if err != nil {
		return nil, err
	}
	if holder := under(today, path); holder != nil {
		return holder[path[len(path)-1]], nil
	}
	return nil, nil
}
