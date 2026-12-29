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
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// Document names a document as its header does: its apiVersion, such as naywee/atlas/note/v2, and its kind, such as Note.
type Document struct {
	APIVersion string
	Kind       string
}

// String is the document as a person and --kind write it, <apiVersion>:<kind>.
func (d Document) String() string { return d.APIVersion + ":" + d.Kind }

// Entry is the schema of one document: the contracts path of its schema, such as mankit/v3/app-config.schema.json, optionally with a #<JSON pointer> to a $defs entry, and whether its version is the one this release writes of its kind.
type Entry struct {
	Schema  string
	Default bool
}

// Documents is every document an app reads by hand but its config.yaml, whose schema is its config door's (settings.Door); of each kind exactly one is Default, as the app names the version it writes.
type Documents map[Document]Entry

// Commands is the app's answer to what a command prints with -o json: the JSON Schema of the command named as typed, such as "design move", or false for a command it does not have; the app owns what its commands print, so mankit only asks it.
type Commands func(command string) (map[string]any, bool)

// The kinds of the answers: contracts mankit/v4 document-schema and document-check, and a command's schema, whose data is that JSON Schema itself.
const (
	DocumentSchemaKind = "DocumentSchema"
	DocumentCheckKind  = "DocumentCheck"
	CommandSchemaKind  = "CommandSchema"
)

// The reasons of a refused question, decided by code (G-STACK-15).
const (
	// ReasonWrongArgs is a show given both a command and a kind, or neither; the word is serve's, which also refuses a check tool given both a text and its file.
	ReasonWrongArgs = serve.ReasonWrongArgs
	// ReasonEmpty is a check of an empty text, such as a tool call that gave none, which is never "no problems".
	ReasonEmpty = "empty"
	// ReasonNoHeader is a check of a text whose header names no kind, asked without a kind.
	ReasonNoHeader = "no_header"
	// ReasonHeaderMismatch is a check of a text whose header names another document than the kind asked.
	ReasonHeaderMismatch = "header_mismatch"
)

// Schema is the DocumentSchema answer: the document, its schema's $id (with the fragment), and every schema it reaches by $ref, keyed by $id.
type Schema struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	// Deprecated: a document is named by APIVersion and Kind; File is never set.
	File    string                     `json:"file,omitempty"`
	Schema  string                     `json:"schema"`
	Schemas map[string]json.RawMessage `json:"schemas"`
}

// Check is the DocumentCheck answer: the document the text was checked as and every problem in it, in the order of their lines.
type Check struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	// Deprecated: a document is named by APIVersion and Kind; File is never set.
	File     string    `json:"file,omitempty"`
	Problems []Problem `json:"problems"`
}

// Problem is one problem in a text: its line from 1 (0 when none is known), where in the data as a JSON pointer, and what is wrong.
type Problem = configcheck.Problem

// Files names each file an app keeps by hand by a word, with the contracts path of its schema.
//
// Deprecated: use Documents, which names each by apiVersion and kind; a word w is taken as the document naywee/w/v1 of the kind w in CamelCase.
type Files map[string]string

// Config is the word files could not use, the config's.
//
// Deprecated: the config is the document of the kind Config, from the door.
const Config = "config"

// SchemaKind and CheckKind are the kinds of the answers of the released file schemas.
//
// Deprecated: the answers are DocumentSchemaKind and DocumentCheckKind.
const (
	SchemaKind = "FileSchema"
	CheckKind  = "FileCheck"
)

// documentsOf is files as Documents, each word w the document naywee/w/v1 of the kind w in CamelCase, so the released names run the one code.
func documentsOf(files Files) (Documents, error) {
	docs := Documents{}
	for w, path := range files {
		if w == Config {
			return nil, fmt.Errorf("schemas: %q is the config's word, whose schema is the config door's Schema", Config)
		}
		kind := ""
		for part := range strings.SplitSeq(w, "-") {
			if part != "" {
				kind += strings.ToUpper(part[:1]) + part[1:]
			}
		}
		docs[Document{APIVersion: "naywee/" + w + "/v1", Kind: kind}] = Entry{Schema: path, Default: true}
	}
	return docs, nil
}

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

// load closes over every document's schema, the config's from door when it names one as naywee/<id>/config/v1 Config, refusing a document not in contracts' form, a config/vN schema that does not build on mankit/config/v1 (configdoc.SharesMankit), the kind Config in docs, a kind without exactly one Default, or a path contracts cannot close over, so a wrong one stops the app at start (G-CODE-8).
func load(id string, door settings.Door, docs Documents, commands Commands) (set, error) {
	s := set{docs: map[Document]file{}, defaults: map[string]string{}, commands: commands}
	add := func(d Document, e Entry, check func(string) ([]Problem, error)) error {
		if !apiVersionForm.MatchString(d.APIVersion) || !kindForm.MatchString(d.Kind) {
			return fmt.Errorf("schemas: %q is not a document: <org>/<app>/<family>/v<n>:<Kind>", d.String())
		}
		root, all, err := contracts.Closure(e.Schema)
		if err != nil {
			return fmt.Errorf("schemas: document %s: %w", d, err)
		}
		if e.Default {
			if other, ok := s.defaults[d.Kind]; ok {
				return fmt.Errorf("schemas: kind %s has two default versions, %s and %s", d.Kind, other, d.APIVersion)
			}
			s.defaults[d.Kind] = d.APIVersion
		}
		s.docs[d] = file{answer: Schema{APIVersion: d.APIVersion, Kind: d.Kind, Schema: root, Schemas: all}, check: check}
		return nil
	}
	for d, e := range docs {
		if d.Kind == configdoc.Kind {
			return set{}, fmt.Errorf("schemas: %s is the config's kind, whose schema is the config door's Schema", configdoc.Kind)
		}
		if err := add(d, e, func(text string) ([]Problem, error) { return configcheck.Check(e.Schema, text, nil) }); err != nil {
			return set{}, err
		}
	}
	if door.Schema != "" {
		if err := configdoc.SharesMankit(door.Schema); err != nil {
			return set{}, fmt.Errorf("schemas: %w", err)
		}
		if err := add(Document{configdoc.APIVersion(id), configdoc.Kind}, Entry{Schema: door.Schema, Default: true}, door.Problems); err != nil {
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

// known is the documents there are, as every error about a document ends: "known: <apiVersion>:<kind>, ...", or that there is none.
func (s set) known() string {
	if len(s.docs) == 0 {
		return "no document has one here"
	}
	names := make([]string, 0, len(s.docs))
	for d := range maps.Keys(s.docs) {
		names = append(names, d.String())
	}
	slices.Sort(names)
	return "known: " + strings.Join(names, ", ")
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
	in := ""
	if d.APIVersion != "" {
		in = " in " + d.APIVersion
	}
	return Document{}, file{}, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("no schema for %s%s; %s", d.Kind, in, s.known()))
}

// show is the CommandSchema of command or the DocumentSchema of kind, exactly one of them asked, with the kind of the answer.
func (s set) show(command, kind string) (string, any, error) {
	switch {
	case command != "" && kind != "":
		return "", nil, problem.Fail(problem.TypeRefused, ReasonWrongArgs, "give --command or --kind, not both")
	case command == "" && kind == "":
		return "", nil, problem.Fail(problem.TypeRefused, ReasonWrongArgs, "give --command or --kind")
	case command != "":
		if s.commands == nil {
			return "", nil, problem.Fail(problem.TypeNotFound, "", "this app gives no command's schema")
		}
		schema, ok := s.commands(command)
		// An empty schema is no answer: a CommandSchema holds at least one key.
		if !ok || len(schema) == 0 {
			return "", nil, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("no command %q has a schema here", command))
		}
		return CommandSchemaKind, schema, nil
	}
	_, f, err := s.find(kind)
	return DocumentSchemaKind, f.answer, err
}

// check is the DocumentCheck of text as the document its header names; kind, when asked, names it for a text without a header, and must agree with what a header says.
func (s set) check(text, kind string) (Check, error) {
	if strings.TrimSpace(text) == "" {
		return Check{}, problem.Fail(problem.TypeRefused, ReasonEmpty, "there is no text to check")
	}
	h := header(text)
	if h.Kind == "" && kind == "" {
		return Check{}, problem.Fail(problem.TypeRefused, ReasonNoHeader, "the text names no kind in its header; give the kind, [<apiVersion>:]<kind>; "+s.known())
	}
	if kind != "" && (h.Kind != "" || h.APIVersion != "") {
		// The kind asked must agree with the header on what both name: the kind, and the apiVersion when both name one.
		a, _, err := s.find(kind)
		if err != nil {
			return Check{}, err
		}
		if h.Kind != "" && a.Kind != h.Kind || strings.Contains(kind, ":") && h.APIVersion != "" && a.APIVersion != h.APIVersion {
			said := strings.Trim(h.APIVersion+":"+h.Kind, ":")
			return Check{}, problem.Fail(problem.TypeRefused, ReasonHeaderMismatch, fmt.Sprintf("the text says %s, the kind asked is %s; %s", said, kind, s.known()))
		}
	}
	asked := kind
	switch {
	case h.Kind == "":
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
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(text), &n); err != nil {
		// The first line of each key in the first document, as yaml reads only that one.
		for _, m := range headerLine.FindAllStringSubmatch(firstDocument(text), -1) {
			switch {
			case m[1] == "apiVersion" && d.APIVersion == "":
				d.APIVersion = m[2]
			case m[1] == "kind" && d.Kind == "":
				d.Kind = m[2]
			}
		}
		return d
	}
	if len(n.Content) == 0 || n.Content[0].Kind != yaml.MappingNode {
		return d
	}
	top := n.Content[0].Content
	for i := 0; i+1 < len(top); i += 2 {
		if top[i+1].Kind != yaml.ScalarNode {
			continue
		}
		switch top[i].Value {
		case "apiVersion":
			d.APIVersion = top[i+1].Value
		case "kind":
			d.Kind = top[i+1].Value
		}
	}
	return d
}

// firstDocument is text up to the end of its first YAML document: the first --- or ... line after its content starts, comments, directives and a leading --- not being content.
func firstDocument(text string) string {
	lines := strings.SplitAfter(text, "\n")
	content := false
	for i, l := range lines {
		t := strings.TrimRight(l, "\r\n")
		trimmed := strings.TrimSpace(t)
		switch {
		case t == "---" || strings.HasPrefix(t, "--- ") || t == "...":
			if content {
				return strings.Join(lines[:i], "")
			}
		case trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(t, "%"):
		default:
			content = true
		}
	}
	return text
}
