package schemas_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	schemaAnswer   = "mankit/v4/file-schema.schema.json"
	checkAnswer    = "mankit/v4/file-check.schema.json"
	envelopeSchema = "envelope/v3/envelope.schema.json"
)

const token = "s3cret"

// files are an invented app's words: a whole file whose schema refs another file, and a $defs entry of it.
var files = schemas.Files{
	"settings": "mankit/v3/app-config.schema.json",
	"meta":     "mankit/v3/app-config.schema.json#/$defs/metadata",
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

// envelope is an answer's kind and data.
type envelope[T any] struct {
	Kind   string `json:"kind"`
	Data   T      `json:"data"`
	Errors []struct {
		Type   string `json:"type"`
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

// server is the app's server with the schema routes of files and of a config door, behind serve's guard with a token of the test's own, asking every change by default.
func server(t *testing.T) http.Handler {
	t.Helper()
	return serverWith(t, configDoor(t))
}

// serverWith is server with the schema routes of files and of door.
func serverWith(t *testing.T, door settings.Door) http.Handler {
	t.Helper()
	return serverOf(t, door, files)
}

// serverOf is server with the schema routes of these files and of door.
func serverOf(t *testing.T, door settings.Door, these schemas.Files) http.Handler {
	t.Helper()
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	tokens := filepath.Join(data, home.Org, home.Folder(app.ID), "servers")
	if err := os.MkdirAll(tokens, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokens, "token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	routes, err := schemas.Routes(door, these)
	if err != nil {
		t.Fatal(err)
	}
	h, err := app.Handler(serve.Site{Routes: routes}, nil)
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

// checkText is the check route's answer for text as file.
func checkText(t *testing.T, h http.Handler, file, text string) schemas.Check {
	t.Helper()
	body, _ := json.Marshal(schemas.Body{Text: text})
	return answer[schemas.Check](t, call(t, h, http.MethodPost, schemas.Path+"/"+file+"/check", string(body)), http.StatusOK, checkAnswer).Data
}

// The schema answer holds the root and every schema it reaches, across files, by $id.
func TestShowAnswersTheSchemaAndAllItReaches(t *testing.T) {
	h := server(t)
	whole := answer[schemas.Schema](t, call(t, h, http.MethodGet, schemas.Path+"/settings", ""), http.StatusOK, schemaAnswer).Data
	if whole.File != "settings" || !strings.HasSuffix(whole.Schema, "/mankit/v3/app-config.schema.json") {
		t.Fatalf("file %q schema %q", whole.File, whole.Schema)
	}
	if _, ok := whole.Schemas[whole.Schema]; !ok {
		t.Errorf("the root %s is not in schemas", whole.Schema)
	}
	reached := false
	for id := range whole.Schemas {
		reached = reached || strings.HasSuffix(id, "/mankit/v3/confirm-list.schema.json")
	}
	if !reached {
		t.Errorf("the schema the root refs in another file is not in schemas: %v", whole.Schemas)
	}
	part := answer[schemas.Schema](t, call(t, h, http.MethodGet, schemas.Path+"/meta", ""), http.StatusOK, schemaAnswer).Data
	if !strings.HasSuffix(part.Schema, "app-config.schema.json#/$defs/metadata") {
		t.Errorf("a $defs entry's schema is %q", part.Schema)
	}
}

// An unknown file is not_found at both routes, decided by the type.
func TestAnUnknownFileIsNotFound(t *testing.T) {
	h := server(t)
	for _, rec := range []*httptest.ResponseRecorder{
		call(t, h, http.MethodGet, schemas.Path+"/nope", ""),
		call(t, h, http.MethodPost, schemas.Path+"/nope/check", `{"text": ""}`),
	} {
		e := answer[any](t, rec, http.StatusNotFound, envelopeSchema)
		if len(e.Errors) != 1 || e.Errors[0].Type != "not_found" {
			t.Errorf("errors %+v, want one not_found", e.Errors)
		}
	}
}

// The check never asks: a request with no yes is answered, not asked (Reading never asks); its route is a POST that only reads, with nothing to ask, so its tool changes nothing.
func TestCheckNeverAsks(t *testing.T) {
	if got := checkText(t, server(t), "settings", good); len(got.Problems) != 0 {
		t.Fatalf("a good text has problems: %+v", got.Problems)
	}
	routes, err := schemas.Routes(configDoor(t), files)
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range routes {
		if rt.Command == "schema check" && (!rt.Reads || rt.Action.Type != "" || rt.ActionFor != nil) {
			t.Errorf("the check route is not a plain read: %+v", rt)
		}
	}
}

// Each problem is on the line of the node it is about, a cross-file $ref's too; an empty text has none. A file other than the config has no secret, so a Hidden in it is a problem like any value.
func TestCheckFindsEachProblemOnItsLine(t *testing.T) {
	h := server(t)
	text := `apiVersion: naywee/atlas/config/v1
kind: Config
metadata:
  id: Not An Id
spec:
  theme: <hidden>
  confirm:
    edit: sometimes
colour: blue
size: 3
`
	got := checkText(t, h, "settings", text)
	lines := map[string]int{}
	for _, p := range got.Problems {
		lines[p.Path] = p.Line
		if p.Detail == "" {
			t.Errorf("problem at %s has no detail", p.Path)
		}
	}
	// Each key not allowed is a problem of its own, on its own line, and the problems come in the order of their lines.
	want := map[string]int{"/metadata/id": 4, "/spec/theme": 6, "/spec/confirm/edit": 8, "/colour": 9, "/size": 10}
	if !reflect.DeepEqual(lines, want) {
		t.Errorf("problems by path %v, want %v (%+v)", lines, want, got.Problems)
	}
	if !slices.IsSortedFunc(got.Problems, func(a, b schemas.Problem) int { return a.Line - b.Line }) {
		t.Errorf("problems not in the order of their lines: %+v", got.Problems)
	}
	for name, text := range map[string]string{"empty": "", "comment only": "# nothing yet\n"} {
		if got := checkText(t, h, "settings", text); len(got.Problems) != 0 {
			t.Errorf("%s: problems %+v", name, got.Problems)
		}
	}
	if got := checkText(t, h, "meta", "id: Bad\n"); len(got.Problems) != 1 || got.Problems[0].Line != 1 || got.Problems[0].Path != "/id" {
		t.Errorf("a $defs entry's check: %+v", got.Problems)
	}
}

// A text that is not YAML is one problem at its line, about the whole file.
func TestCheckGivesAYAMLErrorItsLine(t *testing.T) {
	got := checkText(t, server(t), "settings", "kind: Config\nmetadata:\n  id: [atlas\n")
	if len(got.Problems) != 1 || got.Problems[0].Line == 0 || got.Problems[0].Path != "" || strings.HasPrefix(got.Problems[0].Detail, "line ") {
		t.Fatalf("problems %+v, want one at a line with no path, its detail not saying the line again", got.Problems)
	}
}

// A second YAML document is one problem at its line, as the config write refuses it; a syntax error in it is one at its line too.
func TestCheckRefusesASecondDocument(t *testing.T) {
	h := server(t)
	for text, line := range map[string]int{good + "---\ntheme: nord\n": 9, good + "---\ncolour: [\n": 10} {
		if got := checkText(t, h, "settings", text); len(got.Problems) != 1 || got.Problems[0].Line != line {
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
		body, _ := json.Marshal(schemas.Body{Text: text})
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- call(t, h, http.MethodPost, schemas.Path+"/settings/check", string(body)) }()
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
	dup := strings.Replace(good, "kind: Config\n", "kind: Config\nkind: Config\n", 1)
	if got := checkText(t, h, "settings", dup); len(got.Problems) != 1 || got.Problems[0].Line != 3 {
		t.Errorf("a duplicate key: %+v, want one at line 3", got.Problems)
	}
	merged := strings.Replace(good, "    edit: never\n", "    <<: {edit: never}\n", 1)
	if got := checkText(t, h, "settings", merged); len(got.Problems) != 0 {
		t.Errorf("a good merge: %+v", got.Problems)
	}
	bad := strings.Replace(good, "    edit: never\n", "    <<: {edit: sometimes}\n", 1)
	if got := checkText(t, h, "settings", bad); len(got.Problems) != 1 || got.Problems[0].Path != "/spec/confirm/edit" || got.Problems[0].Line != 7 {
		t.Errorf("a bad merge: %+v, want one at /spec/confirm/edit, line 7", got.Problems)
	}
}

// A value JSON has no form for is one problem at its line.
func TestCheckGivesAValueJSONCannotHoldItsLine(t *testing.T) {
	text := strings.Replace(good, "theme: nord", "theme: .nan", 1)
	if got := checkText(t, server(t), "settings", text); len(got.Problems) != 1 || got.Problems[0].Line != 6 {
		t.Fatalf("problems %+v, want one at line 6", got.Problems)
	}
}

// A body that is not {"text"} is refused.
func TestCheckRefusesABadBody(t *testing.T) {
	answer[any](t, call(t, server(t), http.MethodPost, schemas.Path+"/settings/check", `{"txt": "a"}`), http.StatusBadRequest, envelopeSchema)
}

// A word not of the feature-id form, the config's word in files, or a path contracts cannot close over, the config door's too, is refused at start by both doors.
func TestBadFilesAreRefused(t *testing.T) {
	for name, bad := range map[string]schemas.Files{
		"bad word":      {"App_Config": "mankit/v3/app-config.schema.json"},
		"long word":     {strings.Repeat("a", 33): "mankit/v3/app-config.schema.json"},
		"missing file":  {"settings": "mankit/v3/nothing.schema.json"},
		"missing entry": {"settings": "mankit/v3/app-config.schema.json#/$defs/nothing"},
		"config word":   {schemas.Config: "mankit/v3/app-config.schema.json"},
	} {
		if _, err := schemas.Routes(settings.Door{}, bad); err == nil {
			t.Errorf("%s: Routes took it", name)
		}
		if _, err := schemas.Command(app, settings.Door{}, bad); err == nil {
			t.Errorf("%s: Command took it", name)
		}
	}
	door := settings.Door{Schema: "mankit/v3/nothing.schema.json"}
	if _, err := schemas.Routes(door, files); err == nil {
		t.Error("Routes took a door whose schema is not there")
	}
	if _, err := schemas.Command(app, door, files); err == nil {
		t.Error("Command took a door whose schema is not there")
	}
}

// The config's word is the door's: its schema is the door's Schema, and a bare text is checked as the door writes it, so a text the check finds good the write takes, and one it finds a problem in the write refuses at the same line.
func TestTheConfigIsCheckedAsTheDoorWritesIt(t *testing.T) {
	door := configDoor(t)
	h := serverWith(t, door)
	shown := answer[schemas.Schema](t, call(t, h, http.MethodGet, schemas.Path+"/"+schemas.Config, ""), http.StatusOK, schemaAnswer).Data
	if !strings.HasSuffix(shown.Schema, "/mankit/v3/app-config.schema.json") {
		t.Fatalf("the config's schema is %q", shown.Schema)
	}
	ctx := context.Background()
	bare := "theme: nord\nconfirm:\n  edit: never\n"
	if got := checkText(t, h, schemas.Config, bare); len(got.Problems) != 0 {
		t.Fatalf("a good bare config has problems: %+v", got.Problems)
	}
	if err := door.Write(ctx, []byte(bare), settings.AnyVersion); err != nil {
		t.Fatalf("the write refused a text the check found good: %v", err)
	}
	bad := "theme: Nord\nconfirm:\n  edit: sometimes\n"
	got := checkText(t, h, schemas.Config, bad)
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
	h := serverOf(t, configDoor(t), schemas.Files{"design": "designer/v3/app-config.schema.json"})
	head := "apiVersion: naywee/designer/config/v1\nkind: Config\nmetadata:\n  id: designer\nspec:\n  theme: nord\n"
	for name, c := range map[string]struct {
		text string
		want schemas.Problem
	}{
		"unknown key": {head + "  colour: red\n", schemas.Problem{Line: 7, Path: "/spec/colour", Detail: "key not allowed here"}},
		"bad value":   {head + "  background: purple\n", schemas.Problem{Line: 7, Path: "/spec/background", Detail: "value must be one of 'auto', 'dark', 'light'"}},
	} {
		if got := checkText(t, h, "design", c.text); len(got.Problems) != 1 || got.Problems[0] != c.want {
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

// A Hidden is good only as a secret key's value, the one the door's write puts back: anywhere else the check finds it a problem and the write refuses it, so no config is written that fails its own schema.
func TestHiddenIsGoodOnlyForTheDoorsSecrets(t *testing.T) {
	text := "apiVersion: naywee/atlas/config/v1\nkind: Config\nmetadata:\n  id: atlas\nspec:\n  theme: <hidden>\n  background: <hidden>\n"
	door := configDoor(t)
	got := checkText(t, serverWith(t, door), schemas.Config, text)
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
	got = checkText(t, serverWith(t, door), schemas.Config, text)
	if len(got.Problems) != 1 || got.Problems[0].Path != "/spec/background" || got.Problems[0].Line != 7 {
		t.Fatalf("theme secret: problems %+v, want one at /spec/background, line 7", got.Problems)
	}
	if p := writeRefusal(t, door, text); len(p.At) != 1 || p.At[0].Line != 7 {
		t.Errorf("the write refused at %+v, want line 7", p.At)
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
	got := checkText(t, serverWith(t, door), schemas.Config, text)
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
		got := checkText(t, h, schemas.Config, c.text)
		if len(got.Problems) != 1 || got.Problems[0].Line != c.line {
			t.Errorf("%s: problems %+v, want one at line %d", name, got.Problems, c.line)
			continue
		}
		if p := writeRefusal(t, door, c.text); p.At[0].Line != c.line || p.Detail != got.Problems[0].Detail {
			t.Errorf("%s: the write refused %q at %+v, the check %+v", name, p.Detail, p.At, got.Problems[0])
		}
	}
}

// An unknown file's not_found names the files there are, and says so when there are none, never an empty list.
func TestAnUnknownFileNamesTheFilesThereAre(t *testing.T) {
	for name, c := range map[string]struct {
		door  settings.Door
		files schemas.Files
		says  string
	}{
		"some": {configDoor(t), files, "the files are: config, meta, settings"},
		"none": {settings.Door{}, schemas.Files{}, "no file has one"},
	} {
		e := answer[any](t, call(t, serverOf(t, c.door, c.files), http.MethodGet, schemas.Path+"/nope", ""), http.StatusNotFound, envelopeSchema)
		if len(e.Errors) != 1 || !strings.HasSuffix(e.Errors[0].Detail, c.says) {
			t.Errorf("%s: errors %+v, want a detail ending %q", name, e.Errors, c.says)
		}
	}
}

// run runs `nw-atlas schema <words>` with stdin and gives its output.
func run(t *testing.T, stdin string, words ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: app.Command, SilenceUsage: true, SilenceErrors: true}
	cmd, err := schemas.Command(app, configDoor(t), files)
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

// The CLI answers as the routes do, and each route names its command.
func TestCommandsAnswerAsTheRoutes(t *testing.T) {
	h := server(t)
	out, err := run(t, "", "show", "settings", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate(schemaAnswer, []byte(out)); err != nil {
		t.Fatalf("schema show: %v", err)
	}
	bad := strings.Replace(good, "theme: nord", "theme: [nord]", 1)
	viaRoute := checkText(t, h, "settings", bad)
	if len(viaRoute.Problems) == 0 {
		t.Fatal("the route found no problem")
	}
	textFile := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(textFile, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, words := range map[string][]string{"stdin": {"check", "settings", "-o", "json"}, "text-file": {"check", "settings", "--text-file", textFile, "-o", "json"}, "text": {"check", "settings", "--text", bad, "-o", "json"}} {
		stdin := bad
		if name != "stdin" {
			stdin = ""
		}
		out, err := run(t, stdin, words...)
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
	if _, err := run(t, good, "check", "settings"); err != nil {
		t.Errorf("check of a good text: %v", err)
	}
	if _, err := run(t, "", "show", "nope"); err == nil {
		t.Error("show of an unknown file worked")
	}
	if _, err := run(t, good, "check", "nope"); err == nil {
		t.Error("check of an unknown file worked")
	}
	if _, err := run(t, "", "check", "settings", "--text-file", filepath.Join(t.TempDir(), "none.yaml")); err == nil {
		t.Error("check of a text file that is not there worked")
	}
	root := &cobra.Command{Use: app.Command}
	cmd, _ := schemas.Command(app, configDoor(t), files)
	root.AddCommand(cmd)
	routes, _ := schemas.Routes(configDoor(t), files)
	routetest.Commands(t, root, routes)
}

// `schema check` exits 1 when it finds a problem, so a script tells a bad text from a good one, and 0 when it finds none.
func TestCheckExitsOneOnAProblem(t *testing.T) {
	for text, want := range map[string]int{good: 0, strings.Replace(good, "theme: nord", "theme: Nord", 1): 1} {
		root := &cobra.Command{Use: app.Command}
		cmd, err := schemas.Command(app, configDoor(t), files)
		if err != nil {
			t.Fatal(err)
		}
		root.AddCommand(cmd)
		root.SetOut(new(bytes.Buffer))
		root.SetArgs([]string{"schema", "check", "settings", "--text", text})
		if code, err := helpout.Execute(context.Background(), root); code != want || err != nil {
			t.Errorf("exit %d (%v), want %d", code, err, want)
		}
	}
}
