// Package schemas gives the files an app keeps by hand their schemas, and checks a text against one, at both doors through the same functions:
// GET /api/schemas/{file} and `<app> schema show <file>` answer FileSchema; POST /api/schemas/{file}/check and `<app> schema check <file>` answer FileCheck (contracts mankit/v4).
package schemas

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.naywee.com/contracts/v2"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// Files names each file an app keeps by hand, by the app's word for it, with the contracts path of its schema, such as mankit/v3/app-config.schema.json, optionally with a #<JSON pointer> to a $defs entry.
type Files map[string]string

// SchemaKind and CheckKind are the kinds of the answers, contracts mankit/v4 file-schema and file-check.
const (
	SchemaKind = "FileSchema"
	CheckKind  = "FileCheck"
)

// Schema is the FileSchema answer: the file's word, its schema's $id (with the fragment), and every schema it reaches by $ref, keyed by $id.
type Schema struct {
	File    string                     `json:"file"`
	Schema  string                     `json:"schema"`
	Schemas map[string]json.RawMessage `json:"schemas"`
}

// Check is the FileCheck answer: the file's word and every problem in the text checked, in the order of their lines.
type Check struct {
	File     string    `json:"file"`
	Problems []Problem `json:"problems"`
}

// Problem is one problem in a text: its line from 1 (0 when none is known), where in the data as a JSON pointer, and what is wrong.
type Problem struct {
	Line   int    `json:"line"`
	Path   string `json:"path"`
	Detail string `json:"detail"`
}

// word is the form of a file's word, the same as a feature id (G-STACK-17).
var word = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// file is one file's answer and its schema's contracts path, which contracts.Validate checks a text against.
type file struct {
	answer Schema
	path   string
}

// set is every file of an app by its word.
type set map[string]file

// load closes over every file's schema, refusing a word not of the feature-id form or a path contracts cannot close over, so a wrong one stops the app at start (G-CODE-8).
func load(files Files) (set, error) {
	out := set{}
	for name, path := range files {
		if len(name) > 32 || !word.MatchString(name) {
			return nil, fmt.Errorf("schemas: %q is not a file word: lowercase words joined by a hyphen, starting with a letter, at most 32 characters", name)
		}
		root, all, err := contracts.Closure(path)
		if err != nil {
			return nil, fmt.Errorf("schemas: file %s: %w", name, err)
		}
		out[name] = file{answer: Schema{File: name, Schema: root, Schemas: all}, path: path}
	}
	return out, nil
}

// find is the file named, or not_found naming the words there are.
func (s set) find(name string) (file, error) {
	f, ok := s[name]
	if !ok {
		words := slices.Sorted(maps.Keys(s))
		return file{}, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("no file %q has a schema here; the files are: %s", name, strings.Join(words, ", ")))
	}
	return f, nil
}

// show is the FileSchema of the file named.
func (s set) show(name string) (Schema, error) {
	f, err := s.find(name)
	return f.answer, err
}

// check is the FileCheck of text as the file named: a YAML syntax error is one problem at its line; else every schema error at the line of the node it is about.
// An empty text has no problems, and a scalar settings.Hidden is good anywhere, as the config door gives the value it hides back.
func (s set) check(name, text string) (Check, error) {
	f, err := s.find(name)
	if err != nil {
		return Check{}, err
	}
	out := Check{File: name, Problems: []Problem{}}
	root, bad := parse(text)
	if root == nil {
		out.Problems = append(out.Problems, bad...)
		return out, nil
	}
	data, bad := value(root)
	if bad != nil {
		out.Problems = bad
		return out, nil
	}
	var invalid *contracts.Invalid
	if err := contracts.Validate(f.path, data); !errors.As(err, &invalid) {
		return out, err
	}
	seen := map[Problem]bool{}
	for _, p := range problems(invalid.Failures, root) {
		if !seen[p] {
			seen[p] = true
			out.Problems = append(out.Problems, p)
		}
	}
	slices.SortStableFunc(out.Problems, func(a, b Problem) int {
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out, nil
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

// problems are the failures, each at its node's line; one about a Hidden scalar is none.
func problems(failures []contracts.Failure, root *yaml.Node) []Problem {
	var out []Problem
	for _, f := range failures {
		loc := tokens(f.Location)
		n, line := lookup(root, loc)
		if n != nil && n.Kind == yaml.ScalarNode && n.Value == settings.Hidden {
			continue
		}
		out = append(out, Problem{Line: line, Path: f.Location, Detail: f.Message})
	}
	return out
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

// value is n as the JSON document the schema checks, decoded by yaml.v3's decoder, which refuses an alias holding itself, aliases expanding too far and a duplicate key, and merges <<.
// Keys are their text; a value JSON has no form for, such as .nan, is a problem at its line.
func value(n *yaml.Node) ([]byte, []Problem) {
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, yamlProblems(err)
	}
	raw, err := json.Marshal(stringKeys(v))
	if err != nil {
		return nil, []Problem{{Line: nonJSON(n), Detail: "a value JSON cannot hold: " + err.Error()}}
	}
	return raw, nil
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
