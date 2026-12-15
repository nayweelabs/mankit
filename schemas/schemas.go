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
	"go.naywee.com/mankit/v5/settings"
)

// Files names each file an app keeps by hand, but its config.yaml, by the app's word for it, with the contracts path of its schema, such as mankit/v3/confirm-list.schema.json, optionally with a #<JSON pointer> to a $defs entry.
type Files map[string]string

// Config is the word of the app's config.yaml, whose schema is its config door's Schema (settings.Door), the one place an app names it.
const Config = "config"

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

// file is one file's answer and its check of a text: configcheck.Check against its schema, the config's through its door (settings.Door.Problems), so it is checked as the door writes it.
type file struct {
	answer Schema
	check  func(text string) ([]Problem, error)
}

// set is every file of an app by its word.
type set map[string]file

// load closes over every file's schema, the config's from door when it names one, refusing a word not of the feature-id form, the word Config in files, or a path contracts cannot close over, so a wrong one stops the app at start (G-CODE-8).
func load(door settings.Door, files Files) (set, error) {
	if _, ok := files[Config]; ok {
		return nil, fmt.Errorf("schemas: %q is the config's word, whose schema is the config door's Schema", Config)
	}
	out := set{}
	add := func(name, path string, check func(string) ([]Problem, error)) error {
		if len(name) > 32 || !word.MatchString(name) {
			return fmt.Errorf("schemas: %q is not a file word: lowercase words joined by a hyphen, starting with a letter, at most 32 characters", name)
		}
		root, all, err := contracts.Closure(path)
		if err != nil {
			return fmt.Errorf("schemas: file %s: %w", name, err)
		}
		out[name] = file{answer: Schema{File: name, Schema: root, Schemas: all}, check: check}
		return nil
	}
	for name, path := range files {
		if err := add(name, path, func(text string) ([]Problem, error) { return configcheck.Check(path, text, nil) }); err != nil {
			return nil, err
		}
	}
	if door.Schema != "" {
		if err := add(Config, door.Schema, door.Problems); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// find is the file named, or not_found naming the words there are, or saying there are none.
func (s set) find(name string) (file, error) {
	f, ok := s[name]
	if !ok {
		there := "no file has one"
		if len(s) > 0 {
			there = "the files are: " + strings.Join(slices.Sorted(maps.Keys(s)), ", ")
		}
		return file{}, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("no file %q has a schema here; %s", name, there))
	}
	return f, nil
}

// show is the FileSchema of the file named.
func (s set) show(name string) (Schema, error) {
	f, err := s.find(name)
	return f.answer, err
}

// check is the FileCheck of text as the file named.
func (s set) check(name, text string) (Check, error) {
	f, err := s.find(name)
	if err != nil {
		return Check{}, err
	}
	found, err := f.check(text)
	if found == nil {
		found = []Problem{}
	}
	return Check{File: name, Problems: found}, err
}
