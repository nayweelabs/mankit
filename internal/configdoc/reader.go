package configdoc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"go.naywee.com/contracts/v2/reader"
	"gopkg.in/yaml.v3"
)

// MankitSchema is the schema of mankit's own keys, contracts mankit/v7 app-config: the one place its defaults are read from, through the shared contracts reader (G-CODE-9), so mankit keeps none of its own.
const MankitSchema = "mankit/v7/app-config.schema.json"

// schema is the reader of one schema; mu keeps its calls one at a time, as a reader.Schema fills its caches as it reads, so the readers of other schemas never wait on it.
type schema struct {
	mu sync.Mutex
	r  *reader.Schema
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
	r, err := reader.Load(root)
	if err != nil {
		return nil, fmt.Errorf("the schema %s cannot be read: %w", root, err)
	}
	s := &schema{r: r}
	schemas[root] = s
	return s, nil
}

// thing is the config doc, a document node (nil for no file), as the reader takes it: the Resource of the app id, JSON, with the keys of either form under spec.
// A key written empty (null) is kept as null: the reader reads it as missing, as the schema says (contracts v2.43.1).
// A key written twice reads as its first, as every reader of a key finds it (KeyAt), so a file that holds one twice still reads.
func thing(id string, doc *yaml.Node) ([]byte, error) {
	spec := map[string]any{}
	if doc != nil && len(doc.Content) > 0 {
		if keys := Keys(doc.Content[0]); keys != nil {
			if err := keys.Decode(&spec); err != nil {
				v, ferr := firstOfEach(keys)
				if ferr != nil {
					return nil, err
				}
				spec, _ = v.(map[string]any)
			}
		}
	}
	finite(spec)
	out := map[string]any{"kind": Kind, "spec": spec}
	if id != "" {
		out["apiVersion"], out["metadata"] = APIVersion(id), map[string]any{"id": id}
	}
	return json.Marshal(out)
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

// Filled is the keys of the config doc of the app id, a document node (nil for no file), as the reader reads them with the schema at root ("" is MankitSchema): each missing key given its default. Nothing is written.
func Filled(root, id string, doc *yaml.Node) (map[string]any, error) {
	s, err := schemaOf(root)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := thing(id, doc)
	if err != nil {
		return nil, err
	}
	b, err := s.r.Fill(t, nil, reader.Around{})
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

// Changes is whether setting the key at path of the config doc of the app id to value changes what it reads as, with the schema at root: value nil takes the key out, and a json.Number is a number. A set to what the key already reads as, written or by its default, changes nothing, so nothing is written.
func Changes(root, id string, doc *yaml.Node, path []string, value any) (bool, error) {
	s, err := schemaOf(root)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := thing(id, doc)
	if err != nil {
		return false, err
	}
	return s.r.Changes(t, nil, pointer(path), value, reader.Around{})
}

// Field is one key a full write adds: its name in spec, and its value as Text gives it, Number when it is written bare, such as 90.
type Field struct {
	Key, Value string
	Number     bool
}

// Full is the keys a command that changed the config doc of the app id writes with its change (G-CODE-9 bullet 3, D490), as the reader gives them with the schema at root: each key of spec that is missing and has a value, in the reader's order.
// Only keys of spec itself are given: an entry of a list, such as a command of commands, is a thing of its own, written whole by the command that changes it.
func Full(root, id string, doc *yaml.Node) ([]Field, error) {
	s, err := schemaOf(root)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := thing(id, doc)
	if err != nil {
		return nil, err
	}
	fields, err := s.r.Full(t, reader.Around{})
	if err != nil {
		return nil, err
	}
	unesc := strings.NewReplacer("~1", "/", "~0", "~")
	var out []Field
	for _, f := range fields {
		key, ok := strings.CutPrefix(f.Pointer, "/spec/")
		if !ok || strings.Contains(key, "/") || Text(f.Value) == "" {
			continue
		}
		_, number := f.Value.(json.Number)
		out = append(out, Field{Key: unesc.Replace(key), Value: Text(f.Value), Number: number})
	}
	return out, nil
}
