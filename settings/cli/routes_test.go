package cli_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/cli"
	"go.naywee.com/mankit/v5/settings/report"
	"go.naywee.com/mankit/v5/store"
)

// The contracts mankit/v3 schemas of the config door: what it answers, and what a PUT sends.
const (
	fileSchema = "mankit/v3/config-file.schema.json"
	putSchema  = "mankit/v3/config-file-put.schema.json"
)

// The contracts schemas every refusal of the config door meets.
const (
	envelopeSchema = "envelope/v2/envelope.schema.json"
	problemSchema  = "problem/v1/problem.schema.json"
)

const token = "s3cret"

const original = "theme: nord\ntoken: abc # the sync token\n"

// site is one app serving its config door over a config.yaml of the test's own: the file, the server, and what serve remembered.
type site struct {
	t          *testing.T
	path       string
	door       settings.Door
	remembered []ask.Type
	between    func()           // runs after serve asks a change's ActionFor or ChoiceFor and before its handler
	contracts  []serve.Contract // the app's contracts; nil is one on envelope/v2, before the mankit sets
}

func newSite(t *testing.T) *site {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := settings.Keys("app", settings.Key{Name: "token", Secret: true})
	return &site{t: t, path: path, door: settings.Door{Path: func() string { return path }, Keys: keys}}
}

// server is the app's server with the config door, behind serve's guard; styles are both the app's Styles and its UserStyles.
func (s *site) server(styles func() (map[ask.Type]ask.Style, error)) http.Handler {
	s.t.Helper()
	app := serve.App{ID: "designer", Command: "nw-designer", Title: "Designer", Version: "10.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}}}
	if s.contracts != nil {
		app.Contracts = s.contracts
	}
	data := s.t.TempDir()
	s.t.Setenv("XDG_DATA_HOME", data)
	tokens := filepath.Join(data, home.Org, home.Folder(app.ID), "servers")
	if err := os.MkdirAll(tokens, 0o700); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokens, "token"), []byte(token+"\n"), 0o600); err != nil {
		s.t.Fatal(err)
	}
	routes := cli.Routes(s.door)
	for i, rt := range routes {
		if rt.ActionFor != nil {
			routes[i].ActionFor = func(r *http.Request) (ask.Action, bool) {
				a, asks := rt.ActionFor(r)
				if s.between != nil {
					s.between()
				}
				return a, asks
			}
		}
		if rt.ChoiceFor != nil {
			routes[i].ChoiceFor = func(r *http.Request) (ask.Choice, bool) {
				c, asks := rt.ChoiceFor(r)
				if s.between != nil {
					s.between()
				}
				return c, asks
			}
		}
	}
	remember := func(t ask.Type) error { s.remembered = append(s.remembered, t); return nil }
	h, err := app.Handler(serve.Site{Routes: routes, Styles: styles, UserStyles: styles, Remember: remember}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return h
}

func (s *site) file() string {
	s.t.Helper()
	b, err := os.ReadFile(s.path)
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

// never is the styles of a user who picked never for every type.
func never() (map[ask.Type]ask.Style, error) {
	out := map[ask.Type]ask.Style{}
	for _, t := range ask.Types() {
		out[t] = ask.Never
	}
	return out, nil
}

// call is one request to h with the token, as a script sends it.
func call(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7480"+target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// fromPage is one request to h from the app's own page: its cookie, no Bearer.
func fromPage(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7480"+target, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: token})
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// put is a PUT body: text, sent at version.
func put(t *testing.T, text, version string) string {
	t.Helper()
	b, err := json.Marshal(settings.Put{Text: text, Version: version})
	if err != nil {
		t.Fatal(err)
	}
	if version != settings.AnyVersion {
		if err := contracts.Validate(putSchema, b); err != nil {
			t.Fatalf("not a config-file-put: %v\n%s", err, b)
		}
	}
	return string(b)
}

// file is the ConfigFile a 200 answers with.
func file(t *testing.T, rec *httptest.ResponseRecorder) settings.File {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate(fileSchema, rec.Body.Bytes()); err != nil {
		t.Fatalf("not a ConfigFile: %v\n%s", err, rec.Body)
	}
	var e struct {
		Kind string
		Data settings.File
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Kind != settings.FileKind {
		t.Fatalf("not a ConfigFile: %v\n%s", err, rec.Body)
	}
	return e.Data
}

// question is the Question a 428 answers with.
func question(t *testing.T, rec *httptest.ResponseRecorder) ask.Question {
	t.Helper()
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("status %d, want 428:\n%s", rec.Code, rec.Body)
	}
	var e struct{ Data ask.Question }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	return e.Data
}

// refusal is the one Problem of a failed answer.
func refusal(t *testing.T, rec *httptest.ResponseRecorder, status int) problem.Problem {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d:\n%s", rec.Code, status, rec.Body)
	}
	var e struct{ Errors []problem.Problem }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || len(e.Errors) != 1 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	return e.Errors[0]
}

// GET /api/config/values answers what `config list -o json` answers on mankit/v5 (contracts mankit/v5 config-list): each key's value and where it came from, a secret's value left out;
// without the token it is refused and shows no value.
func TestGetValuesAnswersTheConfigListWithSecretsLeftOut(t *testing.T) {
	const invented = "tok-invented-env-0002"
	s := newSite(t)
	s.contracts = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v5"}}
	t.Setenv("NW_APP_BACKGROUND", "light")
	t.Setenv("NW_APP_TOKEN", invented)
	h := s.server(nil)

	rec := call(t, h, http.MethodGet, cli.ValuesPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v5/config-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a mankit/v5 ConfigList: %v\n%s", err, rec.Body)
	}
	if body := rec.Body.String(); strings.Contains(body, invented) || strings.Contains(body, "abc") {
		t.Fatalf("a secret's value shows:\n%s", body)
	}
	var e struct {
		Kind string
		Data struct {
			File string
			Rows []struct {
				Key, Source, Default string
				Value                *string
				Redacted             bool
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Kind != cli.ListKind || e.Data.File != s.path {
		t.Fatalf("not the ConfigList of %s: %v\n%s", s.path, err, rec.Body)
	}
	want := map[string][2]string{"theme": {"nord", "file"}, "background": {"light", "environment"}, "retention.events.days": {"30", "default"}}
	seen := 0
	for _, r := range e.Data.Rows {
		switch w, ok := want[r.Key]; {
		case r.Key == "token":
			if !r.Redacted || r.Value != nil || r.Source != settings.SourceEnvironment {
				t.Errorf("token = %+v, want its value left out", r)
			}
			seen++
		case ok:
			if r.Value == nil || *r.Value != w[0] || r.Source != w[1] {
				t.Errorf("%s = %+v, want %v", r.Key, r, w)
			}
			seen++
		}
	}
	if seen != len(want)+1 {
		t.Fatalf("%d of the rows looked for answered:\n%s", seen, rec.Body)
	}

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7480"+cli.ValuesPath, nil)
	unasked := httptest.NewRecorder()
	h.ServeHTTP(unasked, req)
	if unasked.Code != http.StatusUnauthorized || strings.Contains(unasked.Body.String(), "nord") {
		t.Fatalf("without the token: status %d, want 401 and no value:\n%s", unasked.Code, unasked.Body)
	}
}

// GET /api/config/values on a contract on mankit/v6 answers as config list does there: each row with its group (settings.Group), meeting contracts mankit/v6 config-list.
func TestGetValuesOnMankitV6NamesEachRowsGroup(t *testing.T) {
	s := newSite(t)
	s.contracts = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v6"}}
	// queue.wait before zoom, a General key: the grouped order moves zoom up.
	s.door.Keys = settings.Keys("app", settings.Key{Name: "token", Secret: true}, settings.Key{Name: "queue.wait"}, settings.Key{Name: "zoom"})
	rec := call(t, s.server(nil), http.MethodGet, cli.ValuesPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v6/config-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a mankit/v6 ConfigList: %v\n%s", err, rec.Body)
	}
	var e struct {
		Data struct {
			Rows []struct{ Key, Group string }
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || len(e.Data.Rows) == 0 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	keys := make([]string, len(e.Data.Rows))
	for i, r := range e.Data.Rows {
		keys[i] = r.Key
		if r.Group != settings.Group(r.Key) {
			t.Errorf("%s sits under %q, want %q", r.Key, r.Group, settings.Group(r.Key))
		}
	}
	// In the grouped order, settings.Grouped keeps the rows where they are.
	_, members := settings.Grouped(keys)
	for i, at := range slices.Concat(members...) {
		if at != i {
			t.Fatalf("rows %v not in the grouped order %v", keys, slices.Concat(members...))
		}
	}
}

// A key only named like a secret (redact.Name), not marked Secret, set through the environment, is answered with its value left out too.
func TestGetValuesLeavesOutAKeyNamedLikeASecret(t *testing.T) {
	const invented = "pw-invented-env-0003"
	s := newSite(t)
	s.contracts = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v5"}}
	s.door.Keys = settings.Keys("app", settings.Key{Name: "sync.password"})
	if !redact.Name("sync.password") {
		t.Fatal("sync.password is not named like a secret")
	}
	t.Setenv(settings.Variable("app", "sync.password"), invented)

	rec := call(t, s.server(nil), http.MethodGet, cli.ValuesPath, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), invented) {
		t.Fatalf("status %d, want 200 and the value left out:\n%s", rec.Code, rec.Body)
	}
	var e struct {
		Data struct {
			Rows []struct {
				Key, Source string
				Value       *string
				Redacted    bool
			}
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	for _, r := range e.Data.Rows {
		if r.Key == "sync.password" {
			if !r.Redacted || r.Value != nil || r.Source != settings.SourceEnvironment {
				t.Fatalf("sync.password = %+v, want it from the environment, its value left out", r)
			}
			return
		}
	}
	t.Fatalf("no sync.password row:\n%s", rec.Body)
}

// GET answers the file as a ConfigFile, the secret hidden, with the version of the bytes on disk.
func TestGetAnswersTheFileWithSecretsHidden(t *testing.T) {
	s := newSite(t)
	f := file(t, call(t, s.server(nil), http.MethodGet, cli.ConfigPath, ""))
	if f.Text != "theme: nord\ntoken: <hidden> # the sync token\n" || f.Version != store.SumOf([]byte(f.Text)) || f.Path != s.path || f.Hidden != settings.Hidden {
		t.Fatalf("got %#v", f)
	}
}

// A PUT asks first, as a change to the system itself, writes nothing until the yes, then writes the text with the secret kept and answers the file again.
func TestPutAsksThenWrites(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	body := put(t, strings.Replace(f.Text, "nord", "dracula", 1), f.Version)
	q := question(t, call(t, h, http.MethodPut, cli.ConfigPath, body))
	if !q.System || q.Action != ask.Settings || q.Style != ask.QuestionTypeName || !strings.Contains(q.Detail, s.path) {
		t.Fatalf("question %#v", q)
	}
	if s.file() != original {
		t.Fatal("written without a yes")
	}
	got := file(t, call(t, h, http.MethodPut, cli.ConfigPath+"?confirm="+q.ID, body))
	want := inForm(t, strings.Replace(original, "nord", "dracula", 1))
	if s.file() != want || got.Version != store.SumOf([]byte(strings.Replace(want, "abc", settings.Hidden, 1))) || strings.Contains(got.Text, "abc") {
		t.Fatalf("file %q, answer %#v", s.file(), got)
	}
}

// The question is never remembered, and the user's never does not silence it, even with Styles and UserStyles both never: the config holds those styles itself.
func TestPutAlwaysAsksAndIsNeverRemembered(t *testing.T) {
	s := newSite(t)
	h := s.server(never)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	body := put(t, f.Text+"background: dark\n", f.Version)
	q := question(t, call(t, h, http.MethodPut, cli.ConfigPath, body))
	file(t, call(t, h, http.MethodPut, cli.ConfigPath+"?confirm="+q.ID+"&remember=yes", body))
	if len(s.remembered) != 0 {
		t.Fatalf("remembered %v", s.remembered)
	}
	// The next PUT asks again.
	f = file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	question(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, f.Text+"# more\n", f.Version)))
	// confirm=remember, v4's old form, is no yes: it asks.
	question(t, call(t, h, http.MethodPut, cli.ConfigPath+"?confirm=remember", put(t, f.Text+"# more\n", f.Version)))
}

// Text the door refuses is answered 400 at its line, without a question, and nothing is written.
func TestPutRefusesBadTextAtItsLineUnasked(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	p := refusal(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, "theme: nord\n  bad: indent\n", f.Version)), http.StatusBadRequest)
	if p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].Line != 2 {
		t.Fatalf("problem %#v", p)
	}
	s.door.Check = func(string, []byte) error { return problem.FailAt(problem.TypeRefused, "", s.path, "line 1: no") }
	p = refusal(t, call(t, s.server(nil), http.MethodPut, cli.ConfigPath, put(t, f.Text, f.Version)), http.StatusBadRequest)
	if p.Detail != "line 1: no" {
		t.Fatalf("problem %#v", p)
	}
	for _, body := range []string{`{"text": "a: b"`, `{"text": "a: b", "version": "", "extra": 1}`, put(t, "theme: x\n", settings.AnyVersion)} {
		refusal(t, call(t, h, http.MethodPut, cli.ConfigPath, body), http.StatusBadRequest)
	}
	if s.file() != original {
		t.Fatal("written")
	}
}

// A PUT on a file that changed since it was read is 409, reason changed, without a question, so a page offers to reload; nothing is written.
func TestPutOnAChangedFileIsAConflict(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	if err := os.WriteFile(s.path, []byte("theme: other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := refusal(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, f.Text, f.Version)), http.StatusConflict)
	if p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged {
		t.Fatalf("problem %#v", p)
	}
	// Changed between the question and the yes: the yes writes nothing.
	f = file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	body := put(t, "theme: mine\n", f.Version)
	q := question(t, call(t, h, http.MethodPut, cli.ConfigPath, body))
	if err := os.WriteFile(s.path, []byte("theme: meanwhile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refusal(t, call(t, h, http.MethodPut, cli.ConfigPath+"?confirm="+q.ID, body), http.StatusConflict)
	if s.file() != "theme: meanwhile\n" {
		t.Fatalf("written over a change: %q", s.file())
	}
}

// A PUT the door refused when serve looked, but would take by the time its handler runs, writes nothing: it was never asked.
func TestPutUnaskedWritesNothingWhenTheFileMovesBack(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	if err := os.WriteFile(s.path, []byte("theme: other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.between = func() { _ = os.WriteFile(s.path, []byte(original), 0o600) }
	p := refusal(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, "theme: mine\n", f.Version)), http.StatusConflict)
	if p.Reason != store.ReasonChanged || s.file() != original {
		t.Fatalf("problem %#v, file %q", p, s.file())
	}
}

// The PUT and the app's `config apply`, which calls the door's Write with AnyVersion, write the same bytes through the same door.
func TestPutAndConfigApplyWriteAlike(t *testing.T) {
	text := "theme: dracula\ntoken: <hidden>\n"
	viaHTTP := newSite(t)
	h := viaHTTP.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	file(t, call(t, h, http.MethodPut, cli.ConfigPath+"?confirm=yes", put(t, text, f.Version)))

	viaCLI := newSite(t)
	if err := viaCLI.door.Write(context.Background(), []byte(text), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if viaHTTP.file() != viaCLI.file() || viaCLI.file() != inForm(t, "theme: dracula\ntoken: abc\n") {
		t.Fatalf("HTTP %q, CLI %q", viaHTTP.file(), viaCLI.file())
	}
}

// From the page, the yes is confirm=<id>, the Question's one-time id: it writes, and remembers nothing.
func TestPutFromThePageWritesWithTheQuestionsID(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, fromPage(t, h, http.MethodGet, cli.ConfigPath, ""))
	body := put(t, strings.Replace(f.Text, "nord", "dracula", 1), f.Version)
	q := question(t, fromPage(t, h, http.MethodPut, cli.ConfigPath, body))
	if s.file() != original {
		t.Fatal("written without a yes")
	}
	file(t, fromPage(t, h, http.MethodPut, cli.ConfigPath+"?confirm="+q.ID+"&remember=yes", body))
	if s.file() != inForm(t, strings.Replace(original, "nord", "dracula", 1)) || len(s.remembered) != 0 {
		t.Fatalf("file %q, remembered %v", s.file(), s.remembered)
	}
}

// A config the door cannot read fails, GET and PUT alike, and a PUT that fails is answered with its failure before any question; nothing is written.
func TestAFailingConfigIsAnsweredWithoutAQuestion(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	if err := os.WriteFile(s.path, []byte("token: aaa\ntoken: bbb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := refusal(t, call(t, h, http.MethodGet, cli.ConfigPath, ""), http.StatusInternalServerError)
	if p.Type != problem.TypeFailed || p.At[0].Line != 2 || strings.Contains(p.Detail, "bbb") {
		t.Fatalf("problem %#v", p)
	}
	// A config path that is a folder cannot be read at all.
	if err := os.Remove(s.path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(s.path, 0o700); err != nil {
		t.Fatal(err)
	}
	if p := refusal(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, "theme: x\n", f.Version)), http.StatusInternalServerError); p.Type != problem.TypeFailed {
		t.Fatalf("problem %#v", p)
	}
}

// onV2 is the one Problem of a failed answer, which must be on envelope/v2 and a problem/v1.
func onV2(t *testing.T, rec *httptest.ResponseRecorder, status int) problem.Problem {
	t.Helper()
	if err := contracts.Validate(envelopeSchema, rec.Body.Bytes()); err != nil {
		t.Fatalf("not on envelope/v2: %v\n%s", err, rec.Body)
	}
	var e struct{ Errors []json.RawMessage }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || len(e.Errors) != 1 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	if err := contracts.Validate(problemSchema, e.Errors[0]); err != nil {
		t.Fatalf("not a problem/v1: %v\n%s", err, e.Errors[0])
	}
	return refusal(t, rec, status)
}

// A text with two problems is refused 400 with two Problems, each at its own line with its own reason, so an editor marks every line.
func TestAPutWithTwoProblemsIsRefusedWithTwo(t *testing.T) {
	s := newSite(t)
	s.door.Schema = "mankit/v3/app-config.schema.json"
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	rec := call(t, h, http.MethodPut, cli.ConfigPath, put(t, "theme: Nord\nconfirm:\n  edit: sometimes\n", f.Version))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if err := contracts.Validate(envelopeSchema, rec.Body.Bytes()); err != nil {
		t.Fatalf("not on envelope/v2: %v\n%s", err, rec.Body)
	}
	var e struct{ Errors []problem.Problem }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || len(e.Errors) != 2 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	for i, want := range []problem.Place{{File: "config.yaml", Line: 1, Path: "/theme"}, {File: "config.yaml", Line: 3, Path: "/confirm/edit"}} {
		p := e.Errors[i]
		if p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0] != want || p.Detail == "" || strings.Contains(p.Detail, "; ") {
			t.Errorf("error %d is %+v, want refused at %+v with its own reason", i, p, want)
		}
	}
	if s.file() != original {
		t.Fatal("written")
	}
}

// A refusal of the door meets problem/v1 on envelope/v2: 400 at its line, its file named config.yaml, never the machine path, and 409 with reason changed.
func TestRefusalsMeetProblemV1OnEnvelopeV2(t *testing.T) {
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))

	p := onV2(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, "theme: nord\n  bad: indent\n", f.Version)), http.StatusBadRequest)
	if p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].Line != 2 || p.At[0].File != "config.yaml" || strings.Contains(p.Detail, s.path) || strings.HasPrefix(p.Detail, "line ") {
		t.Fatalf("problem %#v", p)
	}

	if err := os.WriteFile(s.path, []byte("theme: other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p = onV2(t, call(t, h, http.MethodPut, cli.ConfigPath, put(t, f.Text, f.Version)), http.StatusConflict)
	if p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != "theme: other\n" {
		t.Fatal("written")
	}
}

// Made CLI only on this machine, the PUT refuses 403 with reason cli_only before it asks, and writes nothing; the door's Write, which the app's `config apply` calls, still writes.
func TestPutMadeCLIOnlyRefusesAndTheDoorsWriteStillWrites(t *testing.T) {
	t.Setenv("NW_DESIGNER_COMMAND_CONFIG_APPLY_CLI_ONLY", "true")
	s := newSite(t)
	h := s.server(nil)
	f := file(t, call(t, h, http.MethodGet, cli.ConfigPath, ""))
	body := put(t, strings.Replace(f.Text, "nord", "dracula", 1), f.Version)
	for _, target := range []string{cli.ConfigPath, cli.ConfigPath + "?confirm=yes"} {
		p := onV2(t, call(t, h, http.MethodPut, target, body), http.StatusForbidden)
		if p.Type != problem.TypeRefused || p.Reason != serve.ReasonCLIOnly || !strings.Contains(p.Detail, "NW_DESIGNER_COMMAND_CONFIG_APPLY_CLI_ONLY") {
			t.Fatalf("problem %#v", p)
		}
	}
	if s.file() != original {
		t.Fatalf("written: %q", s.file())
	}
	if err := s.door.Write(context.Background(), []byte("theme: dracula\n"), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if s.file() != inForm(t, "theme: dracula\n") {
		t.Fatalf("config apply wrote %q", s.file())
	}
}

// inForm is bare, a config's keys, as the file the door or a first write makes of it for the app "app": in the Resource form, its keys under spec.
func inForm(t *testing.T, bare string) string {
	t.Helper()
	b, err := configdoc.Wrap([]byte(bare), "app")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// GET /api/config/check answers what `config check -o json` answers (contracts mankit/v5 and mankit/v7 config-check), each secret Hidden as check hides it, and writes nothing;
// a file a newer release moved is refused, 400, in the sentence the CLI gives, naming the app by the folder's product ID.
func TestGetCheckAnswersTheConfigCheck(t *testing.T) {
	for _, on := range []struct{ mankit, envelope string }{{"v5", "v3"}, {"v7", "v4"}} {
		t.Run(on.mankit, func(t *testing.T) {
			s := newSite(t)
			s.contracts = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: on.envelope, Mankit: on.mankit}}
			cli.PlanAs(t, configdoc.Moves{From: "2.43.1", To: "2.45.0",
				Defaults: []configdoc.Changed{{Key: "serve.port", Old: json.Number("5173"), New: json.Number("5174")}},
				Renames: []configdoc.Rename{
					{Key: "token", By: "sync.token", Value: "tok-invented-x1", ByValue: "tok-invented-x2", Conflict: true},
					{Key: "hook.password", By: "hook.secret", Value: "pw-invented-x3"},
				},
			})
			rec := call(t, s.server(nil), http.MethodGet, cli.CheckPath, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
			}
			schema := "mankit/" + on.mankit + "/config-check.schema.json"
			if err := contracts.Validate(schema, rec.Body.Bytes()); err != nil {
				t.Fatalf("not a %s ConfigCheck: %v\n%s", schema, err, rec.Body)
			}
			if body := rec.Body.String(); strings.Contains(body, "invented") {
				t.Fatalf("a secret shows:\n%s", body)
			}
			var got struct {
				Kind string
				Data json.RawMessage
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Kind != cli.CheckKind {
				t.Fatalf("not a ConfigCheck: %v\n%s", err, rec.Body)
			}

			root := &cobra.Command{Use: "app"}
			cli.AddTo(root, serve.App{ID: "app", Version: "1.0.0", Contracts: s.contracts}, s.door.Keys, func() string { return s.path })
			out, err := run(t, root, "config", "check", "-o", "json")
			if err != nil {
				t.Fatalf("config check: %v\n%s", err, out)
			}
			var cliAnswer struct{ Data json.RawMessage }
			if err := json.Unmarshal([]byte(out), &cliAnswer); err != nil {
				t.Fatal(err)
			}
			if string(got.Data) != string(cliAnswer.Data) {
				t.Fatalf("GET answers\n%s\nconfig check -o json answers\n%s", got.Data, cliAnswer.Data)
			}
			if s.file() != original {
				t.Fatalf("check wrote %q", s.file())
			}
		})
	}

	s := newSite(t)
	newer := "apiVersion: naywee/app/config/v1\nkind: Config\nmetadata:\n  id: app\n  contracts: 99.0.0\nspec:\n  theme: nord\n"
	if err := os.WriteFile(s.path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	p := onV2(t, call(t, s.server(nil), http.MethodGet, cli.CheckPath, ""), http.StatusBadRequest)
	if p.Type != problem.TypeRefused || !strings.HasPrefix(p.Detail, "your settings were moved by a newer app (contracts 99.0.0;") || !strings.HasSuffix(p.Detail, "update the app first; nothing was changed") ||
		len(p.At) != 1 || p.At[0].File != "config.yaml" || strings.Contains(p.Detail, s.path) {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != newer {
		t.Fatalf("check wrote %q", s.file())
	}
}

// onV7 is s's server on the mankit/v7 set, whose MigrateReport and MigrateReportList the report routes answer.
func onV7(s *site) http.Handler {
	s.contracts = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v4", Mankit: "v7"}}
	return s.server(nil)
}

// saved is a report migrate kept for the app "app", its name, with a secret's value shown Hidden as migrate keeps it.
// The report routes serve each value as it was kept: hiding a secret is migrate's, which TestPostMigrateHidesSecretsAsCheck checks from the POST to the GET that reads the report back.
func saved(t *testing.T, to string) string {
	t.Helper()
	r := report.Report{App: "app", To: to,
		Moved:    []report.Moved{{From: "token", To: "sync.token", Value: settings.Hidden}},
		Defaults: []report.Default{{Key: "serve.port", Old: "5173", New: "5174", Taken: true}},
		SetByYou: []report.Kept{{Key: "theme", Value: "nord"}},
	}
	dir, err := report.Write(context.Background(), store.App{ID: "app"}, r, []byte("token: tok-invented-before\n"))
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Base(dir)
}

// GET /api/config/reports lists every saved report oldest first and GET /api/config/reports/{name} reads one, each in the contract's flat shape (contracts mankit/v7 migrate-report-list and migrate-report);
// each value comes back as it was kept, and the file before the migrate is never served.
func TestReportsAreListedAndRead(t *testing.T) {
	s := newSite(t)
	h := onV7(s)
	rec := call(t, h, http.MethodGet, cli.ReportsPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v7/migrate-report-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a MigrateReportList: %v\n%s", err, rec.Body)
	}
	var none struct {
		Data struct{ Items []map[string]any }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &none); err != nil || none.Data.Items == nil || len(none.Data.Items) != 0 {
		t.Fatalf("no report is not an empty list: %v\n%s", err, rec.Body)
	}

	first, second := saved(t, "2.46.0"), saved(t, "2.47.0")
	rec = call(t, h, http.MethodGet, cli.ReportsPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v7/migrate-report-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a MigrateReportList: %v\n%s", err, rec.Body)
	}
	var list struct {
		Kind string
		Data struct{ Items []map[string]any }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || list.Kind != cli.MigrateReportListKind || len(list.Data.Items) != 2 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	if list.Data.Items[0]["name"] != first || list.Data.Items[1]["name"] != second || list.Data.Items[1]["to"] != "2.47.0" {
		t.Fatalf("not oldest first by name:\n%s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "invented") {
		t.Fatalf("the file before is served:\n%s", rec.Body)
	}
	// The value as it was kept, Hidden here (see saved); the JSON escapes Hidden's angle brackets, so it is read decoded.
	for _, item := range list.Data.Items {
		moved, _ := item["moved"].([]any)
		if len(moved) != 1 {
			t.Fatalf("moved %v", item["moved"])
		}
		if m, _ := moved[0].(map[string]any); m["value"] != settings.Hidden {
			t.Fatalf("moved is not served as kept: %v", item["moved"])
		}
	}

	rec = call(t, h, http.MethodGet, cli.ReportsPath+"/"+second, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v7/migrate-report.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a MigrateReport: %v\n%s", err, rec.Body)
	}
	var one struct {
		Kind string
		Data map[string]any
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &one); err != nil || one.Kind != cli.MigrateReportKind || one.Data["name"] != second || one.Data["app"] != "app" {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "invented") {
		t.Fatalf("the file before is served:\n%s", rec.Body)
	}
}

// A report whose report.json cannot be read is listed by its name and its problem, the others as usual, and reading it fails, type failed.
func TestAnUnreadableReportIsListedWithItsProblem(t *testing.T) {
	s := newSite(t)
	h := onV7(s)
	broken, fine := saved(t, "2.46.0"), saved(t, "2.47.0")
	dir, err := home.ProductData("app")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, report.Folder, broken, report.JSONFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := call(t, h, http.MethodGet, cli.ReportsPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v7/migrate-report-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a MigrateReportList: %v\n%s", err, rec.Body)
	}
	var list struct {
		Data struct{ Items []map[string]any }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Data.Items) != 2 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	if b := list.Data.Items[0]; b["name"] != broken || b["problem"] == nil || len(b) != 2 {
		t.Fatalf("the broken report is %v, want its name and problem only", b)
	}
	if list.Data.Items[1]["name"] != fine || list.Data.Items[1]["problem"] != nil {
		t.Fatalf("the readable report is %v", list.Data.Items[1])
	}
	if p := refusal(t, call(t, h, http.MethodGet, cli.ReportsPath+"/"+broken, ""), http.StatusInternalServerError); p.Type != problem.TypeFailed {
		t.Fatalf("problem %#v", p)
	}
}

// A report that is not there is not_found, 404, and a name that is not one folder is refused, 400, as report.Read gives them.
func TestAReportNameIsOneFolder(t *testing.T) {
	s := newSite(t)
	h := onV7(s)
	saved(t, "2.47.0")
	if p := refusal(t, call(t, h, http.MethodGet, cli.ReportsPath+"/20261230-101500.000000000-none-2.47.0", ""), http.StatusNotFound); p.Type != problem.TypeNotFound {
		t.Fatalf("problem %#v", p)
	}
	if p := refusal(t, call(t, h, http.MethodGet, cli.ReportsPath+"/x%2F..%2F..%2Fsecret", ""), http.StatusBadRequest); p.Type != problem.TypeRefused {
		t.Fatalf("problem %#v", p)
	}
}
