// Package configcheck checks a text against its schema in contracts, or a test schema configdoc.Register took (configdoc.Validate), each problem at its line of the text as typed: the one check of a file kept by hand, which the schemas routes and commands and the config door's write both run.
package configcheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"go.naywee.com/contracts/v2"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
)

// Hidden is what the config door shows a secret value as; sent back in its place, the door gives it the value the file holds, so a scalar Hidden is good where a secret key's value is (Config.Secrets).
const Hidden = "<hidden>"

// Problem is one problem in a text: its line from 1 (0 when none is known), where in the data as a JSON pointer, and what is wrong.
type Problem struct {
	Line   int    `json:"line"`
	Path   string `json:"path"`
	Detail string `json:"detail"`
}

// Config is what a config.yaml is checked with beyond its schema, as the config door writes it.
type Config struct {
	// ID is the app's product ID: a bare text (keys at the top, not the Resource form) is checked as spec of the app's Resource (configdoc.Form), each failure in spec at its own key's line; "" checks the text as it is.
	ID string
	// Secrets are where the door's secret keys sit among the app's keys, such as [confirm token]: a scalar Hidden there is the value the file holds, so it is good, and nowhere else.
	Secrets [][]string
}

// Check is every problem of text against schema, a contracts path with an optional #<JSON pointer> fragment, in the order of their lines: a YAML syntax error is one problem at its line; else each failure at the line of the node it is about.
// With config, the text is a config.yaml: the first anchor, alias, merge key or key written twice is its one problem (Plain), as the door's write refuses it, and it is checked as config says.
// An empty text has no problems; an error is a schema configdoc.Validate cannot check against.
func Check(schema, text string, config *Config) ([]Problem, error) {
	out := []Problem{}
	root, bad := parse(text)
	if root == nil {
		return append(out, bad...), nil
	}
	if config != nil {
		if p := Plain(root); p != nil {
			return []Problem{*p}, nil
		}
	}
	v, bad := value(root)
	if bad != nil {
		return bad, nil
	}
	bare := config != nil && config.ID != "" && root.Kind == yaml.MappingNode && !configdoc.IsResource(root)
	if bare {
		v = map[string]any{"apiVersion": configdoc.APIVersion(config.ID), "kind": configdoc.Kind, "metadata": map[string]any{"id": config.ID}, "spec": v}
	}
	data, err := json.Marshal(v)
	if err != nil {
		return []Problem{{Line: nonJSON(root), Detail: "a value JSON cannot hold: " + err.Error()}}, nil
	}
	var invalid *contracts.Invalid
	if err := configdoc.Validate(schema, data); !errors.As(err, &invalid) {
		return out, err
	}
	seen := map[Problem]bool{}
	for _, f := range invalid.Failures {
		loc := tokens(f.Location)
		if bare {
			// The wrapping is the door's, so a failure outside spec is about the whole text.
			if len(loc) > 0 && loc[0] == "spec" {
				loc = loc[1:]
			} else {
				loc = nil
			}
		}
		n, line := lookup(root, loc)
		if n != nil && n.Kind == yaml.ScalarNode && n.Value == Hidden && config.secret(root, loc) {
			continue
		}
		p := Problem{Line: line, Path: pointer(loc), Detail: detailOf(f)}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b Problem) int {
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
}

// detailOf is f's reason for a person, decided by its keyword: a key unevaluatedProperties refuses has only "false schema" as its message.
func detailOf(f contracts.Failure) string {
	if f.Keyword == "unevaluatedProperties" {
		return "key not allowed here"
	}
	return f.Message
}

// secret reports whether loc, a place in the text whose top node is root, is where one of the door's secret keys sits; a bare text's loc is already among the app's keys.
func (c *Config) secret(root *yaml.Node, loc []string) bool {
	if c == nil {
		return false
	}
	if configdoc.IsResource(root) {
		if len(loc) == 0 || loc[0] != "spec" {
			return false
		}
		loc = loc[1:]
	}
	return slices.ContainsFunc(c.Secrets, func(s []string) bool { return slices.Equal(s, loc) })
}

// Plain is the first anchor, alias, merge key or key written twice in one section of n as a problem at its line, nil when there is none.
// A config takes none of them, as a value they share could carry a secret past the keys that hide it: the one rule the check and the config door's write both keep.
func Plain(n *yaml.Node) *Problem {
	switch {
	case n.Kind == yaml.AliasNode:
		return &Problem{Line: n.Line, Detail: fmt.Sprintf("an alias (*%s); a config takes no anchors or aliases, so write the value itself", n.Value)}
	case n.Anchor != "":
		return &Problem{Line: n.Line, Detail: fmt.Sprintf("an anchor (&%s); a config takes no anchors or aliases, so write the value itself", n.Anchor)}
	}
	seen := map[string]int{}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 {
			if c.Tag == "!!merge" {
				return &Problem{Line: c.Line, Detail: "a merge key (<<); a config takes none, so write the keys themselves"}
			}
			if first, twice := seen[c.Value]; twice {
				return &Problem{Line: c.Line, Detail: fmt.Sprintf("%s is written twice in its section (first on line %d); keep one", c.Value, first)}
			}
			seen[c.Value] = c.Line
		}
		if p := Plain(c); p != nil {
			return p
		}
	}
	return nil
}

// parse is the top node of text's one YAML document, nil with no problem for an empty text; a syntax error is a problem at its line, and so is a second document, as the config write refuses one.
func parse(text string) (*yaml.Node, []Problem) {
	dec := yaml.NewDecoder(strings.NewReader(text))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, yamlProblems(err)
	}
	var more yaml.Node
	if err := dec.Decode(&more); err == nil {
		return nil, []Problem{{Line: more.Line, Detail: "a second YAML document; the file holds one"}}
	} else if !errors.Is(err, io.EOF) {
		return nil, yamlProblems(err)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	return doc.Content[0], nil
}

// lookup is the node at loc under n and its line: the key's line for a mapping's value, so a value on the lines below still points at its key; nil and the nearest line found when loc goes further than the text.
func lookup(n *yaml.Node, loc []string) (*yaml.Node, int) {
	line := n.Line
	for _, seg := range loc {
		for n.Kind == yaml.AliasNode {
			n = n.Alias
		}
		var next *yaml.Node
		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == seg {
					next, line = n.Content[i+1], n.Content[i].Line
				}
			}
		case yaml.SequenceNode:
			if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(n.Content) {
				next = n.Content[i]
				line = next.Line
			}
		}
		if next == nil {
			return nil, line
		}
		n = next
	}
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n, line
}

// pointer is loc as a JSON pointer (RFC 6901).
func pointer(loc []string) string {
	var b strings.Builder
	for _, seg := range loc {
		b.WriteString("/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(seg))
	}
	return b.String()
}

// tokens are the reference tokens of p, a JSON pointer (RFC 6901).
func tokens(p string) []string {
	if p == "" {
		return nil
	}
	out := strings.Split(p[1:], "/")
	for i, t := range out {
		out[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(t)
	}
	return out
}

// yamlProblems are err, yaml.v3's, as problems: one for each error it lists, at the line its text names (it gives none typed), and that line cut from the detail.
func yamlProblems(err error) []Problem {
	msgs := []string{err.Error()}
	var te *yaml.TypeError
	if errors.As(err, &te) {
		msgs = te.Errors
	}
	out := []Problem{}
	for _, m := range msgs {
		line, detail := configdoc.CutLine(strings.TrimPrefix(m, "yaml: "))
		out = append(out, Problem{Line: line, Detail: detail})
	}
	return out
}

// value is n as the value the schema checks, decoded by yaml.v3's decoder, which refuses an alias holding itself, aliases expanding too far and a duplicate key, and merges <<; keys are their text, as JSON has them.
func value(n *yaml.Node) (any, []Problem) {
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, yamlProblems(err)
	}
	return stringKeys(v), nil
}

// stringKeys is v with every mapping's keys as their text, as JSON has them: yaml.v3 gives a mapping whose keys are not all strings as map[any]any.
func stringKeys(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = stringKeys(x)
		}
	case map[any]any:
		m := make(map[string]any, len(t))
		for k, x := range t {
			m[fmt.Sprint(k)] = stringKeys(x)
		}
		return m
	case []any:
		for i, x := range t {
			t[i] = stringKeys(x)
		}
	}
	return v
}

// nonJSON is the line of the first float under n JSON has no form for, .nan or an infinity, 0 when there is none; aliases are not followed, as each value is written once where its anchor is.
func nonJSON(n *yaml.Node) int {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!float" {
		var f float64
		if n.Decode(&f) == nil && (math.IsNaN(f) || math.IsInf(f, 0)) {
			return n.Line
		}
	}
	for _, c := range n.Content {
		if line := nonJSON(c); line != 0 {
			return line
		}
	}
	return 0
}
