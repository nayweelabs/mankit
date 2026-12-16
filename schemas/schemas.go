// Package schemas answers the schemas of an app: what each command prints, from the app, and the rules of each document it reads by hand, named as the document names itself, by apiVersion and kind; and it checks a text against the schema of the document its header names.
// Both doors go through the same functions: GET /api/schemas and `<app> schema show` answer DocumentSchema or CommandSchema; POST /api/schemas/check and `<app> schema check` answer DocumentCheck (contracts mankit/v4).
package schemas

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"go.naywee.com/contracts/v2"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configcheck"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// Document names a document as its header does: its apiVersion, such as naywee/atlas/note/v2, and its kind, such as Note.
type Document struct {
	APIVersion string
	Kind       string
}

// String is the document as a person and --kind write it, <apiVersion>:<kind>.
func (d Document) String() string { return d.APIVersion + ":" + d.Kind }

// File is the schema of one document: the contracts path of its schema, such as mankit/v3/app-config.schema.json, optionally with a #<JSON pointer> to a $defs entry, and whether its version is the one this release writes of its kind.
type File struct {
	Schema  string
	Default bool
}

// Files is every document an app reads by hand but its config.yaml, whose schema is its config door's (settings.Door); of each kind exactly one is Default, as the app names the version it writes.
type Files map[Document]File

// Commands is the app's answer to what a command prints with -o json: the JSON Schema of the command named as typed, such as "design move", or false for a command it does not have; the app owns what its commands print, so mankit only asks it.
type Commands func(command string) (map[string]any, bool)

// The kinds of the answers: contracts mankit/v4 document-schema and document-check, and a command's schema, whose data is that JSON Schema itself.
const (
	SchemaKind  = "DocumentSchema"
	CheckKind   = "DocumentCheck"
	CommandKind = "CommandSchema"
)

// The reasons of a refused question, decided by code (G-STACK-15).
const (
	// ReasonWrongArgs is a show given both a command and a kind, or neither.
	ReasonWrongArgs = "wrong_args"
	// ReasonNoHeader is a check of a text whose header names no kind, asked without a kind.
	ReasonNoHeader = "no_header"
	// ReasonHeaderMismatch is a check of a text whose header names another document than the kind asked.
	ReasonHeaderMismatch = "header_mismatch"
)

// Schema is the DocumentSchema answer: the document, its schema's $id (with the fragment), and every schema it reaches by $ref, keyed by $id.
type Schema struct {
	APIVersion string                     `json:"apiVersion"`
	Kind       string                     `json:"kind"`
	Schema     string                     `json:"schema"`
	Schemas    map[string]json.RawMessage `json:"schemas"`
}

// Check is the DocumentCheck answer: the document the text was checked as and every problem in it, in the order of their lines.
type Check struct {
	APIVersion string    `json:"apiVersion"`
	Kind       string    `json:"kind"`
	Problems   []Problem `json:"problems"`
}

// Problem is one problem in a text: its line from 1 (0 when none is known), where in the data as a JSON pointer, and what is wrong.
type Problem = configcheck.Problem

// The forms of a document's apiVersion and kind, as contracts writes them.
var (
	apiVersionForm = regexp.MustCompile(`^[a-z][a-z0-9-]*(/[a-z][a-z0-9-]*)*/v[0-9]+$`)
	kindForm       = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
)

// file is one document's answer and its check of a text: configcheck.Check against its schema, the config's through its door (settings.Door.Problems), so it is checked as the door writes it.
type file struct {
	answer Schema
	check  func(text string) ([]Problem, error)
}

// set is every document of an app, the version of each kind it writes, and its commands' schemas.
type set struct {
	docs     map[Document]file
	defaults map[string]string
	commands Commands
}

// load closes over every document's schema, the config's from door when it names one as naywee/<id>/config/v1 Config, refusing a document not in contracts' form, the kind Config in files, a kind without exactly one Default, or a path contracts cannot close over, so a wrong one stops the app at start (G-CODE-8).
func load(id string, door settings.Door, files Files, commands Commands) (set, error) {
	s := set{docs: map[Document]file{}, defaults: map[string]string{}, commands: commands}
	add := func(d Document, f File, check func(string) ([]Problem, error)) error {
		if !apiVersionForm.MatchString(d.APIVersion) || !kindForm.MatchString(d.Kind) {
			return fmt.Errorf("schemas: %q is not a document: <org>/<app>/<family>/v<n>:<Kind>", d.String())
		}
		root, all, err := contracts.Closure(f.Schema)
		if err != nil {
			return fmt.Errorf("schemas: document %s: %w", d, err)
		}
		if f.Default {
			if other, ok := s.defaults[d.Kind]; ok {
				return fmt.Errorf("schemas: kind %s has two default versions, %s and %s", d.Kind, other, d.APIVersion)
			}
			s.defaults[d.Kind] = d.APIVersion
		}
		s.docs[d] = file{answer: Schema{APIVersion: d.APIVersion, Kind: d.Kind, Schema: root, Schemas: all}, check: check}
		return nil
	}
	for d, f := range files {
		if d.Kind == configdoc.Kind {
			return set{}, fmt.Errorf("schemas: %s is the config's kind, whose schema is the config door's Schema", configdoc.Kind)
		}
		if err := add(d, f, func(text string) ([]Problem, error) { return configcheck.Check(f.Schema, text, nil) }); err != nil {
			return set{}, err
		}
	}
	if door.Schema != "" {
		if err := add(Document{configdoc.APIVersion(id), configdoc.Kind}, File{Schema: door.Schema, Default: true}, door.Problems); err != nil {
			return set{}, err
		}
	}
	for d := range s.docs {
		if _, ok := s.defaults[d.Kind]; !ok {
			return set{}, fmt.Errorf("schemas: kind %s has no default version; mark Default the one this release writes", d.Kind)
		}
	}
	return s, nil
}

// find is the document asked, [<apiVersion>:]<kind> split at the last ':', a kind alone its default version; or not_found listing the documents there are.
func (s set) find(asked string) (Document, file, error) {
	d := Document{Kind: asked}
	if i := strings.LastIndex(asked, ":"); i >= 0 {
		d = Document{APIVersion: asked[:i], Kind: asked[i+1:]}
	} else {
		d.APIVersion = s.defaults[asked]
	}
	if f, ok := s.docs[d]; ok {
		return d, f, nil
	}
	there := "no document has one here"
	if len(s.docs) > 0 {
		known := make([]string, 0, len(s.docs))
		for k := range maps.Keys(s.docs) {
			known = append(known, k.String())
		}
		slices.Sort(known)
		there = "known: " + strings.Join(known, ", ")
	}
	in := ""
	if d.APIVersion != "" {
		in = " in " + d.APIVersion
	}
	return Document{}, file{}, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("no schema for %s%s; %s", d.Kind, in, there))
}

// show is the CommandSchema of command or the DocumentSchema of kind, exactly one of them asked, with the kind of the answer.
func (s set) show(command, kind string) (string, any, error) {
	switch {
	case command != "" && kind != "":
		return "", nil, problem.Fail(problem.TypeRefused, ReasonWrongArgs, "give a command or a kind, not both")
	case command == "" && kind == "":
		return "", nil, problem.Fail(problem.TypeRefused, ReasonWrongArgs, "give a command or a kind")
	case command != "":
		if s.commands == nil {
			return "", nil, problem.Fail(problem.TypeNotFound, "", "this app gives no command's schema")
		}
		schema, ok := s.commands(command)
		if !ok {
			return "", nil, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("no command %q has a schema here", command))
		}
		return CommandKind, schema, nil
	}
	_, f, err := s.find(kind)
	return SchemaKind, f.answer, err
}

// check is the DocumentCheck of text as the document its header names; kind, when asked, names it for a text without a header, and must agree with a header that says it.
func (s set) check(text, kind string) (Check, error) {
	h := header(text)
	if h.Kind == "" && kind == "" {
		return Check{}, problem.Fail(problem.TypeRefused, ReasonNoHeader, "the text names no kind in its header; give the kind, [<apiVersion>:]<kind>")
	}
	if h.Kind == "" {
		h.APIVersion = ""
	}
	asked := kind
	if kind != "" && h.Kind != "" {
		// The kind asked must agree with the header on what both name: the kind, and the apiVersion when both name one.
		a, _, err := s.find(kind)
		if err != nil {
			return Check{}, err
		}
		if a.Kind != h.Kind || strings.Contains(kind, ":") && h.APIVersion != "" && a.APIVersion != h.APIVersion {
			said := h.Kind
			if h.APIVersion != "" {
				said = h.String()
			}
			return Check{}, problem.Fail(problem.TypeRefused, ReasonHeaderMismatch, fmt.Sprintf("the text says %s, the kind asked is %s", said, kind))
		}
	}
	switch {
	case h.APIVersion != "":
		asked = h.String()
	case kind == "":
		asked = h.Kind
	}
	d, f, err := s.find(asked)
	if err != nil {
		return Check{}, err
	}
	found, err := f.check(text)
	if found == nil {
		found = []Problem{}
	}
	return Check{APIVersion: d.APIVersion, Kind: d.Kind, Problems: found}, err
}

// headerLine is a top-level apiVersion or kind of a text that is not YAML, such as one being typed, so it is still checked as its document and its error shown at its line.
var headerLine = regexp.MustCompile(`(?m)^(apiVersion|kind):[ \t]*["']?([^"'\s#]+)["']?[ \t]*(#.*)?$`)

// header is the apiVersion and kind a text's first document names at its top, each empty when it names none.
func header(text string) Document {
	var d Document
	set := func(key, value string) {
		switch key {
		case "apiVersion":
			d.APIVersion = value
		case "kind":
			d.Kind = value
		}
	}
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(text), &n); err != nil {
		for _, m := range headerLine.FindAllStringSubmatch(text, -1) {
			set(m[1], m[2])
		}
		return d
	}
	if len(n.Content) == 0 || n.Content[0].Kind != yaml.MappingNode {
		return d
	}
	top := n.Content[0].Content
	for i := 0; i+1 < len(top); i += 2 {
		if top[i+1].Kind == yaml.ScalarNode {
			set(top[i].Value, top[i+1].Value)
		}
	}
	return d
}
