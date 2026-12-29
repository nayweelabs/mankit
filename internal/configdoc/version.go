package configdoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/problem"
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
		return nil
	}
	return problem.FailAt(problem.TypeRefused, "", path, fmt.Sprintf("%s was written by a newer release of the app (contracts %s; this one has %s), so nothing is written to it: update the app first", path, file, app))
}

// entry is one x-nw-default-history entry: a key's default up to and in the contracts release version.
type entry struct {
	version release
	value   any
}

// history is each spec key's x-nw-default-history, newest first, as the schema at root gives it, read from files, each schema file's text by its address (contracts.Closure); the reader takes the notes as data, so mankit reads them here (contracts reader, x-nw- notes).
// Only keys of spec itself are read, as every key is written flat there; a schema before its $ref and its allOf, depth first, the first that names a key's history wins, as the reader reads defaults.
func historyOf(root string, files map[string]json.RawMessage) (map[string][]entry, error) {
	w, top, err := walk(root, files)
	if err != nil {
		return nil, err
	}
	var specs []place
	if err := w.each(top, func(p place) {
		if props, ok := p.node["properties"].(map[string]any); ok {
			if spec, ok := props["spec"].(map[string]any); ok {
				specs = append(specs, place{p.file, spec})
			}
		}
	}); err != nil {
		return nil, err
	}
	out := map[string][]entry{}
	var bad error
	w.seen = map[uintptr]bool{}
	for _, s := range specs {
		if err := w.each(s, func(p place) {
			props, _ := p.node["properties"].(map[string]any)
			for key, v := range props {
				prop, _ := v.(map[string]any)
				list, ok := prop["x-nw-default-history"].([]any)
				if _, done := out[key]; !ok || done {
					continue
				}
				entries, err := entriesOf(list)
				if err != nil && bad == nil {
					bad = fmt.Errorf("%s: %s x-nw-default-history: %w", p.file, key, err)
				}
				out[key] = entries
			}
		}); err != nil {
			return nil, err
		}
	}
	return out, bad
}

// entriesOf is list, an x-nw-default-history, as entries; an entry that is not { version, value } with a release refuses the whole list, as the schema is built into contracts.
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
	mankit, _, err := contracts.Closure(MankitSchema)
	if err != nil {
		return err
	}
	root, files, err := contracts.Closure(schema)
	if err != nil {
		return err
	}
	ok, err := reaches(root, files, mankit)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("the config schema %s does not build on %s through its $ref or allOf, so it has none of mankit's shared keys", schema, MankitSchema)
	}
	return nil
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
