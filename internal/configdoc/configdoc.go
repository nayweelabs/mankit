// Package configdoc is the form of an app's config.yaml: a Resource (contracts mankit/v3 app-config) whose spec holds the keys, or the bare file before it, with the same keys at the top.
// Every package that reads or writes the keys finds them through Keys, so both forms read alike.
package configdoc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/problem"
	"gopkg.in/yaml.v3"
)

// Kind is the kind of an app's config file.
const Kind = "Config"

// versions is the version of each app's config form that the app named (Use), guarded by mu.
var (
	mu       sync.RWMutex
	versions = map[string]int{}
)

// Use makes v the version of the config form of the app id, such as hubman's 2; an app calls it in an init, before anything reads its config, and an app that calls nothing stays on 1.
// A version below 1, an id that is no product ID, or a second call for id with another version is a programming error, so it panics at start-up.
func Use(id string, v int) {
	if v < 1 || !idForm.MatchString(id) {
		panic(fmt.Sprintf("configdoc: config form %d of app %q: the version must be 1 or more and the id a product ID", v, id))
	}
	mu.Lock()
	defer mu.Unlock()
	if was, ok := versions[id]; ok && was != v {
		panic(fmt.Sprintf("configdoc: app %q already reads config form %d, not %d", id, was, v))
	}
	versions[id] = v
}

// Version is the version of the config form of the app id: the one it named (Use), else 1.
func Version(id string) int {
	mu.RLock()
	defer mu.RUnlock()
	if v, ok := versions[id]; ok {
		return v
	}
	return 1
}

// APIVersion is the form of the config file of the app whose product ID is id: naywee/<id>/config/v<Version(id)>, one per app (contracts apiversion/v2 forms.yaml).
func APIVersion(id string) string { return fmt.Sprintf("naywee/%s/config/v%d", id, Version(id)) }

// Read is b, the config.yaml at path, for a reader of its bytes such as the config door; Decode, KeysText and Parse read through it, so no reader takes a file in another form.
// When path's app is past v1 (Use), a file in another form, the old one with keys at the top or a Resource of another apiVersion, is refused and never read or rewritten as if it were new: moving it is the app's own upgrade.
func Read(path string, b []byte) ([]byte, error) {
	id := IDOf(path)
	var doc yaml.Node
	if id == "" || Version(id) == 1 || yaml.Unmarshal(b, &doc) != nil || len(doc.Content) == 0 {
		return b, nil // a file that does not parse is refused by its reader, naming the line
	}
	switch root := doc.Content[0]; {
	case IsResource(root):
		return b, inForm(path, id, Lookup(root, "apiVersion").Value)
	case root.Kind == yaml.MappingNode && len(root.Content) > 0:
		return b, inForm(path, id, "")
	}
	return b, nil
}

// inForm refuses the config.yaml at path, of the app id, whose apiVersion is got ("" for none) when that is not the app's own (APIVersion); it is the one place that compares them.
func inForm(path, id, got string) error {
	want := APIVersion(id)
	if got == want {
		return nil
	}
	found := "has no apiVersion line, so it is in the older form"
	if got != "" {
		found = "has apiVersion " + got
	}
	return problem.FailAt(problem.TypeRefused, "", filepath.Base(path), fmt.Sprintf("%s %s, but this app expects apiVersion %s. The file is left as it is; the app's upgrade moves it to the new form.", path, found, want))
}

// idForm is the form of a product ID.
var idForm = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// IDOf is the product ID of the app whose config.yaml path is: the name of its folder (home.ID of home.Folder), as an app's folders are named by its ID; "" when that is no product ID, such as a test's own folder.
func IDOf(path string) string {
	if id := home.ID(filepath.Base(filepath.Dir(path))); idForm.MatchString(id) {
		return id
	}
	return ""
}

// Form is b, a config.yaml about to be written at path, in the Resource form of path's app: a bare text, an empty one too, is wrapped (Wrap); b stays as it is when it already is a Resource, or when path names no app (IDOf).
func Form(path string, b []byte) ([]byte, error) {
	id := IDOf(path)
	if id == "" {
		return b, nil
	}
	if err := ofApp(path, b, id); err != nil {
		return nil, err
	}
	return Wrap(b, id)
}

// ofApp refuses b, the config.yaml at path, when it is a Resource of another form than the app id's: its apiVersion (inForm), kind or metadata.id.
func ofApp(path string, b []byte, id string) error {
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return nil
	}
	root := doc.Content[0]
	var got struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Metadata   struct {
			ID string `yaml:"id"`
		} `yaml:"metadata"`
	}
	if err := root.Decode(&got); err != nil {
		return err
	}
	if err := inForm(path, id, got.APIVersion); err != nil {
		return err
	}
	switch {
	case got.Kind != Kind:
		return fmt.Errorf("kind is %q, but a config is %s", got.Kind, Kind)
	case got.Metadata.ID != id:
		return fmt.Errorf("metadata.id is %q, but this app is %s", got.Metadata.ID, id)
	}
	return nil
}

// IsResource reports whether root, a file's top mapping, is the Resource form: it has apiVersion and spec.
func IsResource(root *yaml.Node) bool {
	return root != nil && root.Kind == yaml.MappingNode && Lookup(root, "apiVersion") != nil && hasKey(root, "spec")
}

// Keys is the mapping that holds the app's keys in root, a file's top mapping: spec in the Resource form, root itself in the bare one; nil for a Resource whose spec is empty or not a mapping, which holds no key.
func Keys(root *yaml.Node) *yaml.Node {
	if !IsResource(root) {
		return root
	}
	if spec := Lookup(root, "spec"); spec != nil && spec.Kind == yaml.MappingNode {
		return spec
	}
	return nil
}

// CheckSpec refuses root, a file's top mapping, when it is a Resource whose spec is neither a mapping nor empty (null or ""), naming its line: such a spec holds no key, and no write may drop what it holds.
func CheckSpec(root *yaml.Node) error {
	if !IsResource(root) {
		return nil
	}
	if spec := Lookup(root, "spec"); !emptySpec(spec) && spec.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: spec is not a map of keys", spec.Line)
	}
	return nil
}

// emptySpec reports whether spec, a Resource's spec, holds nothing: null or "".
func emptySpec(spec *yaml.Node) bool {
	return spec.Tag == "!!null" || spec.Kind == yaml.ScalarNode && spec.Value == ""
}

// Writable is Keys for a change to the node tree: a Resource whose spec is empty (null or "") gets a mapping there, which it gives back; any other spec that is not a mapping is refused (CheckSpec).
func Writable(root *yaml.Node) (*yaml.Node, error) {
	if err := CheckSpec(root); err != nil {
		return nil, err
	}
	if keys := Keys(root); keys != nil {
		if len(keys.Content) == 0 {
			keys.Style = 0 // spec: {} takes its first key in block style
		}
		return keys, nil
	}
	i := KeyAt(root, "spec")
	root.Content[i+1] = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	return root.Content[i+1], nil
}

// Map is the keys of m, a file decoded as a map: spec's in the Resource form, m's in the bare one.
func Map(m map[string]any) map[string]any {
	if _, ok := m["apiVersion"]; !ok {
		return m
	}
	spec, ok := m["spec"]
	if !ok {
		return m
	}
	keys, _ := spec.(map[string]any)
	if keys == nil {
		keys = map[string]any{}
	}
	return keys
}

// Decode decodes the keys of b, the config.yaml at path in either form (Read), into v; an empty file decodes nothing, and an error names path.
func Decode(path string, b []byte, v any) error {
	if _, err := Read(path, b); err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return nil
	}
	keys := Keys(doc.Content[0])
	if keys == nil {
		return nil
	}
	if err := keys.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Wrap is the bare config b in the Resource form of the app id: b's keys, with the comments yaml.v3 keeps on them, under spec, built from the node tree; a file already a Resource is given back as it is.
// The text it gives reads back as exactly b's keys, or it is refused: a file of more than one document, keys not at the top or written in {braces}, or anything that would not read back the same stays bare, and the error says why.
// Blank lines between keys and CRLF line ends are not kept. Every reader takes both forms and every write keeps the file's form; the config door and config apply move a bare text sent to them the same way before writing it.
func Wrap(b []byte, id string) ([]byte, error) {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	doc, err := one(b)
	if err != nil {
		return nil, err
	}
	if doc == nil && len(bytes.TrimSpace(b)) > 0 {
		return b, nil // comments and no key: yaml.v3 has no node to keep them on, so the file stays bare until a key is written
	}
	header := []*yaml.Node{
		Scalar("apiVersion"), Scalar(APIVersion(id)),
		Scalar("kind"), Scalar(Kind),
		Scalar("metadata"), {Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{Scalar("id"), Scalar(id)}},
		Scalar("spec"),
	}
	spec := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Style: yaml.FlowStyle}
	out := &yaml.Node{Kind: yaml.DocumentNode}
	if doc != nil {
		root := doc.Content[0]
		switch {
		case root.Kind != yaml.MappingNode:
			return nil, fmt.Errorf("expected keys at the top")
		case IsResource(root):
			return b, nil
		case root.Style&yaml.FlowStyle != 0:
			return nil, fmt.Errorf("the keys are written in {braces}")
		}
		if len(root.Content) > 0 {
			spec = root
		}
		out.HeadComment, out.FootComment = doc.HeadComment, doc.FootComment
		spec.HeadComment, spec.LineComment, spec.FootComment = "", "", ""
	}
	out.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map", Content: append(header, spec)}}
	text, err := encode.YAML(out)
	if err != nil {
		return nil, err
	}
	if err := same(b, text); err != nil {
		return nil, err
	}
	return text, nil
}

// one is b's one document, nil when b has none; a second document is refused, as a file of several is no config to wrap.
func one(b []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, errors.New("the file holds more than one YAML document, so it is left as it is; make it one")
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return &doc, nil
}

// same refuses text, a Resource Wrap made of bare, when its keys do not read back exactly as bare's.
func same(bare, text []byte) error {
	var before, after map[string]any
	if err := yaml.Unmarshal(bare, &before); err != nil {
		return err
	}
	if err := yaml.Unmarshal(text, &after); err != nil {
		return fmt.Errorf("the file would not read back in the Resource form (%v), so it is left as it is", err)
	}
	if before == nil {
		before = map[string]any{}
	}
	if !reflect.DeepEqual(before, Map(after)) {
		return errors.New("the keys would not read back the same in the Resource form, so the file is left as it is")
	}
	return nil
}

// Scalar is the string v as a node of a config written from its node tree.
func Scalar(v string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v} }

// KeysText is the keys of b, the config.yaml at path in either form (Read), as a bare text of their own, for a reader that decodes strictly; an empty file is empty, and an error names path.
// For a Resource whose spec is its last part, written in block style, each key stays on its own line number, so an error names the line of the file; any other is the keys written anew.
func KeysText(path string, b []byte) ([]byte, error) {
	if _, err := Read(path, b); err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return b, nil
	}
	top := doc.Content[0]
	keys := Keys(top)
	if keys == nil || len(keys.Content) == 0 {
		return nil, nil
	}
	if top.Content[len(top.Content)-2].Value != "spec" || keys.Style&yaml.FlowStyle != 0 {
		return yaml.Marshal(keys)
	}
	indent := keys.Content[0].Column - 1
	lines := strings.SplitAfter(string(b), "\n")
	first := keys.Content[0].Line - 1 // the first key's line, from 0
	var out strings.Builder
	for i, line := range lines {
		if i < first {
			out.WriteString("\n") // the header and spec's own line, kept as empty lines
			continue
		}
		cut := 0
		for cut < indent && cut < len(line) && line[cut] == ' ' {
			cut++
		}
		out.WriteString(line[cut:])
	}
	return []byte(out.String()), nil
}

// AppendKeys is cur, a config.yaml in either form, with add, bare keys, added after its keys: at the end of a bare file, or at the end of a Resource whose spec is its last part, two spaces in; ok is false when they cannot be added so.
func AppendKeys(cur, add []byte) (out []byte, ok bool) {
	var doc yaml.Node
	if yaml.Unmarshal(cur, &doc) != nil {
		return nil, false
	}
	merged := append(bytes.TrimRight(cur, "\n"), '\n', '\n')
	if len(doc.Content) == 0 || !IsResource(doc.Content[0]) {
		return append(merged, add...), true
	}
	top := doc.Content[0]
	keys := Keys(top)
	if top.Content[len(top.Content)-2].Value != "spec" || keys == nil || keys.Style&yaml.FlowStyle != 0 || len(keys.Content) == 0 {
		return nil, false
	}
	indent := strings.Repeat(" ", keys.Content[0].Column-1)
	for _, line := range strings.SplitAfter(string(add), "\n") {
		if strings.TrimSpace(line) != "" {
			merged = append(merged, indent...)
		}
		merged = append(merged, line...)
	}
	return merged, true
}

func hasKey(m *yaml.Node, key string) bool { return KeyAt(m, key) >= 0 }

// Parse is the config.yaml at path as b holds it, for a writer that changes its node tree: keys at the top, an empty file an empty map; a file not in its app's form is refused (Read).
func Parse(path string, b []byte) (*yaml.Node, error) {
	doc := &yaml.Node{}
	if err := yaml.Unmarshal(b, doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := Read(path, b); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		doc = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: expected keys at the top", path)
	}
	return doc, nil
}

// KeyAt is the index of key in mapping m, or -1.
func KeyAt(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// Lookup is the value of key in mapping m, or nil.
func Lookup(m *yaml.Node, key string) *yaml.Node {
	if i := KeyAt(m, key); i >= 0 {
		return m.Content[i+1]
	}
	return nil
}

// EditMap is the edit of the map key in config text old, for store.EditFile: change edits the map, made when missing and only when adds, and reports whether it changed anything.
// An unchanged edit returns old, and a map left empty is removed; notMap ends the refusal "key is not <notMap>" of a key that holds something else.
func EditMap(path string, old []byte, key string, adds bool, notMap string, change func(m *yaml.Node) bool) ([]byte, error) {
	start := old
	if len(bytes.TrimSpace(old)) == 0 && adds {
		var err error
		if start, err = Form(path, old); err != nil { // a new file is a Resource
			return nil, err
		}
	}
	doc, err := Parse(path, start)
	if err != nil {
		return nil, err
	}
	resource := IsResource(doc.Content[0])
	root, err := Writable(doc.Content[0])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	m := Lookup(root, key)
	switch {
	case m == nil && !adds:
		return old, nil
	case m == nil:
		m = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, Scalar(key), m)
	case m.Tag == "!!null":
		*m = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: m.HeadComment, LineComment: m.LineComment, FootComment: m.FootComment}
	case m.Kind != yaml.MappingNode:
		return nil, fmt.Errorf("%s: %s is not %s", path, key, notMap)
	}
	if !change(m) {
		return old, nil
	}
	if len(m.Content) == 0 {
		i := slices.Index(root.Content, m)
		root.Content = slices.Delete(root.Content, i-1, i+1)
	}
	if len(root.Content) == 0 && !resource {
		return []byte{}, nil
	}
	return encode.YAML(doc)
}

// PutEntry sets entry of mapping m to v, or removes it when v is nil, and reports whether m changed; a replaced value keeps its comments.
func PutEntry(m *yaml.Node, entry string, v *yaml.Node) bool {
	at := KeyAt(m, entry)
	switch {
	case v == nil && at < 0:
		return false
	case v == nil:
		m.Content = slices.Delete(m.Content, at, at+2)
	case at >= 0:
		was := m.Content[at+1]
		v.HeadComment, v.LineComment, v.FootComment = was.HeadComment, was.LineComment, was.FootComment
		m.Content[at+1] = v
	default:
		if len(m.Content) == 0 {
			m.Style = 0 // {} takes its first entry in block style
		}
		m.Content = append(m.Content, Scalar(entry), v)
	}
	return true
}
