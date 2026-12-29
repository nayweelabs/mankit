// Package configwrite changes keys of an app's config.yaml in place, in either form of the file (configdoc), keeping every other byte, and writes a changed config in full by the app's own schema (G-CODE-9 bullet 3, D480): settings and ask both write through it, so a set writes the same whatever package makes it.
package configwrite

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/themenames"
)

// errByHand is the end of every refusal to patch a value in place.
const errByHand = "change it in the file by hand"

// bom is the UTF-8 byte order mark, kept but left out of the column math.
var bom = []byte("\xef\xbb\xbf")

// Patch is b with key set to value ("" removes its line), among the keys of either form of the file (spec's in the Resource form); every other byte stays. bare writes value as it is, a whole number such as 90 (Key.Number).
func Patch(b []byte, key, value string, bare bool) ([]byte, error) {
	if bytes.HasPrefix(b, bom) {
		out, err := Patch(b[len(bom):], key, value, bare)
		if err != nil {
			return nil, err
		}
		return join(bom, out), nil
	}
	top, err := topMapping(b)
	if err != nil {
		return nil, err
	}
	root := configdoc.Keys(top)
	if Nested(root, key) {
		return nil, fmt.Errorf("%s is written nested; %s", key, errByHand) // a flat key beside it would write it twice
	}
	if configdoc.IsResource(top) && (root == nil || len(root.Content) == 0) {
		if value == "" {
			return b, nil
		}
		return fillSpec(b, top, key, valueText(value, 0, bare))
	}
	var k, v *yaml.Node
	for i := 0; root != nil && i+1 < len(root.Content); i += 2 {
		if c := root.Content[i]; c.Kind == yaml.ScalarNode && c.Value == key {
			if k != nil {
				return nil, fmt.Errorf("%s is in the file twice; %s", key, errByHand)
			}
			k, v = c, root.Content[i+1]
		}
	}
	flow := root != nil && root.Style&yaml.FlowStyle != 0
	if k == nil {
		switch {
		case value == "":
			return b, nil
		case flow:
			return nil, fmt.Errorf("the keys are written in {braces}; %s", errByHand)
		}
		if configdoc.IsResource(top) {
			if last := top.Content[len(top.Content)-2]; last.Value != "spec" {
				return nil, fmt.Errorf("spec is not the last part of the file, so %s cannot be added at its end; %s", key, errByHand)
			}
			return appendKey(b, strings.Repeat(" ", root.Content[0].Column-1)+key, valueText(value, 0, bare)), nil
		}
		return appendKey(b, key, valueText(value, 0, bare)), nil
	}
	switch {
	case v.Kind == yaml.AliasNode || k.Anchor != "" || v.Anchor != "":
		return nil, fmt.Errorf("%s has an anchor or alias; %s", key, errByHand)
	case v.Kind != yaml.ScalarNode:
		return nil, fmt.Errorf("%s is not a single value; %s", key, errByHand)
	case v.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) != 0:
		return nil, fmt.Errorf("%s is a block or tagged value; %s", key, errByHand)
	}
	start, end, next := LineBounds(b, k.Line)
	from, to, err := ValueSpan(b[start:end], k, v)
	if err != nil {
		return nil, err
	}
	if value == "" {
		if flow || othersOnLine(root, k) {
			return nil, fmt.Errorf("%s shares its line with other keys; %s", key, errByHand)
		}
		return join(b[:start], b[next:]), nil
	}
	style := v.Style
	if flow && strings.ContainsAny(value, ",[]{}") {
		style = yaml.SingleQuotedStyle // a bare comma or bracket would end the value
	}
	text := []byte(valueText(value, style, bare))
	if from == to {
		text = append([]byte(" "), text...) // after the colon of an empty value
	}
	return join(b[:start+from], text, b[start+to:]), nil
}

// fillSpec is b, a Resource whose spec is empty (spec: {} or spec:), with spec holding key: text alone, two spaces in, text the value as written (valueText).
func fillSpec(b []byte, top *yaml.Node, key, text string) ([]byte, error) {
	var spec *yaml.Node
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == "spec" {
			spec = top.Content[i]
		}
	}
	start, end, _ := LineBounds(b, spec.Line)
	nl := "\n"
	if end < len(b) && b[end] == '\r' {
		nl = "\r\n"
	}
	return join(b[:start], []byte("spec:"+nl+"  "+key+": "+text), b[end:]), nil
}

// othersOnLine reports whether a key or value other than k's pair starts on k's line.
func othersOnLine(root, k *yaml.Node) bool {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i] != k && (root.Content[i].Line == k.Line || root.Content[i+1].Line == k.Line) {
			return true
		}
	}
	return false
}

// topMapping is the top-level mapping of b, nil when b has no keys; more than one document is refused.
func topMapping(b []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("the file has more than one YAML document; %s", errByHand)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	if doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("expected keys at the top")
	}
	return doc.Content[0], nil
}

// appendKey adds "key: text" as the last line in the file's line ending, keeping a missing final newline missing.
func appendKey(b []byte, key, text string) []byte {
	line, nl := key+": "+text, "\n"
	if i := bytes.IndexByte(b, '\n'); i > 0 && b[i-1] == '\r' {
		nl = "\r\n"
	}
	switch {
	case len(b) == 0:
		return []byte(line + nl)
	case b[len(b)-1] == '\n':
		return join(b, []byte(line+nl))
	}
	return join(b, []byte(nl+line))
}

// LineBounds is where line n (from 1) starts, ends before its line break, and where the next one starts.
func LineBounds(b []byte, n int) (start, end, next int) {
	for i := 1; i < n; i++ {
		start += bytes.IndexByte(b[start:], '\n') + 1
	}
	next = len(b)
	if i := bytes.IndexByte(b[start:], '\n'); i >= 0 {
		next = start + i + 1
	}
	end = next
	if end > start && b[end-1] == '\n' {
		end--
	}
	if end > start && b[end-1] == '\r' {
		end--
	}
	return start, end, next
}

// ValueSpan is where v's text sits on k's line; an empty value is the point after the colon.
func ValueSpan(line []byte, k, v *yaml.Node) (from, to int, err error) {
	refuse := fmt.Errorf("%s does not sit on one line; %s", k.Value, errByHand)
	if v.Tag == "!!null" && v.Value == "" {
		ks := column(line, k.Column)
		ke := scalarEnd(line, ks, k)
		if ke < 0 || source(line[ks:ke], k.Style) != k.Value {
			return 0, 0, refuse
		}
		colon := ke + len(line[ke:]) - len(bytes.TrimLeft(line[ke:], " \t"))
		if colon >= len(line) || line[colon] != ':' {
			return 0, 0, refuse
		}
		return colon + 1, colon + 1, nil
	}
	if v.Line != k.Line {
		return 0, 0, refuse
	}
	from = column(line, v.Column)
	to = scalarEnd(line, from, v)
	if to < 0 || source(line[from:to], v.Style) != v.Value {
		return 0, 0, refuse
	}
	return from, to, nil
}

// column is the byte offset of a 1-based character column of line.
func column(line []byte, col int) int {
	i := 0
	for c := 1; c < col && i < len(line); c++ {
		_, size := utf8.DecodeRune(line[i:])
		i += size
	}
	return i
}

// scalarEnd is where the scalar n starting at line[start] ends, -1 when not on this line.
func scalarEnd(line []byte, start int, n *yaml.Node) int {
	switch {
	case n.Style&yaml.DoubleQuotedStyle != 0:
		for i := start + 1; i < len(line); i++ {
			switch line[i] {
			case '\\':
				i++
			case '"':
				return i + 1
			}
		}
		return -1
	case n.Style&yaml.SingleQuotedStyle != 0:
		for i := start + 1; i < len(line); i++ {
			if line[i] != '\'' {
				continue
			}
			if i+1 < len(line) && line[i+1] == '\'' {
				i++
				continue
			}
			return i + 1
		}
		return -1
	}
	if start+len(n.Value) <= len(line) && string(line[start:start+len(n.Value)]) == n.Value {
		return start + len(n.Value)
	}
	return -1
}

// source is the value a scalar's text stands for.
func source(text []byte, style yaml.Style) string {
	if style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) == 0 {
		return string(text)
	}
	var s string
	if err := yaml.Unmarshal(text, &s); err != nil {
		return "\x00" // never a value
	}
	return s
}

// valueText is value as the file holds it: a whole number as it is when bare (Key.Number) and value is all digits, else as quote writes it in style.
func valueText(value string, style yaml.Style, bare bool) string {
	if bare && value != "" && strings.Trim(value, "0123456789") == "" {
		return value
	}
	return Quote(value, style)
}

// Quote writes value in style when it can, else plain when that reads back as the same string, else single-quoted.
func Quote(value string, style yaml.Style) string {
	switch {
	case style&yaml.DoubleQuotedStyle != 0:
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
	case style&yaml.SingleQuotedStyle == 0 && plain(value):
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// plain reports whether value written bare reads back as the same string.
func plain(value string) bool {
	var m map[string]yaml.Node
	if err := yaml.Unmarshal([]byte("k: "+value+"\n"), &m); err != nil || len(m) != 1 {
		return false
	}
	n := m["k"]
	return n.Kind == yaml.ScalarNode && n.Tag == "!!str" && n.Style == 0 && n.Value == value
}

// Verify parses old and out the way the apps do: key reads back as value and every other key is unchanged.
func Verify(old, out []byte, key, value string) error {
	var before, m map[string]any
	if err := yaml.Unmarshal(old, &before); err != nil {
		return err
	}
	if err := yaml.Unmarshal(out, &m); err != nil {
		return fmt.Errorf("the change would break the file (%v); %s", err, errByHand)
	}
	before, m = configdoc.Map(before), configdoc.Map(m)
	delete(before, key)
	after := maps.Clone(m)
	delete(after, key)
	if !reflect.DeepEqual(before, after) && len(before)+len(after) > 0 {
		return fmt.Errorf("the change would alter other keys; %s", errByHand)
	}
	// The colour keys as theme reads them, so a change that would break them is refused.
	var c themenames.Colours
	if err := configdoc.Decode(out, &c); err != nil {
		return fmt.Errorf("the change would break the colours (%v); %s", err, errByHand)
	}
	got, ok := m[key]
	// A whole number reads back as one, which is the value written bare.
	if n, whole := got.(int); whole {
		got = strconv.Itoa(n)
	}
	if value == "" && ok || value != "" && got != value {
		return fmt.Errorf("%s would not read back as %q; %s", key, value, errByHand)
	}
	return nil
}

// Full is out, the config edit made of old at path, written in full (G-CODE-9 bullet 3, D480): each key of spec root, the app's own app-config schema, gives a value and out leaves out added at its end, as the shared reader gives them (configdoc.Full), save a key the edit took out of old or holds in the nested form (queue: {wait: 30s}), so a key is never written twice.
// root "" names no schema of the app's: only the edit is written, as mankit/v7 app-config is the part every app shares and each app closes spec with its own keys, so without the app's schema no key is known to be one it takes (designer refuses theme).
// A text that is no config is given back as it is, for the writer's own check to refuse. So is a config that cannot hold a key added at its end, its keys in {braces} or its spec not its last part, or one that cannot take a default as written, such as after a "..." end or in an indented top mapping: only the edit is written, and the defaults come with the next write that can hold them (D480).
func Full(root, path string, old, out []byte) ([]byte, error) {
	var doc, was yaml.Node
	if root == "" || yaml.Unmarshal(out, &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode || !holds(doc.Content[0]) {
		return out, nil
	}
	var before *yaml.Node // old's keys
	if yaml.Unmarshal(old, &was) == nil && len(was.Content) > 0 && was.Content[0].Kind == yaml.MappingNode {
		before = configdoc.Keys(was.Content[0])
	}
	fields, err := configdoc.Full(root, configdoc.IDOf(path), &doc)
	if err != nil {
		return nil, err
	}
	edited, keys := out, configdoc.Keys(doc.Content[0])
	for _, f := range fields {
		if Nested(keys, f.Key) {
			continue // held in the other form, so it is never written twice
		}
		if before != nil {
			// A flat lookup is enough: configdoc.Full gives only top-level spec keys.
			if v := configdoc.Lookup(before, f.Key); v != nil && !(v.Kind == yaml.ScalarNode && (v.Tag == "!!null" || v.Value == "")) {
				continue // taken out by the edit
			}
		}
		next, err := Patch(out, f.Key, f.Value, f.Number)
		if err == nil {
			err = Verify(out, next, f.Key, f.Value)
		}
		if err != nil {
			return edited, nil // a default the file cannot take as written, such as after a "..." end or in an indented top mapping: the edit alone, as when it cannot hold one (D480)
		}
		out = next
	}
	return out, nil
}

// Nested reports whether keys, a config's keys, hold key, dots and all, in the nested form, split at any of its dots, such as queue: {wait: 30s} for queue.wait or notify.toast: {place: center} and notify: {toast.place: center} for notify.toast.place: the same key in another form, which a full write does not add again and a patch does not change.
func Nested(keys *yaml.Node, key string) bool {
	return heldAt(keys, strings.Split(key, "."), false) != nil
}

// At is the value keys, a config's keys, hold for key, dots and all, in any form: flat (queue.wait: 30s), nested (queue: {wait: 30s}) or mixed; nil when they hold none.
func At(keys *yaml.Node, key string) *yaml.Node {
	return heldAt(keys, strings.Split(key, "."), true)
}

// heldAt is the value keys hold for the key of parts, its first parts joined as one key and the rest under it, split again the same way, or nil; the whole key at the top, the flat form, counts only when flat is set, as a full write finds that form itself.
func heldAt(keys *yaml.Node, parts []string, flat bool) *yaml.Node {
	if keys == nil || keys.Kind != yaml.MappingNode {
		return nil
	}
	for i := 1; i <= len(parts); i++ {
		v := configdoc.Lookup(keys, strings.Join(parts[:i], "."))
		switch {
		case v == nil:
		case i == len(parts):
			if flat {
				return v
			}
		default:
			if n := heldAt(v, parts[i:], true); n != nil {
				return n
			}
		}
	}
	return nil
}

// holds reports whether a key can be added at the end of the config whose top mapping is top, as Patch adds one: not when its keys are in {braces}, nor in a Resource whose spec is not its last part.
func holds(top *yaml.Node) bool {
	keys := configdoc.Keys(top)
	if configdoc.IsResource(top) {
		if top.Content[len(top.Content)-2].Value != "spec" {
			return false
		}
		return keys == nil || len(keys.Content) == 0 || keys.Style&yaml.FlowStyle == 0 // an empty spec is filled in place
	}
	return keys.Style&yaml.FlowStyle == 0
}

// join joins parts into a new slice.
func join(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}
