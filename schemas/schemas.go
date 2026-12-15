// Package schemas gives the files an app keeps by hand their schemas, and checks a text against one, at both doors through the same functions:
// GET /api/schemas/{file} and `<app> schema show <file>` answer FileSchema; POST /api/schemas/{file}/check and `<app> schema check <file>` answer FileCheck (contracts mankit/v4).
package schemas

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/internal/configcheck"
	"go.naywee.com/mankit/v5/problem"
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
type Problem = configcheck.Problem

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

// check is the FileCheck of text as the file named (configcheck.Check).
func (s set) check(name, text string) (Check, error) {
	f, err := s.find(name)
	if err != nil {
		return Check{}, err
	}
	found, err := configcheck.Check(f.path, "", text)
	return Check{File: name, Problems: found}, err
}
