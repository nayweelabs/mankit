package schemas_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/routetest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/schemas"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// The contracts schemas the answers meet.
const (
	schemaAnswer   = "mankit/v4/document-schema.schema.json"
	checkAnswer    = "mankit/v4/document-check.schema.json"
	commandAnswer  = "mankit/v4/command-schema.schema.json"
	envelopeSchema = "envelope/v3/envelope.schema.json"
)

const token = "s3cret"

// The documents of an invented app: a kind in two versions, the newer one written, and a kind whose text has no header.
var (
	licenseNew = schemas.Document{APIVersion: "naywee/mankit/license/v3", Kind: "License"}
	licenseOld = schemas.Document{APIVersion: "elderlygate/mankit/license/v2", Kind: "License"}
	meta       = schemas.Document{APIVersion: "naywee/atlas/meta/v1", Kind: "Meta"}
	config     = schemas.Document{APIVersion: "naywee/atlas/config/v1", Kind: "Config"}
)

var files = schemas.Documents{
	licenseNew: {Schema: "mankit/v4/license-file.schema.json", Default: true},
	licenseOld: {Schema: "mankit/v3/license-file.schema.json"},
	meta:       {Schema: "mankit/v3/app-config.schema.json#/$defs/metadata", Default: true},
}

// known is every document of files and the config, as an unknown one's error lists them.
const known = "known: elderlygate/mankit/license/v2:License, naywee/atlas/config/v1:Config, naywee/atlas/meta/v1:Meta, naywee/mankit/license/v3:License"

// commands is the invented app's answer to what its commands print.
func commands(command string) (map[string]any, bool) {
	if command != "note move" {
		return nil, false
	}
	return map[string]any{"$schema": "https://json-schema.org/draft/2020-12/schema", "title": "note move data", "type": "object"}, true
}

var app = serve.App{ID: "atlas", Command: "nw-atlas", Title: "Atlas", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v3"}}}

const good = `apiVersion: naywee/atlas/config/v1
kind: Config
metadata:
  id: atlas
spec:
  theme: nord
  confirm:
    edit: never
`

// license is a license file in the form of apiVersion.
func license(apiVersion string) string {
	return "apiVersion: " + apiVersion + "\nkind: License\nmetadata:\n  id: lic-20261201-ada\nspec:\n  payload: eyJpZCI6ImxpYyJ9\n  signature: " + strings.Repeat("A", 86) + "==\n"
}

// envelope is an answer's kind and data.
type envelope[T any] struct {
	Kind   string `json:"kind"`
	Data   T      `json:"data"`
	Errors []struct {
		Type   string `json:"type"`
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	} `json:"errors"`
}

// configDoor is the invented app's config door, in a folder of the test's own named by the app's ID, with the config schema every app shares.
func configDoor(t *testing.T) settings.Door {
	t.Helper()
	dir := filepath.Join(t.TempDir(), app.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	return settings.Door{Path: func() string { return path }, Keys: settings.Keys(app.ID), Schema: "mankit/v3/app-config.schema.json"}
}

// server is the app's server with the schema routes of files, commands and a config door, behind serve's guard with a token of the test's own, asking every change by default.
func server(t *testing.T) http.Handler {
	t.Helper()
	return serverOf(t, configDoor(t), files, commands)
}

// serverWith is server with the schema routes of files, commands and door.
func serverWith(t *testing.T, door settings.Door) http.Handler {
	t.Helper()
	return serverOf(t, door, files, commands)
}

// serverOf is server with the schema routes of these files, these commands and door.
func serverOf(t *testing.T, door settings.Door, these schemas.Documents, cmds schemas.Commands) http.Handler {
	t.Helper()
	return serverFor(t, app, door, these, cmds)
}

// serverFor is serverOf of the app a.
func serverFor(t *testing.T, a serve.App, door settings.Door, these schemas.Documents, cmds schemas.Commands) http.Handler {
	t.Helper()
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	tokens := filepath.Join(data, home.Org, home.Folder(a.ID), "servers")
	if err := os.MkdirAll(tokens, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokens, "token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	routes, err := schemas.DocumentRoutes(a, door, these, cmds)
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.Handler(serve.Site{Routes: routes}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// call is one request to h with the token and no yes, as a script sends it.
func call(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7480"+target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// query is the address of path with the values given, those empty left out.
func query(path string, pairs ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// answer is rec's envelope, checked to meet schema and to have status.
func answer[T any](t *testing.T, rec *httptest.ResponseRecorder, status int, schema string) envelope[T] {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if err := contracts.Validate(schema, rec.Body.Bytes()); err != nil {
		t.Fatalf("answer does not meet %s: %v\n%s", schema, err, rec.Body)
	}
	var e envelope[T]
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

// checkCall is the check route's answer to text, with kind asked when not empty.
func checkCall(t *testing.T, h http.Handler, text, kind string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(schemas.Body{Text: text})
	return call(t, h, http.MethodPost, query(schemas.CheckPath, "kind", kind), string(body))
}

// checkText is the check route's DocumentCheck of text, with kind asked when not empty.
func checkText(t *testing.T, h http.Handler, text, kind string) schemas.Check {
	t.Helper()
	return answer[schemas.Check](t, checkCall(t, h, text, kind), http.StatusOK, checkAnswer).Data
}

// run runs `nw-atlas schema <words>` with stdin and gives its output.
func run(t *testing.T, stdin string, words ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: app.Command, SilenceUsage: true, SilenceErrors: true}
	cmd, err := schemas.DocumentCommand(app, configDoor(t), files, commands)
	if err != nil {
		t.Fatal(err)
	}
	root.AddCommand(cmd)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(append([]string{"schema"}, words...))
	err = root.Execute()
	return out.String(), err
}

// runJSON is run with -o json, its answer checked to meet schema.
func runJSON[T any](t *testing.T, stdin, schema string, words ...string) envelope[T] {
	t.Helper()
	out, err := run(t, stdin, append(words, "-o", "json")...)
	if err != nil && !errors.As(err, new(helpout.Printed)) {
		t.Fatalf("%v: %v", words, err)
	}
	if err := contracts.Validate(schema, []byte(out)); err != nil {
		t.Fatalf("%v: answer does not meet %s: %v\n%s", words, schema, err, out)
	}
	var e envelope[T]
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatal(err)
	}
	return e
}

// isProblem fails t unless err is a problem of typ and reason.
func isProblem(t *testing.T, err error, typ, reason string) *problem.Problem {
	t.Helper()
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != typ || p.Reason != reason {
		t.Fatalf("error %v, want %s %q", err, typ, reason)
	}
	return p
}

// A kind alone answers the version this release writes; <apiVersion>:<kind> exactly that one; both doors alike, each answer holding the root and every schema it reaches by $id.
func TestShowByKindAnswersTheDocumentsSchema(t *testing.T) {
	h := server(t)
	for asked, want := range map[string]schemas.Document{
		"License":                               licenseNew,
		"naywee/mankit/license/v3:License":      licenseNew,
		"elderlygate/mankit/license/v2:License": licenseOld,
		"Meta":                                  meta,
		"Config":                                config,
	} {
		route := answer[schemas.Schema](t, call(t, h, http.MethodGet, query(schemas.Path, "kind", asked), ""), http.StatusOK, schemaAnswer)
		cli := runJSON[schemas.Schema](t, "", schemaAnswer, "show", "--kind", asked)
		if route.Kind != schemas.DocumentSchemaKind || !reflect.DeepEqual(route.Data, cli.Data) {
			t.Fatalf("%s: the route %s %+v, the command %+v", asked, route.Kind, route.Data.Schema, cli.Data.Schema)
		}
		got := route.Data
		if (schemas.Document{APIVersion: got.APIVersion, Kind: got.Kind}) != want {
			t.Errorf("%s: answered %s:%s, want %s", asked, got.APIVersion, got.Kind, want)
		}
		root, _, _ := strings.Cut(got.Schema, "#")
		if _, ok := got.Schemas[root]; !ok {
			t.Errorf("%s: the root %s is not in schemas", asked, root)
		}
	}
	old := answer[schemas.Schema](t, call(t, h, http.MethodGet, query(schemas.Path, "kind", "elderlygate/mankit/license/v2:License"), ""), http.StatusOK, schemaAnswer).Data
	if !strings.HasSuffix(old.Schema, "/mankit/v3/license-file.schema.json") || len(old.Schemas) < 2 {
		t.Errorf("the older version's schema %q reaches %d schemas, want mankit/v3's and the one it refs", old.Schema, len(old.Schemas))
	}
	part := answer[schemas.Schema](t, call(t, h, http.MethodGet, query(schemas.Path, "kind", "Meta"), ""), http.StatusOK, schemaAnswer).Data
	if !strings.HasSuffix(part.Schema, "app-config.schema.json#/$defs/metadata") {
		t.Errorf("a $defs entry's schema is %q", part.Schema)
	}
}

// What a command prints is the app's answer through its hook, at both doors alike; a command it does not have, or an app with no hook, is not_found.
func TestShowByCommandAsksTheApp(t *testing.T) {
	h := server(t)
	route := answer[map[string]any](t, call(t, h, http.MethodGet, query(schemas.Path, "command", "note move"), ""), http.StatusOK, commandAnswer)
	cli := runJSON[map[string]any](t, "", commandAnswer, "show", "--command", "note move")
	want, _ := commands("note move")
	if route.Kind != schemas.CommandSchemaKind || cli.Kind != schemas.CommandSchemaKind || !reflect.DeepEqual(route.Data, want) || !reflect.DeepEqual(cli.Data, want) {
		t.Fatalf("the route %s %v, the command %s %v, want %v", route.Kind, route.Data, cli.Kind, cli.Data, want)
	}
	out, err := run(t, "", "show", "--command", "note move")
	if err != nil || !strings.Contains(out, `"title": "note move data"`) {
		t.Errorf("the text form %q (%v), want the schema itself", out, err)
	}
	empty := func(string) (map[string]any, bool) { return map[string]any{}, true }
	for name, h := range map[string]http.Handler{"unknown command": h, "no hook": serverOf(t, configDoor(t), files, nil), "empty schema": serverOf(t, configDoor(t), files, empty)} {
		e := answer[any](t, call(t, h, http.MethodGet, query(schemas.Path, "command", "note fly"), ""), http.StatusNotFound, envelopeSchema)
		if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeNotFound {
			t.Errorf("%s: errors %+v, want one not_found", name, e.Errors)
		}
	}
	_, err = run(t, "", "show", "--command", "note fly")
	isProblem(t, err, problem.TypeNotFound, "")
	cmd, err := schemas.DocumentCommand(app, configDoor(t), files, empty)
	if err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: app.Command, SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cmd)
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"schema", "show", "--command", "note move", "-o", "json"})
	isProblem(t, root.Execute(), problem.TypeNotFound, "")
}

// show takes exactly one of a command and a kind: both or neither is refused as wrong_args at both doors.
func TestShowTakesACommandOrAKind(t *testing.T) {
	h := server(t)
	for name, pairs := range map[string][]string{"both": {"command", "note move", "kind", "License"}, "neither": nil} {
		e := answer[any](t, call(t, h, http.MethodGet, query(schemas.Path, pairs...), ""), http.StatusBadRequest, envelopeSchema)
		if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeRefused || e.Errors[0].Reason != schemas.ReasonWrongArgs {
			t.Errorf("%s: errors %+v, want one refused wrong_args", name, e.Errors)
		}
		var words []string
		for i := 0; i+1 < len(pairs); i += 2 {
			words = append(words, "--"+pairs[i], pairs[i+1])
		}
		_, err := run(t, "", append([]string{"show"}, words...)...)
		isProblem(t, err, problem.TypeRefused, schemas.ReasonWrongArgs)
	}
}

// An unknown kind, or a version of a kind there is not, is not_found at both doors, listing every <apiVersion>:<kind> there is, or saying there is none.
func TestAnUnknownDocumentListsTheKnownOnes(t *testing.T) {
	h := server(t)
	for _, asked := range []string{"Note", "naywee/mankit/license/v9:License"} {
		for name, rec := range map[string]*httptest.ResponseRecorder{
			"show":  call(t, h, http.MethodGet, query(schemas.Path, "kind", asked), ""),
			"check": checkCall(t, h, "id: atlas\n", asked),
		} {
			e := answer[any](t, rec, http.StatusNotFound, envelopeSchema)
			if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeNotFound || !strings.HasSuffix(e.Errors[0].Detail, known) {
				t.Errorf("%s %s: errors %+v, want one not_found ending %q", name, asked, e.Errors, known)
			}
		}
		_, err := run(t, "", "show", "--kind", asked)
		if p := isProblem(t, err, problem.TypeNotFound, ""); !strings.HasSuffix(p.Detail, known) {
			t.Errorf("show --kind %s: %q", asked, p.Detail)
		}
	}
	unknownHeader := strings.Replace(license("naywee/mankit/license/v3"), "license/v3", "license/v9", 1)
	e := answer[any](t, checkCall(t, h, unknownHeader, ""), http.StatusNotFound, envelopeSchema)
	if len(e.Errors) != 1 || !strings.HasSuffix(e.Errors[0].Detail, known) {
		t.Errorf("a header naming an unknown version: %+v", e.Errors)
	}
	none := answer[any](t, call(t, serverOf(t, settings.Door{}, schemas.Documents{}, nil), http.MethodGet, query(schemas.Path, "kind", "Note"), ""), http.StatusNotFound, envelopeSchema)
	if len(none.Errors) != 1 || !strings.HasSuffix(none.Errors[0].Detail, "no document has one here") {
		t.Errorf("an app with no documents: %+v", none.Errors)
	}
}

// check reads the document from the text's header, each version against its own schema, at both doors alike: the text from -f <file>, -f - or standard input by default.
func TestCheckReadsTheDocumentFromTheHeader(t *testing.T) {
	h := server(t)
	for _, d := range []schemas.Document{licenseNew, licenseOld} {
		got := checkText(t, h, license(d.APIVersion), "")
		if got.APIVersion != d.APIVersion || got.Kind != d.Kind || len(got.Problems) != 0 {
			t.Errorf("%s: checked as %s:%s with %+v", d, got.APIVersion, got.Kind, got.Problems)
		}
	}
	// A header naming the kind alone is checked as the version this release writes.
	kindOnly := strings.Replace(license(licenseOld.APIVersion), "apiVersion: elderlygate/mankit/license/v2\n", "", 1)
	if got := checkText(t, h, kindOnly, ""); got.APIVersion != licenseNew.APIVersion {
		t.Errorf("a header with no apiVersion is checked as %s", got.APIVersion)
	}
	bad := strings.Replace(good, "theme: nord", "theme: [nord]", 1)
	viaRoute := checkText(t, h, bad, "")
	if viaRoute.APIVersion != config.APIVersion || len(viaRoute.Problems) == 0 {
		t.Fatalf("the route: %+v", viaRoute)
	}
	textFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(textFile, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		stdin string
		words []string
	}{
		"default stdin": {bad, []string{"check"}},
		"-f -":          {bad, []string{"check", "-f", "-"}},
		"-f file":       {"", []string{"check", "-f", textFile}},
		"--filename":    {"", []string{"check", "--filename", textFile}},
	} {
		out, err := run(t, c.stdin, append(c.words, "-o", "json")...)
		if !errors.As(err, new(helpout.Printed)) {
			t.Fatalf("%s: %v, want the problems answered and a failure already printed", name, err)
		}
		if err := contracts.Validate(checkAnswer, []byte(out)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var e envelope[schemas.Check]
		if err := json.Unmarshal([]byte(out), &e); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(e.Data, viaRoute) {
			t.Errorf("%s: %+v, the route %+v", name, e.Data, viaRoute)
		}
	}
	_, err := run(t, "", "check", "-f", filepath.Join(t.TempDir(), "none.yaml"))
	isProblem(t, err, problem.TypeNotFound, "")
}

// The header is the first document's top, read past comments, a directive and a leading ---, from a text that is YAML and from one that is not yet; a later document's header never counts.
func TestTheHeaderIsTheFirstDocuments(t *testing.T) {
	h := server(t)
	old := license(licenseOld.APIVersion)
	broken := old + "  extra: [\n"
	for name, text := range map[string]string{
		"comments":             "# a license\n\n" + old,
		"---":                  "---\n" + old,
		"comments and ---":     "# a license\n---\n" + old,
		"directive":            "%YAML 1.2\n---\n" + old,
		"broken after ---":     "# a license\n---\n" + broken,
		"broken, a second doc": broken + "---\n" + license(licenseNew.APIVersion),
	} {
		got := checkText(t, h, text, "")
		cli := runJSON[schemas.Check](t, text, checkAnswer, "check")
		if got.APIVersion != licenseOld.APIVersion || got.Kind != "License" || !reflect.DeepEqual(cli.Data, got) {
			t.Errorf("%s: the route %s:%s, the command %s:%s, want %s", name, got.APIVersion, got.Kind, cli.Data.APIVersion, cli.Data.Kind, licenseOld)
		}
	}
}

// An empty text, such as a tool call that gave none and so reads an empty standard input, is refused as empty at both doors, with a kind or without; never "no problems".
func TestAnEmptyTextIsRefused(t *testing.T) {
	h := server(t)
	for _, text := range []string{"", " \n\t\n"} {
		for _, kind := range []string{"", "Meta", "Config"} {
			e := answer[any](t, checkCall(t, h, text, kind), http.StatusBadRequest, envelopeSchema)
			if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeRefused || e.Errors[0].Reason != schemas.ReasonEmpty {
				t.Errorf("%q, kind %q: errors %+v, want one refused empty", text, kind, e.Errors)
			}
			words := []string{"check"}
			if kind != "" {
				words = append(words, "--kind", kind)
			}
			_, err := run(t, text, words...)
			isProblem(t, err, problem.TypeRefused, schemas.ReasonEmpty)
		}
	}
}

// A text that is not YAML yet, such as one being typed, is still checked as the document its header names, its error at its line.
func TestABrokenTextIsCheckedAsItsHeaderSays(t *testing.T) {
	got := checkText(t, server(t), "apiVersion: naywee/atlas/config/v1\nkind: Config\nmetadata:\n  id: [atlas\n", "")
	if got.Kind != "Config" || len(got.Problems) != 1 || got.Problems[0].Line == 0 || got.Problems[0].Path != "" || strings.HasPrefix(got.Problems[0].Detail, "line ") {
		t.Fatalf("checked as %s with %+v, want Config with one problem at a line, no path, its detail not saying the line again", got.Kind, got.Problems)
	}
}

// A text without a header needs the kind, and is checked as it; asked without one it is refused as no_header at both doors.
func TestAHeaderlessTextNeedsTheKind(t *testing.T) {
	h := server(t)
	for name, text := range map[string]string{"bare": "id: Bad\n", "comment only": "# nothing yet\n", "not YAML": "id: [\n"} {
		e := answer[any](t, checkCall(t, h, text, ""), http.StatusBadRequest, envelopeSchema)
		if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeRefused || e.Errors[0].Reason != schemas.ReasonNoHeader || !strings.HasSuffix(e.Errors[0].Detail, known) {
			t.Errorf("%s: errors %+v, want one refused no_header listing the known documents", name, e.Errors)
		}
		_, err := run(t, text, "check")
		if p := isProblem(t, err, problem.TypeRefused, schemas.ReasonNoHeader); !strings.HasSuffix(p.Detail, known) {
			t.Errorf("%s: the command's %q lists no known documents", name, p.Detail)
		}
	}
	got := checkText(t, h, "id: Bad\n", "Meta")
	if got.APIVersion != meta.APIVersion || len(got.Problems) != 1 || got.Problems[0].Line != 1 || got.Problems[0].Path != "/id" {
		t.Errorf("a headerless text with its kind: %+v", got)
	}
	cli := runJSON[schemas.Check](t, "id: Bad\n", checkAnswer, "check", "--kind", meta.String())
	if !reflect.DeepEqual(cli.Data, got) {
		t.Errorf("the command %+v, the route %+v", cli.Data, got)
	}
	if got := checkText(t, h, "# nothing yet\n", "Meta"); len(got.Problems) != 0 {
		t.Errorf("a comment only: problems %+v", got.Problems)
	}
}

// A kind asked that disagrees with the header, on the kind or on the apiVersion it names, a header with an apiVersion and no kind too, is refused as header_mismatch at both doors, listing the known documents; one that agrees is taken.
func TestAKindThatDisagreesWithTheHeaderIsRefused(t *testing.T) {
	h := server(t)
	old := license(licenseOld.APIVersion)
	noKind := strings.Replace(old, "kind: License\n", "", 1)
	for text, asks := range map[string][]string{old: {"Meta", licenseNew.String()}, noKind: {licenseNew.String()}} {
		for _, asked := range asks {
			e := answer[any](t, checkCall(t, h, text, asked), http.StatusBadRequest, envelopeSchema)
			if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeRefused || e.Errors[0].Reason != schemas.ReasonHeaderMismatch || !strings.HasSuffix(e.Errors[0].Detail, known) {
				t.Errorf("--kind %s: errors %+v, want one refused header_mismatch listing the known documents", asked, e.Errors)
			}
			_, err := run(t, text, "check", "--kind", asked)
			if p := isProblem(t, err, problem.TypeRefused, schemas.ReasonHeaderMismatch); !strings.HasSuffix(p.Detail, known) {
				t.Errorf("--kind %s: the command's %q lists no known documents", asked, p.Detail)
			}
		}
	}
	for _, asked := range []string{"License", licenseOld.String()} {
		if got := checkText(t, h, old, asked); got.APIVersion != licenseOld.APIVersion || len(got.Problems) != 0 {
			t.Errorf("--kind %s: %+v, want the older version with no problems", asked, got)
		}
	}
}

// The check never asks: a request with no yes is answered, not asked (Reading never asks); its route is a POST that only reads, with nothing to ask, so its tool changes nothing.
func TestCheckNeverAsks(t *testing.T) {
	if got := checkText(t, server(t), good, ""); len(got.Problems) != 0 {
		t.Fatalf("a good text has problems: %+v", got.Problems)
	}
	routes, err := schemas.DocumentRoutes(app, configDoor(t), files, commands)
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range routes {
		if rt.Command == "schema check" && (!rt.Reads || rt.Action.Type != "" || rt.ActionFor != nil) {
			t.Errorf("the check route is not a plain read: %+v", rt)
		}
	}
}

// Each problem is on the line of the node it is about, a cross-file $ref's too, in the order of their lines.
func TestCheckFindsEachProblemOnItsLine(t *testing.T) {
	text := `apiVersion: naywee/atlas/config/v1
kind: Config
metadata:
  id: Not An Id
spec:
  theme: nord
  confirm:
    edit: sometimes
colour: blue
size: 3
`
	got := checkText(t, server(t), text, "")
	lines := map[string]int{}
	for _, p := range got.Problems {
		lines[p.Path] = p.Line
		if p.Detail == "" {
			t.Errorf("problem at %s has no detail", p.Path)
		}
	}
	// Each key not allowed is a problem of its own, on its own line.
	want := map[string]int{"/metadata/id": 4, "/spec/confirm/edit": 8, "/colour": 9, "/size": 10}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("problems by path %v, want %v (%+v)", lines, want, got.Problems)
	}
	if !slices.IsSortedFunc(got.Problems, func(a, b schemas.Problem) int { return a.Line - b.Line }) {
		t.Errorf("problems not in the order of their lines: %+v", got.Problems)
	}
}

// A second YAML document is one problem at its line; a syntax error in it is one at its line too.
func TestCheckRefusesASecondDocument(t *testing.T) {
	h := server(t)
	for text, line := range map[string]int{"id: atlas\n---\nid: atlas\n": 2, "id: atlas\n---\nid: [\n": 3} {
		if got := checkText(t, h, text, "Meta"); len(got.Problems) != 1 || got.Problems[0].Line != line {
			t.Errorf("%q: problems %+v, want one at line %d", text, got.Problems, line)
		}
	}
}

// An alias that holds itself, or aliases that would expand past bounds, are one problem each, answered at once: yaml.v3's decoder refuses them.
func TestCheckRefusesAnAliasLoopAndAnAliasBomb(t *testing.T) {
	h := server(t)
	bomb := "a0: &a0 [x, x, x, x, x, x, x, x, x, x]\n"
	for i := 1; i < 9; i++ {
		bomb += fmt.Sprintf("a%d: &a%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*a%d, ", i-1), 10), ", "))
	}
	for name, text := range map[string]string{"loop": "a: &a [*a]\n", "bomb": bomb} {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- checkCall(t, h, text, "Meta") }()
		select {
		case rec := <-done:
			got := answer[schemas.Check](t, rec, http.StatusOK, checkAnswer).Data
			if len(got.Problems) != 1 || !strings.Contains(got.Problems[0].Detail, "alias") && !strings.Contains(got.Problems[0].Detail, "itself") {
				t.Errorf("%s: problems %+v, want one about the aliases", name, got.Problems)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: no answer in 10 s", name)
		}
	}
}

// A duplicate key is a problem at its line, as yaml.v3 refuses it; a merge key << merges as yaml.v3 reads it, a merged value checked at its mapping's key.
func TestCheckReadsKeysAsYAMLDoes(t *testing.T) {
	h := server(t)
	for text, want := range map[string]schemas.Problem{
		"id: atlas\nid: atlas\n": {Line: 2},
		"<<: {id: Bad}\n":        {Line: 1, Path: "/id"},
	} {
		if got := checkText(t, h, text, "Meta"); len(got.Problems) != 1 || got.Problems[0].Line != want.Line || got.Problems[0].Path != want.Path {
			t.Errorf("%q: %+v, want one at line %d, %q", text, got.Problems, want.Line, want.Path)
		}
	}
	if got := checkText(t, h, "<<: {id: atlas}\n", "Meta"); len(got.Problems) != 0 {
		t.Errorf("a good merge: %+v", got.Problems)
	}
}

// A value JSON has no form for is one problem at its line.
func TestCheckGivesAValueJSONCannotHoldItsLine(t *testing.T) {
	if got := checkText(t, server(t), "id: .nan\n", "Meta"); len(got.Problems) != 1 || got.Problems[0].Line != 1 {
		t.Fatalf("problems %+v, want one at line 1", got.Problems)
	}
}

// A body that is not {"text"} is refused.
func TestCheckRefusesABadBody(t *testing.T) {
	answer[any](t, call(t, server(t), http.MethodPost, schemas.CheckPath, `{"txt": "a"}`), http.StatusBadRequest, envelopeSchema)
}

// A document not in contracts' form, the kind Config in files, a kind with no default or two, or a path contracts cannot close over, the config door's too, is refused at start by both doors.
func TestBadFilesAreRefused(t *testing.T) {
	schema := "mankit/v3/app-config.schema.json"
	for name, bad := range map[string]schemas.Documents{
		"bad apiVersion": {{APIVersion: "Atlas/note", Kind: "Note"}: {Schema: schema, Default: true}},
		"bad kind":       {{APIVersion: "naywee/atlas/note/v1", Kind: "note"}: {Schema: schema, Default: true}},
		"missing file":   {{APIVersion: "naywee/atlas/note/v1", Kind: "Note"}: {Schema: "mankit/v3/nothing.schema.json", Default: true}},
		"missing entry":  {{APIVersion: "naywee/atlas/note/v1", Kind: "Note"}: {Schema: schema + "#/$defs/nothing", Default: true}},
		"config kind":    {config: {Schema: schema, Default: true}},
		"no default":     {{APIVersion: "naywee/atlas/note/v1", Kind: "Note"}: {Schema: schema}},
		"two defaults": {
			{APIVersion: "naywee/atlas/note/v1", Kind: "Note"}: {Schema: schema, Default: true},
			{APIVersion: "naywee/atlas/note/v2", Kind: "Note"}: {Schema: schema, Default: true},
		},
	} {
		if _, err := schemas.DocumentRoutes(app, settings.Door{}, bad, nil); err == nil {
			t.Errorf("%s: Routes took it", name)
		}
		if _, err := schemas.DocumentCommand(app, settings.Door{}, bad, nil); err == nil {
			t.Errorf("%s: Command took it", name)
		}
	}
	door := settings.Door{Schema: "mankit/v3/nothing.schema.json"}
	if _, err := schemas.DocumentRoutes(app, door, files, nil); err == nil {
		t.Error("Routes took a door whose schema is not there")
	}
	if _, err := schemas.DocumentCommand(app, door, files, nil); err == nil {
		t.Error("Command took a door whose schema is not there")
	}
}

// The config is the door's document, naywee/<id>/config/v1 Config: its schema is the door's Schema, and a bare text, asked as Config, is checked as the door writes it, so a text the check finds good the write takes, and one it finds a problem in the write refuses at the same line.
func TestTheConfigIsCheckedAsTheDoorWritesIt(t *testing.T) {
	door := configDoor(t)
	h := serverWith(t, door)
	shown := answer[schemas.Schema](t, call(t, h, http.MethodGet, query(schemas.Path, "kind", "Config"), ""), http.StatusOK, schemaAnswer).Data
	if shown.APIVersion != config.APIVersion || !strings.HasSuffix(shown.Schema, "/mankit/v3/app-config.schema.json") {
		t.Fatalf("the config is %s with schema %q", shown.APIVersion, shown.Schema)
	}
	ctx := context.Background()
	bare := "theme: nord\nconfirm:\n  edit: never\n"
	if got := checkText(t, h, bare, "Config"); len(got.Problems) != 0 {
		t.Fatalf("a good bare config has problems: %+v", got.Problems)
	}
	// The command answers the config as the route does, asked by the kind Config alone.
	if cli := runJSON[schemas.Schema](t, "", schemaAnswer, "show", "--kind", "Config").Data; cli.APIVersion != shown.APIVersion || cli.Schema != shown.Schema {
		t.Errorf("the command shows the config as %s %q, the route %s %q", cli.APIVersion, cli.Schema, shown.APIVersion, shown.Schema)
	}
	if cli := runJSON[schemas.Check](t, bare, checkAnswer, "check", "--kind", "Config").Data; cli.Kind != "Config" || len(cli.Problems) != 0 {
		t.Errorf("the command checks a good bare config as %+v", cli)
	}
	if err := door.Write(ctx, []byte(bare), settings.AnyVersion); err != nil {
		t.Fatalf("the write refused a text the check found good: %v", err)
	}
	bad := "theme: Nord\nconfirm:\n  edit: sometimes\n"
	got := checkText(t, h, bad, "Config")
	lines := map[string]int{}
	for _, p := range got.Problems {
		lines[p.Path] = p.Line
	}
	// One problem for each bad value, at its own line.
	if want := map[string]int{"/theme": 1, "/confirm/edit": 3}; len(got.Problems) != 2 || !reflect.DeepEqual(lines, want) {
		t.Fatalf("problems by path %v, want %v (%+v)", lines, want, got.Problems)
	}
	// The write refuses once for every problem the check finds, each at its own line with its own bare reason.
	err := door.Write(ctx, []byte(bad), settings.AnyVersion)
	var refused problem.Problems
	if !errors.As(err, &refused) || len(refused) != len(got.Problems) {
		t.Fatalf("the write: %v, want a refusal for each of %+v", err, got.Problems)
	}
	text := "nothing was written:"
	for i, want := range got.Problems {
		p := refused[i]
		if p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].Line != want.Line || p.At[0].Path != want.Path || p.At[0].File != "config.yaml" || p.Detail != want.Detail {
			t.Errorf("refusal %d is %+v at %+v, want %+v", i, p, p.At, want)
		}
		text += fmt.Sprintf("\nconfig.yaml:%d: %s", want.Line, want.Detail)
	}
	// What `config apply` prints: each problem at its file and line, and that nothing was written.
	if err.Error() != text {
		t.Errorf("a person reads %q, want %q", err, text)
	}
}

// A key an unevaluatedProperties schema refuses reads as not allowed, decided by its keyword; a bad value beside good keys is one problem at its line, never those keys too.
func TestAKeyNotAllowedAndABadValueAreOneProblemEach(t *testing.T) {
	designer := app
	designer.ID = "designer"
	designer.Contracts = []serve.Contract{{Version: "v3", Org: "naywee", Envelope: "v3"}}
	path := filepath.Join(t.TempDir(), designer.ID, "config.yaml")
	door := settings.Door{Path: func() string { return path }, Keys: settings.Keys(designer.ID), Schema: "designer/v3/app-config.schema.json"}
	h := serverFor(t, designer, door, schemas.Documents{}, nil)
	head := "apiVersion: naywee/designer/config/v1\nkind: Config\nmetadata:\n  id: designer\nspec:\n  theme: nord\n"
	for name, c := range map[string]struct {
		text string
		want schemas.Problem
	}{
		"unknown key": {head + "  colour: red\n", schemas.Problem{Line: 7, Path: "/spec/colour", Detail: "key not allowed here"}},
		"bad value":   {head + "  background: purple\n", schemas.Problem{Line: 7, Path: "/spec/background", Detail: "'purple' is not allowed for background ('auto', 'dark', 'light')"}},
	} {
		if got := checkText(t, h, c.text, ""); len(got.Problems) != 1 || got.Problems[0] != c.want {
			t.Errorf("%s: problems %+v, want %+v", name, got.Problems, c.want)
		}
	}
}

// writeRefusal is the door's refusal of text written as the config.
func writeRefusal(t *testing.T, door settings.Door, text string) *problem.Problem {
	t.Helper()
	var p *problem.Problem
	if err := door.Write(context.Background(), []byte(text), settings.AnyVersion); !errors.As(err, &p) || p.Type != problem.TypeRefused || len(p.At) == 0 {
		t.Fatalf("the write: %v, want a refusal", err)
	}
	return p
}

// A Hidden is good only as a secret key's value, the one the door's write puts back: anywhere else the check finds it a problem and the write refuses it, so no config is written that fails its own schema; a document other than the config has no secret, so a Hidden in it is a problem like any value.
func TestHiddenIsGoodOnlyForTheDoorsSecrets(t *testing.T) {
	text := "apiVersion: naywee/atlas/config/v1\nkind: Config\nmetadata:\n  id: atlas\nspec:\n  theme: <hidden>\n  background: <hidden>\n"
	door := configDoor(t)
	got := checkText(t, serverWith(t, door), text, "")
	lines := map[string]int{}
	for _, p := range got.Problems {
		lines[p.Path] = p.Line
	}
	if want := map[string]int{"/spec/theme": 6, "/spec/background": 7}; !reflect.DeepEqual(lines, want) {
		t.Fatalf("no secret: problems by path %v, want %v", lines, want)
	}
	if p := writeRefusal(t, door, text); p.At[0].Line != 6 {
		t.Errorf("the write refused at %+v, want line 6", p.At)
	}
	if err := door.Write(context.Background(), []byte("theme: nord\nbackground: dark\n"), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	door.Keys = settings.Keys(app.ID, settings.Key{Name: "theme", Secret: true})
	got = checkText(t, serverWith(t, door), text, "")
	if len(got.Problems) != 1 || got.Problems[0].Path != "/spec/background" || got.Problems[0].Line != 7 {
		t.Fatalf("theme secret: problems %+v, want one at /spec/background, line 7", got.Problems)
	}
	if p := writeRefusal(t, door, text); len(p.At) != 1 || p.At[0].Line != 7 {
		t.Errorf("the write refused at %+v, want line 7", p.At)
	}
	if got := checkText(t, serverWith(t, door), "id: <hidden>\n", "Meta"); len(got.Problems) != 1 || got.Problems[0].Path != "/id" {
		t.Errorf("a Hidden in another document: %+v, want one at /id", got.Problems)
	}
}

// A bare text's Hidden is checked as the door writes it, at a confirm.<type> secret too: good where that secret sits, a problem anywhere else.
func TestABareHiddenIsGoodOnlyAtItsSecret(t *testing.T) {
	door := configDoor(t)
	if err := door.Write(context.Background(), []byte("theme: nord\nconfirm:\n  edit: never\n"), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	door.Keys = settings.Keys(app.ID, settings.Key{Name: "confirm.edit", Secret: true})
	text := "theme: <hidden>\nconfirm:\n  edit: <hidden>\n"
	got := checkText(t, serverWith(t, door), text, "Config")
	if len(got.Problems) != 1 || got.Problems[0].Path != "/theme" || got.Problems[0].Line != 1 {
		t.Fatalf("problems %+v, want one at /theme, line 1", got.Problems)
	}
	if p := writeRefusal(t, door, text); len(p.At) != 1 || p.At[0].Line != 1 {
		t.Errorf("the write refused at %+v, want line 1", p.At)
	}
}

// A config takes no anchor, alias or merge key: the check finds the first one at the line the write refuses it, an alias bomb's too.
func TestTheCheckRefusesAnchorsWhereTheWriteDoes(t *testing.T) {
	head := "apiVersion: naywee/atlas/config/v1\nkind: Config\nmetadata:\n  id: atlas\n"
	bomb := head + "a: &a [\"x\",\"x\",\"x\",\"x\",\"x\",\"x\",\"x\",\"x\",\"x\"]\n"
	for i, name := range "bcdefgh" {
		bomb += fmt.Sprintf("%c: &%c [%s]\n", name, name, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*%c,", "abcdefg"[i]), 9), ","))
	}
	bomb += "spec:\n  theme: nord\n"
	door := configDoor(t)
	h := serverWith(t, door)
	for name, c := range map[string]struct {
		text string
		line int
	}{
		"anchor":    {head + "spec:\n  theme: &t nord\n  background: dark\n", 6},
		"alias":     {head + "spec:\n  theme: &t nord\n  background: *t\n", 6},
		"merge key": {head + "spec:\n  <<: {theme: nord}\n  background: dark\n", 6},
		"bomb":      {bomb, 5},
	} {
		got := checkText(t, h, c.text, "")
		if len(got.Problems) != 1 || got.Problems[0].Line != c.line {
			t.Errorf("%s: problems %+v, want one at line %d", name, got.Problems, c.line)
			continue
		}
		if p := writeRefusal(t, door, c.text); p.At[0].Line != c.line || p.Detail != got.Problems[0].Detail {
			t.Errorf("%s: the write refused %q at %+v, the check %+v", name, p.Detail, p.At, got.Problems[0])
		}
	}
}

// Each route names its command.
func TestEachRouteNamesItsCommand(t *testing.T) {
	root := &cobra.Command{Use: app.Command}
	cmd, err := schemas.DocumentCommand(app, configDoor(t), files, commands)
	if err != nil {
		t.Fatal(err)
	}
	root.AddCommand(cmd)
	routes, err := schemas.DocumentRoutes(app, configDoor(t), files, commands)
	if err != nil {
		t.Fatal(err)
	}
	routetest.Commands(t, root, routes)
}

// `schema check` exits 1 when it finds a problem, so a script tells a bad text from a good one, and 0 when it finds none.
func TestCheckExitsOneOnAProblem(t *testing.T) {
	for text, want := range map[string]int{good: 0, strings.Replace(good, "theme: nord", "theme: Nord", 1): 1} {
		root := &cobra.Command{Use: app.Command}
		cmd, err := schemas.DocumentCommand(app, configDoor(t), files, commands)
		if err != nil {
			t.Fatal(err)
		}
		root.AddCommand(cmd)
		root.SetOut(new(bytes.Buffer))
		root.SetIn(strings.NewReader(text))
		root.SetArgs([]string{"schema", "check"})
		if code, err := helpout.Execute(context.Background(), root); code != want || err != nil {
			t.Errorf("exit %d (%v), want %d", code, err, want)
		}
	}
}

// The released Files, Routes and Command still run, onto the one code: a word w is the document naywee/w/v1 of the kind w in CamelCase, and the word config stays refused.
func TestTheReleasedNamesRunTheDocumentCode(t *testing.T) {
	door := configDoor(t)
	old := schemas.Files{"atlas-meta": "mankit/v3/app-config.schema.json#/$defs/metadata"}
	routes, err := schemas.Routes(door, old)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := schemas.Command(app, door, old)
	if err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: app.Command, SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cmd)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"schema", "show", "--kind", "AtlasMeta", "-o", "json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate(schemaAnswer, out.Bytes()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	var e envelope[schemas.Schema]
	if err := json.Unmarshal(out.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Data.APIVersion != "naywee/atlas-meta/v1" || e.Data.Kind != "AtlasMeta" || e.Data.File != "" {
		t.Errorf("the word atlas-meta answers as %+v", e.Data)
	}
	if got := len(routes); got != 2 {
		t.Errorf("Routes gives %d routes, want the document routes", got)
	}
	for name, err := range map[string]error{"Routes": errOf(schemas.Routes(door, schemas.Files{schemas.Config: "mankit/v3/app-config.schema.json"})), "Command": errOf(schemas.Command(app, door, schemas.Files{schemas.Config: "mankit/v3/app-config.schema.json"}))} {
		if err == nil {
			t.Errorf("%s took the word config", name)
		}
	}
}

// errOf is the error of a constructor's answer.
func errOf[T any](_ T, err error) error { return err }
