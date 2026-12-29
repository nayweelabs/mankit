package configdoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.naywee.com/contracts/v2"
	"gopkg.in/yaml.v3"
)

// contractsModule is the module whose release a config's metadata.contracts names.
const contractsModule = "go.naywee.com/contracts/v2"

// release is a contracts release, such as 2.44.0; the zero value is none.
type release struct{ major, minor, patch int }

// parseRelease is text, a contracts release with or without its v (2.44.0, v2.44.0), or ok false when it is none, such as a pseudo-version.
func parseRelease(text string) (release, bool) {
	parts := strings.Split(strings.TrimPrefix(text, "v"), ".")
	if len(parts) != 3 {
		return release{}, false
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || p != strconv.Itoa(v) {
			return release{}, false
		}
		n[i] = v
	}
	return release{n[0], n[1], n[2]}, true
}

// less reports whether r is an older release than o.
func (r release) less(o release) bool {
	if r.major != o.major {
		return r.major < o.major
	}
	if r.minor != o.minor {
		return r.minor < o.minor
	}
	return r.patch < o.patch
}

func (r release) String() string { return fmt.Sprintf("%d.%d.%d", r.major, r.minor, r.patch) }

// appContracts is the contracts release this build carries, from its build info; ok is false for a build that names none, such as a pseudo-version or a local replace, which is never guessed.
var appContracts = sync.OnceValues(func() (release, bool) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return release{}, false
	}
	for _, m := range info.Deps {
		if m.Path != contractsModule {
			continue
		}
		if m.Replace != nil {
			m = m.Replace
		}
		return parseRelease(m.Version)
	}
	return release{}, false
})

// fileContracts is the metadata.contracts of the config doc (nil for no file): has is false when the file names none, the oldest (contracts mankit/config/v1); a value that is no release is refused, so nothing is read from a guess (G-CODE-6).
func fileContracts(doc *yaml.Node) (r release, has bool, err error) {
	if doc == nil || len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return release{}, false, nil
	}
	meta := Lookup(doc.Content[0], "metadata")
	if meta == nil || meta.Kind != yaml.MappingNode {
		return release{}, false, nil
	}
	v := Lookup(meta, "contracts")
	if v == nil || v.Kind == yaml.ScalarNode && (v.Tag == "!!null" || v.Value == "") {
		return release{}, false, nil
	}
	if r, ok := parseRelease(v.Value); ok && v.Kind == yaml.ScalarNode && !strings.HasPrefix(v.Value, "v") {
		return r, true, nil
	}
	return release{}, false, fmt.Errorf("line %d: metadata.contracts is %q, not a contracts release such as 2.44.0", v.Line, v.Value)
}

// newer is the file's metadata.contracts when it names a newer contracts release than this build carries; ok is false when it does not, or when either is not known.
func newer(doc *yaml.Node) (file, app release, ok bool) {
	file, has, err := fileContracts(doc)
	app, known := appContracts()
	return file, app, err == nil && has && known && app.less(file)
}

// Unchanged refuses, type refused, a write that makes old, the config.yaml at path, into out (nil: removed or replaced) when old names a newer contracts release in metadata.contracts than this build carries: such a file is read with the keys this app knows and nothing is written to it. A write that changes nothing passes.
// Every writer of a config.yaml calls it in the file's turn, before it writes.
func Unchanged(path string, old, out []byte) error {
	if bytes.Equal(old, out) {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal(old, &doc) != nil {
		return nil // the writer's own check says what is wrong with the file
	}
	file, app, ok := newer(&doc)
	if !ok {
		return nil // a build with no known contracts release cannot tell a newer file, so it writes as before; config migrate refuses on such a build (174e)
	}
	return newerFile(path, file.String(), app.String())
}

// Created is out, the text of a config.yaml mankit creates where no file was, for a schema that takes the field (TakesContracts), with metadata.contracts set to this build's contracts release, so it reads today's defaults; a build with no known release writes none and invents nothing.
// A text that is no Resource with block metadata, or one that names its version already, is given back as it is; a file already there is never given one, as only config migrate moves it (174e).
func Created(out []byte) []byte {
	app, known := appContracts()
	var doc yaml.Node
	if !known || yaml.Unmarshal(out, &doc) != nil || len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return out
	}
	meta := Lookup(doc.Content[0], "metadata")
	if meta == nil || meta.Kind != yaml.MappingNode || meta.Style&yaml.FlowStyle != 0 || len(meta.Content) == 0 || Lookup(meta, "contracts") != nil {
		return out
	}
	last := meta.Content[len(meta.Content)-1]
	if last.Kind != yaml.ScalarNode || strings.Contains(last.Value, "\n") || last.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return out
	}
	lines := bytes.SplitAfter(out, []byte("\n"))
	if last.Line > len(lines) {
		return out
	}
	line := []byte(strings.Repeat(" ", meta.Content[0].Column-1) + "contracts: " + app.String() + "\n")
	if !bytes.HasSuffix(lines[last.Line-1], []byte("\n")) {
		line = append([]byte("\n"), line...)
	}
	stamped := slices.Concat(slices.Concat(lines[:last.Line]...), line, slices.Concat(lines[last.Line:]...))
	var check yaml.Node
	if yaml.Unmarshal(stamped, &check) != nil {
		return out
	}
	if r, has, err := fileContracts(&check); err != nil || !has || r != app || !reflect.DeepEqual(specOf(out), specOf(stamped)) {
		return out
	}
	return stamped
}

// specOf is the keys of a config text, for Created to keep them as they were.
func specOf(b []byte) map[string]any {
	var m map[string]any
	_ = yaml.Unmarshal(b, &m)
	return Map(m)
}

// entry is one x-nw-default-history entry: a key's default up to and in the contracts release version.
type entry struct {
	version release
	value   any
}

// history is a key's path in spec and its x-nw-default-history, newest first.
type history struct {
	path    []string
	entries []entry
}

// notes is what the schema at root notes about each key of spec, at any depth, by its dotted name: its x-nw-default-history and its x-nw-replaced, and the root's x-nw-removed map; the reader takes the notes as data, so mankit reads them here (contracts reader, x-nw- notes).
type notes struct {
	history  map[string]history
	replaced map[string]replaced
	removed  map[string]Removed
}

// replaced is a key's path in spec and the key its x-nw-replaced note names in its place ({ by }).
type replaced struct {
	path []string
	by   string
}

// notesOf is the notes of the schema at root, read from files, each schema file's text by its address (contracts.Closure).
// A schema before its $ref and its allOf, depth first, the first that names a key's note wins, as the reader reads defaults.
// x-nw-removed is read from the top of the root's file and of each file it reaches, as an app's config builds on mankit/config/vN, whose map notes the shared keys it drops (D887); the root's note on a key wins. Each note is { by, in }, as contracts' check keeps it.
func notesOf(root string, files map[string]json.RawMessage) (notes, error) {
	w, top, err := walk(root, files)
	if err != nil {
		return notes{}, err
	}
	var specs []place
	if err := w.each(top, func(p place) {
		if props, ok := p.node["properties"].(map[string]any); ok {
			if spec, ok := props["spec"].(map[string]any); ok {
				specs = append(specs, place{p.file, spec})
			}
		}
	}); err != nil {
		return notes{}, err
	}
	out := notes{history: map[string]history{}, replaced: map[string]replaced{}, removed: map[string]Removed{}}
	visit := func(file string, full []string, prop map[string]any) error {
		name := strings.Join(full, ".")
		if list, ok := prop["x-nw-default-history"].([]any); ok {
			if _, done := out.history[name]; !done {
				entries, err := entriesOf(list)
				if err != nil {
					return fmt.Errorf("%s: %s x-nw-default-history: %w", file, name, err)
				}
				out.history[name] = history{full, entries}
			}
		}
		if note, ok := prop["x-nw-replaced"]; ok {
			if _, done := out.replaced[name]; !done {
				m, _ := note.(map[string]any)
				by, _ := m["by"].(string)
				if by == "" {
					return fmt.Errorf("%s: %s x-nw-replaced: %v is not { by } with a key", file, name, note)
				}
				out.replaced[name] = replaced{full, by}
			}
		}
		return nil
	}
	for _, s := range specs {
		if err := w.keys(s, nil, map[uintptr]bool{}, visit); err != nil {
			return notes{}, err
		}
	}
	w.seen = map[uintptr]bool{}
	var bad error
	if err := w.each(top, func(p place) {
		v, ok := p.node["x-nw-removed"]
		if !ok || bad != nil || !isRoot(w.docs[p.file], p.node) {
			return
		}
		m, ok := v.(map[string]any)
		if !ok {
			bad = fmt.Errorf("%s: x-nw-removed: %v is not a map of dropped keys", p.file, v)
			return
		}
		for key, v := range m {
			note, _ := v.(map[string]any)
			by, _ := note["by"].(string)
			in, _ := note["in"].(string)
			if by == "" || in == "" {
				bad = fmt.Errorf("%s: x-nw-removed %s: %v is not { by, in }", p.file, key, v)
				return
			}
			if _, done := out.removed[key]; !done {
				out.removed[key] = Removed{Key: key, By: by, In: in}
			}
		}
	}); err != nil {
		return notes{}, err
	}
	if bad != nil {
		return notes{}, bad
	}
	return out, nil
}

// isRoot reports whether node is doc, a schema file's top object.
func isRoot(doc any, node map[string]any) bool {
	m, ok := doc.(map[string]any)
	return ok && reflect.ValueOf(m).Pointer() == reflect.ValueOf(node).Pointer()
}

// keys calls visit on each key of the object schema p, whose path in spec is path, and on the keys under each, with the file it is in, its path and its schema; above is the objects on the way to p, so a schema that names itself ends.
func (w walker) keys(p place, path []string, above map[uintptr]bool, visit func(file string, full []string, prop map[string]any) error) error {
	id := reflect.ValueOf(p.node).Pointer()
	if above[id] {
		return nil
	}
	above[id] = true
	defer delete(above, id)
	var subs []place
	var names [][]string
	w.seen = map[uintptr]bool{}
	var bad error
	if err := w.each(p, func(q place) {
		props, _ := q.node["properties"].(map[string]any)
		for key, v := range props {
			prop, ok := v.(map[string]any)
			if !ok {
				continue
			}
			full := append(slices.Clip(path), key)
			if err := visit(q.file, full, prop); err != nil && bad == nil {
				bad = err
			}
			subs, names = append(subs, place{q.file, prop}), append(names, full)
		}
	}); err != nil {
		return err
	}
	if bad != nil {
		return bad
	}
	for i, sub := range subs {
		if err := w.keys(sub, names[i], above, visit); err != nil {
			return err
		}
	}
	return nil
}

// entriesOf is list, an x-nw-default-history, as entries, newest first whatever the order the schema writes them in (was reads them so); an entry that is not { version, value } with a release refuses the whole list, as the schema is built into contracts.
func entriesOf(list []any) ([]entry, error) {
	out := make([]entry, 0, len(list))
	for _, e := range list {
		m, _ := e.(map[string]any)
		text, _ := m["version"].(string)
		value, has := m["value"]
		r, ok := parseRelease(text)
		if !ok || !has || strings.HasPrefix(text, "v") {
			return nil, fmt.Errorf("%v is not { version, value } with a release such as 2.43.1", e)
		}
		out = append(out, entry{r, value})
	}
	slices.SortStableFunc(out, func(a, b entry) int {
		switch {
		case b.version.less(a.version):
			return -1
		case a.version.less(b.version):
			return 1
		}
		return 0
	})
	return out, nil
}

// was is the default a key never set reads as in a file of contracts release file (has false: no metadata.contracts, the oldest), from its history h, newest first (D895): the oldest entry whose version is file's or later, as mankit/config/v1's metadata.contracts says ("a default whose x-nw-default-history entry is this version or later is still the old one here"); ok is false when none is, and the schema's default holds.
func was(h []entry, file release, has bool) (any, bool) {
	for i := len(h) - 1; i >= 0; i-- {
		if !has || !h[i].version.less(file) {
			return h[i].value, true
		}
	}
	return nil, false
}

// configFolder is a schema path in an app's config folder, <app>/config/v<n>/.
var configFolder = regexp.MustCompile(`^[a-z][a-z0-9-]*/config/v[0-9]+/`)

// SharesMankit refuses schema, the Schema of an app's config door, when it is an <app>/config/vN schema that does not reach mankit/config/v1 through its $ref and allOf: an app names its own config/vN schema, and mankit's shared keys come from mankit/config/v1. A schema in no config folder is the app's own to name.
func SharesMankit(schema string) error {
	if !configFolder.MatchString(schema) {
		return nil
	}
	ok, err := buildsOnMankit(schema)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the config schema %s does not build on %s through its $ref or allOf, so it has none of mankit's shared keys", schema, MankitSchema)
	}
	return nil
}

// built is buildsOnMankit's answer for each schema it was asked of, so a writer reads each schema's closure once; building keeps the asks one at a time.
var (
	building sync.Mutex
	built    = map[string]builds{}
)

// builds is one answer of buildsOnMankit.
type builds struct {
	ok  bool
	err error
}

// buildsOnMankit reports whether schema, a contracts path, reaches mankit/config/v1 through its $ref and allOf; the schemas are built into contracts, so each answer is kept (built).
func buildsOnMankit(schema string) (bool, error) {
	building.Lock()
	defer building.Unlock()
	b, ok := built[schema]
	if !ok {
		b.ok, b.err = reachesMankit(schema)
		built[schema] = b
	}
	return b.ok, b.err
}

// reachesMankit is buildsOnMankit, read from the schema's closure.
func reachesMankit(schema string) (bool, error) {
	root, files, err := contracts.Closure(schema)
	if err != nil {
		return false, err
	}
	return reachesMankitIn(root, files)
}

// reachesMankitIn reports whether the schema at root, read from files, each by its address, reaches mankit/config/v1 through its $ref and allOf: the one test of buildsOnMankit, for a contracts schema and a registered one (Register) alike.
func reachesMankitIn(root string, files map[string]json.RawMessage) (bool, error) {
	mankit, _, err := contracts.Closure(MankitSchema)
	if err != nil {
		return false, err
	}
	return reaches(root, files, mankit)
}

// TakesContracts reports whether schema, a config door's Schema, takes metadata.contracts, so a file created for it may name its version (Created): it must build on mankit/config/v1. "" (settings.Set, a door that names no schema) is false, as such an app may check its file against an older app-config schema, which does not take the field; its file reads as the oldest (R4b).
// A schema that cannot be read is its error, for the writer to report rather than write a file with no version. A test schema (Register) is answered from its own files, by the same test.
func TakesContracts(schema string) (bool, error) {
	if schema == "" {
		return false, nil
	}
	ok, err := buildsOnMankit(schema)
	if err != nil {
		return false, fmt.Errorf("the schema %s cannot be read: %w", schema, err)
	}
	return ok, nil
}

// reaches reports whether the schema at root, read from files (contracts.Closure), reaches the schema file at address through its $ref and allOf.
func reaches(root string, files map[string]json.RawMessage, address string) (bool, error) {
	w, top, err := walk(root, files)
	if err != nil {
		return false, err
	}
	address, _, _ = strings.Cut(address, "#")
	reached := false
	err = w.each(top, func(p place) { reached = reached || p.file == address })
	return reached, err
}

// walk is a walker over files, each schema file's text by its address (contracts.Closure), and the object root names.
func walk(root string, files map[string]json.RawMessage) (walker, place, error) {
	docs := map[string]any{}
	for address, text := range files {
		dec := json.NewDecoder(bytes.NewReader(text))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return walker{}, place{}, fmt.Errorf("%s: %w", address, err)
		}
		docs[address] = v
	}
	w := walker{docs: docs, seen: map[uintptr]bool{}}
	top, err := w.at("", root)
	return w, top, err
}

// place is a schema object and the address of the file it is in, for its $ref.
type place struct {
	file string
	node map[string]any
}

// walker finds schema objects across files by $ref.
type walker struct {
	docs map[string]any
	seen map[uintptr]bool
}

// at is the object ref names, read against the file base.
func (w walker) at(base, ref string) (place, error) {
	u, err := url.Parse(ref)
	if err != nil {
		return place{}, err
	}
	if base != "" {
		b, err := url.Parse(base)
		if err != nil {
			return place{}, err
		}
		u = b.ResolveReference(u)
	}
	fragment := u.Fragment
	u.Fragment = ""
	file := u.String()
	v, ok := w.docs[file]
	if !ok {
		return place{}, fmt.Errorf("%s is not among the schema's files", file)
	}
	if fragment != "" {
		for _, part := range strings.Split(strings.TrimPrefix(fragment, "/"), "/") {
			part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
			m, _ := v.(map[string]any)
			if v, ok = m[part]; !ok {
				return place{}, fmt.Errorf("%s#%s is not in the file", file, fragment)
			}
		}
	}
	node, ok := v.(map[string]any)
	if !ok {
		return place{}, fmt.Errorf("%s#%s is not a schema object", file, fragment)
	}
	return place{file, node}, nil
}

// each calls fn on p, then on what its $ref names and on each of its allOf, depth first, each object once.
func (w walker) each(p place, fn func(place)) error {
	id := reflect.ValueOf(p.node).Pointer()
	if w.seen[id] {
		return nil
	}
	w.seen[id] = true
	fn(p)
	if ref, ok := p.node["$ref"].(string); ok {
		next, err := w.at(p.file, ref)
		if err != nil {
			return err
		}
		if err := w.each(next, fn); err != nil {
			return err
		}
	}
	all, _ := p.node["allOf"].([]any)
	for _, s := range all {
		if m, ok := s.(map[string]any); ok {
			if err := w.each(place{p.file, m}, fn); err != nil {
				return err
			}
		}
	}
	return nil
}
