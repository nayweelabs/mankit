package configdoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"sync"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/contracts/v2/reader"
	"gopkg.in/yaml.v3"
)

// MankitSchema is the schema of mankit's own keys, contracts mankit/config/v1: the one place its defaults are read from, through the shared contracts reader (G-CODE-9), so mankit keeps none of its own.
const MankitSchema = "mankit/config/v1/config.schema.json"

// schema is the reader of one schema and its notes on each spec key (notesOf), with the files it was read from and its root file's address, which Validate checks a registered one against; mu keeps the reader's calls one at a time, as a reader.Schema fills its caches as it reads, so the readers of other schemas never wait on it.
type schema struct {
	mu      sync.Mutex
	r       *reader.Schema
	notes   notes
	address string
	files   map[string]json.RawMessage
}

// newSchema is the schema at root, read from files, each schema file's text by its address, as contracts.Closure gives them.
func newSchema(root string, files map[string]json.RawMessage) (*schema, error) {
	r, err := reader.New(root, files)
	if err != nil {
		return nil, err
	}
	n, err := notesOf(root, files)
	if err != nil {
		return nil, err
	}
	return &schema{r: r, notes: n, address: root, files: files}, nil
}

// schemas is each schema the reader has read, by its contracts path; loading keeps their loads one at a time.
var (
	loading sync.Mutex
	schemas = map[string]*schema{}
)

// schemaOf is the reader of the schema at root, a contracts path; "" is MankitSchema.
func schemaOf(root string) (*schema, error) {
	if root == "" {
		root = MankitSchema
	}
	loading.Lock()
	defer loading.Unlock()
	if s, ok := schemas[root]; ok {
		return s, nil
	}
	if testRoot(root) {
		return nil, notRegistered(root)
	}
	address, files, err := contracts.Closure(root)
	if err == nil {
		var s *schema
		if s, err = newSchema(address, files); err == nil {
			schemas[root] = s
			return s, nil
		}
	}
	return nil, fmt.Errorf("the schema %s cannot be read: %w", root, err)
}

// testRoot reports whether root is a test schema's, under test/, which no contracts path takes: the one rule of which roots Register takes and Validate reads from the registry.
func testRoot(root string) bool { return strings.HasPrefix(root, "test/") }

// notRegistered is the failure of a test root that holds no registered schema, for every reader of the registry.
func notRegistered(root string) error { return fmt.Errorf("the schema %s is not registered", root) }

// Register makes root, a name under test/, which no contracts path takes, such as test/acme/config/v1, read the schema in texts, the first its root file and the rest the files it reaches, each by its $id, as schemaOf reads a contracts one: for a test of a reader outside this package, such as config check, on an invented schema.
func Register(root string, texts ...[]byte) error {
	if !testRoot(root) {
		return fmt.Errorf("%w: only a test schema, under test/, is, so no contracts path is ever replaced", notRegistered(root))
	}
	if strings.Contains(root, "..") || strings.Contains(root, "#") || path.Clean(root) != root {
		return fmt.Errorf("%w: a test root is a clean name, with no .. or #, so it is read as it is written", notRegistered(root))
	}
	files := map[string]json.RawMessage{}
	var address string
	for _, text := range texts {
		var id struct {
			ID string `json:"$id"`
		}
		if err := json.Unmarshal(text, &id); err != nil {
			return fmt.Errorf("the schema %s cannot be read: %w", root, err)
		}
		if address == "" {
			address = id.ID
		}
		files[id.ID] = text
	}
	s, err := newSchema(address, files)
	if err != nil {
		return fmt.Errorf("the schema %s cannot be read: %w", root, err)
	}
	loading.Lock()
	schemas[root] = s
	loading.Unlock()
	return nil
}

// Validate checks data against the schema at root, a contracts path with an optional #<JSON pointer> fragment, as contracts.Validate does, a refused one giving its *contracts.Invalid: a root under test/ against the files Register got for it (contracts.ValidateIn), and every other root against contracts' own, whatever is registered, so a test schema never shadows a contracts one.
func Validate(root string, data []byte) error {
	name, fragment, _ := strings.Cut(root, "#")
	if !testRoot(name) {
		return contracts.Validate(root, data)
	}
	loading.Lock()
	s, ok := schemas[name]
	loading.Unlock()
	if !ok {
		return notRegistered(name)
	}
	at := s.address
	if fragment != "" {
		at += "#" + fragment
	}
	return contracts.ValidateIn(at, s.files, data)
}

// reading is the config doc of the app id (nil for no file) as the reader takes it (thing), with what D895 needs: its spec as written and its metadata.contracts (has false: none, the oldest).
type reading struct {
	thing []byte
	spec  map[string]any
	file  bool
	at    release
	has   bool
}

// read is reading of the config doc of the app id; a metadata.contracts that is no release is refused (fileContracts).
// A document with no node, as a missing or empty file reads, is no file: it has no version, so it reads today's defaults, as Filled(nil) does.
func read(id string, doc *yaml.Node) (reading, error) {
	at, has, err := fileContracts(doc)
	if err != nil {
		return reading{}, err
	}
	t, spec, err := thing(id, doc, at, has)
	if err != nil {
		return reading{}, err
	}
	return reading{thing: t, spec: spec, file: doc != nil && len(doc.Content) > 0, at: at, has: has}, nil
}

// olden is each key of spec, at any depth and by its dotted name, the file never sets that reads, in its version, as an older default than the schema's (D895), with that default; a missing file sets nothing yet takes today's defaults, as it has no version.
func (s *schema) olden(r reading) map[string]old {
	out := map[string]old{}
	if !r.file {
		return out
	}
	for name, h := range s.notes.history {
		if setIn(r.spec, h.path) || under(r.spec, h.path) == nil {
			continue // set, or under no object the file holds, where the reader gives no default either
		}
		if v, ok := was(h.entries, r.at, r.has); ok {
			out[name] = old{h.path, v}
		}
	}
	return out
}

// old is a key's path in spec and the default it reads as in its file's version.
type old struct {
	path  []string
	value any
}

// setIn reports whether m, keys as written, sets the key of parts with a value, its first parts joined as one key and the rest under it, in any form: flat (serve.port: 1), nested (serve: {port: 1}) or mixed; a key written empty (null) is not set.
func setIn(m map[string]any, parts []string) bool {
	_, ok := valueIn(m, parts)
	return ok
}

// valueIn is the value m, keys as written, sets the key of parts to, in any form, as setIn finds it; ok is false when it is not set.
func valueIn(m map[string]any, parts []string) (any, bool) {
	for i := 1; i <= len(parts); i++ {
		v, ok := m[strings.Join(parts[:i], ".")]
		switch {
		case !ok || v == nil:
		case i == len(parts):
			return v, true
		default:
			if sub, isMap := v.(map[string]any); isMap {
				if v, ok := valueIn(sub, parts[i:]); ok {
					return v, true
				}
			}
		}
	}
	return nil, false
}

// under is the object of spec that holds the key of path, nil when one above it is missing or no object, such as one written null: the reader fills no default inside an object the file leaves out, and one written null is left out or, where null has a meaning, no object (contracts reader, Value and Empty keys).
func under(spec map[string]any, path []string) map[string]any {
	m := spec
	for _, p := range path[:len(path)-1] {
		sub, ok := m[p].(map[string]any)
		if !ok {
			return nil
		}
		m = sub
	}
	return m
}

// put sets the key of path in spec, as the reader gives spec, to value, where the reader would give the key today's default: under an object the file holds (under).
func put(spec map[string]any, path []string, value any) {
	if m := under(spec, path); m != nil {
		m[path[len(path)-1]] = value
	}
}

// thing is the config doc, a document node (nil for no file), as the reader takes it: the Resource of the app id, JSON, with the keys of either form under spec.
// A key written empty (null) is kept as null: the reader reads it as missing, as the schema says (contracts v2.43.1).
// A key written twice reads as its first, as every reader of a key finds it (KeyAt), so a file that holds one twice still reads.
// The file's metadata.contracts (at, when has) is kept, as mankit/config/v1 names it; spec is the keys as written, before the reader fills them.
func thing(id string, doc *yaml.Node, at release, has bool) ([]byte, map[string]any, error) {
	spec := map[string]any{}
	if doc != nil && len(doc.Content) > 0 {
		if keys := Keys(doc.Content[0]); keys != nil {
			if err := keys.Decode(&spec); err != nil {
				v, ferr := firstOfEach(keys)
				if ferr != nil {
					return nil, nil, err
				}
				spec, _ = v.(map[string]any)
			}
		}
	}
	finite(spec)
	out := map[string]any{"kind": Kind, "spec": spec}
	if id != "" {
		meta := map[string]any{"id": id}
		if has {
			meta["contracts"] = at.String()
		}
		out["apiVersion"], out["metadata"] = APIVersion(id), meta
	}
	b, err := json.Marshal(out)
	return b, spec, err
}

// firstOfEach is n decoded as yaml decodes it, save that a key a mapping holds twice takes its first value, for thing to read a file yaml.v3 refuses to decode for that alone; a merge key (<<) gives only the keys the mapping does not write itself.
func firstOfEach(n *yaml.Node) (any, error) {
	switch n.Kind {
	case yaml.AliasNode:
		return firstOfEach(n.Alias)
	case yaml.SequenceNode:
		l := make([]any, 0, len(n.Content))
		for _, e := range n.Content {
			v, err := firstOfEach(e)
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		return l, nil
	case yaml.MappingNode:
		m := map[string]any{}
		var merged []*yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Tag == "!!merge" {
				merged = append(merged, v)
				continue
			}
			if _, seen := m[k.Value]; seen {
				continue
			}
			val, err := firstOfEach(v)
			if err != nil {
				return nil, err
			}
			m[k.Value] = val
		}
		for _, v := range merged {
			from, err := firstOfEach(v)
			if err != nil {
				return nil, err
			}
			// A merge names one mapping or a list of them; the earlier of the list wins, as yaml merges them.
			list, ok := from.([]any)
			if !ok {
				list = []any{from}
			}
			for _, e := range list {
				em, _ := e.(map[string]any)
				for k, ev := range em {
					if _, seen := m[k]; !seen {
						m[k] = ev
					}
				}
			}
		}
		return m, nil
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// finite turns each float inside v, a map or list as yaml decodes it, that JSON cannot hold (.inf, -.inf, .nan) into its YAML text, so a config that holds one still reads.
func finite(v any) any {
	switch v := v.(type) {
	case float64:
		switch {
		case math.IsNaN(v):
			return ".nan"
		case math.IsInf(v, 1):
			return ".inf"
		case math.IsInf(v, -1):
			return "-.inf"
		}
	case map[string]any:
		for k, e := range v {
			v[k] = finite(e)
		}
	case []any:
		for i, e := range v {
			v[i] = finite(e)
		}
	}
	return v
}

// pointer is the JSON pointer of the key at path inside spec, such as /spec/queue.wait or /spec/confirm/delete.
func pointer(path []string) string {
	esc := strings.NewReplacer("~", "~0", "/", "~1")
	var b strings.Builder
	b.WriteString("/spec")
	for _, p := range path {
		b.WriteString("/" + esc.Replace(p))
	}
	return b.String()
}

// Text is a value the reader gives as a config.yaml shows it: a string as it is, a number or a true or false as written; anything else, such as a list, is "".
func Text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// Default is the value mankit's own key at path inside spec reads as in a config that does not set it, as MankitSchema says through the reader, shown as Text; "" when the schema gives it none.
// A path through a list names an entry by its index, such as commands 0 view, the view of a command that sets none.
// MankitSchema is built into contracts, so a schema that cannot be read is a broken build and panics.
func Default(path ...string) string {
	s, err := schemaOf(MankitSchema)
	if err == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		var empty []byte
		if empty, err = json.Marshal(map[string]any{"kind": Kind, "spec": holder(path)}); err == nil {
			var v any
			if v, _, err = s.r.Value(empty, nil, pointer(path), reader.Around{}); err == nil {
				return Text(v)
			}
		}
	}
	panic(fmt.Sprintf("configdoc: %s: %v", MankitSchema, err))
}

// holder is the empty value that holds the field at path: a map for a name, which leaves the field out, and for an index n a list of n+1 empty entries.
func holder(path []string) any {
	if len(path) <= 1 {
		return map[string]any{}
	}
	inner := holder(path[1:])
	if n, err := strconv.Atoi(path[0]); err == nil && n >= 0 {
		l := make([]any, n+1)
		for i := range n {
			l[i] = map[string]any{}
		}
		l[n] = inner
		return l
	}
	return map[string]any{path[0]: inner}
}

// Filled is the keys of the config doc of the app id, a document node (nil for no file), as the reader reads them with the schema at root ("" is MankitSchema): each missing key given its default, the one its file's version had (D895, olden). Nothing is written.
func Filled(root, id string, doc *yaml.Node) (map[string]any, error) {
	s, err := schemaOf(root)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := read(id, doc)
	if err != nil {
		return nil, err
	}
	spec, err := s.today(r)
	if err != nil {
		return nil, err
	}
	for _, o := range s.olden(r) {
		put(spec, o.path, o.value)
	}
	return spec, nil
}

// today is the spec of r as the reader fills it: each missing key given today's default, before olden gives a never-set key its version's.
func (s *schema) today(r reading) (map[string]any, error) {
	b, err := s.r.Fill(r.thing, nil, reader.Around{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Spec map[string]any `json:"spec"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	if out.Spec == nil {
		out.Spec = map[string]any{}
	}
	return out.Spec, nil
}

// Fill is data, a file of the kind the schema at root (a contracts path) says, as the shared reader reads it: each missing field given its default, by the schema's markers (G-CODE-9), so a marker contracts adds later needs no new mankit code. Nothing is written.
// Data the reader cannot read, such as text that is not one JSON value, is given as it is, so the caller's own check says what is wrong with it, as before.
func Fill(root string, data []byte) []byte {
	s, err := schemaOf(root)
	if err != nil {
		panic(fmt.Sprintf("configdoc: %v", err)) // the schema is built into contracts, so one that cannot be read is a broken build
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	filled, err := s.r.Fill(data, nil, reader.Around{})
	if err != nil {
		return data
	}
	return filled
}

// Changes is whether setting the key at path of the config doc of the app id to value changes what it reads as, with the schema at root: value nil takes the key out, and a json.Number is a number. A set to what the key already reads as, written or by its default (its version's, D895), changes nothing, so nothing is written.
func Changes(root, id string, doc *yaml.Node, path []string, value any) (bool, error) {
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
	if o, ok := s.olden(r)[strings.Join(path, ".")]; ok {
		return value != nil && !sameValue(value, o.value), nil // the key reads as its version's default, which the reader does not know
	}
	return s.r.Changes(r.thing, nil, pointer(path), value, reader.Around{})
}

// Field is one key a full write adds: its name in spec, and its value as Text gives it, Number when it is written bare, such as 90.
type Field struct {
	Key, Value string
	Number     bool
}

// Full is the keys a command that changed the config doc of the app id writes with its change (G-CODE-9 bullet 3, D490), as the reader gives them with the schema at root: each key of spec that is missing and has a value, today's default, in the reader's order.
// A key whose default in the file's version is an older one (D895, olden) is left out, so a write never moves a default and never writes a history default.
// Only keys of spec itself are given: an entry of a list, such as a command of commands, is a thing of its own, written whole by the command that changes it.
func Full(root, id string, doc *yaml.Node) ([]Field, error) {
	s, err := schemaOf(root)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := read(id, doc)
	if err != nil {
		return nil, err
	}
	fields, err := s.r.Full(r.thing, reader.Around{})
	if err != nil {
		return nil, err
	}
	unesc := strings.NewReplacer("~1", "/", "~0", "~")
	olden := s.olden(r)
	var out []Field
	for _, f := range fields {
		key, ok := strings.CutPrefix(f.Pointer, "/spec/")
		if !ok || strings.Contains(key, "/") {
			continue
		}
		key = unesc.Replace(key)
		if _, ok := olden[key]; ok {
			continue // reads as its version's default until config migrate asks (D895)
		}
		if Text(f.Value) == "" {
			continue
		}
		_, number := f.Value.(json.Number)
		out = append(out, Field{Key: key, Value: Text(f.Value), Number: number})
	}
	return out, nil
}

// sameValue reports whether a and b, JSON values as the reader gives them, are one value; numbers by their text.
func sameValue(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}
