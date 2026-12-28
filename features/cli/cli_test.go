package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/features/cli"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/routetest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/store"
)

// schema is the contracts mankit/v3 schema every feature answer meets.
const schema = "mankit/v3/feature-list.schema.json"

const token = "s3cret"

var all = []features.Feature{
	{ID: "edit", Title: "Change a design", Covers: "apply and edit"},
	{ID: "export", Title: "Export and import", Covers: "export, import and PDF"},
	{ID: "publishing-events", Title: "Live events", Covers: "the /api/events stream", StartsOff: true, Tier: features.Enterprise},
	{ID: "sync", Title: "Sync designs", Covers: "designs on several machines", StartsOff: true, Tier: features.Enterprise},
}

// world is one machine: the owner's switches, what a license keeps closed, and the last question asked.
type world struct {
	t      *testing.T
	mu     sync.Mutex
	off    []string
	on     []string
	locked []string // the enterprise features no license opens
	writes int      // how many switches were kept
	asked  string   // what the last CLI question said
	app    serve.App
	// between, when set, runs after serve asks a route's ActionFor and before its handler, as another request landing in that gap would.
	between func()
}

func newWorld(t *testing.T) *world {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	return &world{t: t, on: []string{"publishing-events"}, locked: []string{"sync"},
		app: serve.App{ID: "designer", Command: "nw-designer", Title: "Designer", Version: "10.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}}}}
}

// list is the app's feature list over the world's switches, closed by the world's license and by this machine's off variables, read as the list is made.
func (w *world) list() *features.List {
	store := features.Store{
		Off: func() ([]string, error) { w.mu.Lock(); defer w.mu.Unlock(); return slices.Clone(w.off), nil },
		On:  func() ([]string, error) { w.mu.Lock(); defer w.mu.Unlock(); return slices.Clone(w.on), nil },
		Keep: func(id string, off bool) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.writes++
			w.off = slices.DeleteFunc(w.off, func(o string) bool { return o == id })
			w.on = slices.DeleteFunc(w.on, func(o string) bool { return o == id })
			if off {
				w.off = append(w.off, id)
			} else {
				w.on = append(w.on, id)
			}
			return nil
		},
	}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { w.mu.Lock(); defer w.mu.Unlock(); return slices.Clone(w.locked), nil }}
	return features.New(all, store, license, features.EnvOff(all, w.app.FeatureOffVariable))
}

// run runs `feature` words as an app mounts the thing; the question is answered yes only with --yes.
func (w *world) run(words ...string) (string, error) {
	w.t.Helper()
	asked := func(cc *cobra.Command, a ask.Action) error {
		w.asked = a.What
		if f := cc.Flags().Lookup("yes"); f == nil || f.Value.String() != "true" {
			return ask.ErrRefused
		}
		return nil
	}
	root := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cli.Command(w.app, w.list(), asked))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"feature"}, words...))
	err := root.Execute()
	return out.String(), err
}

// server is the app's server with the thing feature mounted by cli.Routes, behind serve's guard with a token of the test's own; styles are the app's Styles and user its UserStyles.
func (w *world) server(styles, user func() (map[ask.Type]ask.Style, error)) http.Handler {
	return w.serverOf(w.list(), styles, user)
}

// serverOf is server over the feature list list.
func (w *world) serverOf(list *features.List, styles, user func() (map[ask.Type]ask.Style, error)) http.Handler {
	w.t.Helper()
	data := w.t.TempDir()
	w.t.Setenv("XDG_DATA_HOME", data)
	tokens := filepath.Join(data, home.Org, home.Folder(w.app.ID), "servers")
	if err := os.MkdirAll(tokens, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokens, "token"), []byte(token+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	routes := cli.Routes(w.app, list)
	for i, rt := range routes {
		if rt.ActionFor != nil {
			routes[i].ActionFor = func(r *http.Request) (ask.Action, bool) {
				a, asks := rt.ActionFor(r)
				if w.between != nil {
					w.between()
				}
				return a, asks
			}
		}
	}
	h, err := w.app.Handler(serve.Site{Routes: routes, Styles: styles, UserStyles: user}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return h
}

// never is the styles of an app whose own routes ask themselves: never, for every type, as e-designer's board sets them.
func never() (map[ask.Type]ask.Style, error) {
	out := map[ask.Type]ask.Style{}
	for _, t := range ask.Types() {
		out[t] = ask.Never
	}
	return out, nil
}

// call is one request to h with the token, as a script sends it.
func call(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7480"+target, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// question is the Question a 428 answers with.
func question(t *testing.T, rec *httptest.ResponseRecorder) (id, detail string) {
	t.Helper()
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("status %d, want 428:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("question/v1/question.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a Question: %v\n%s", err, rec.Body)
	}
	var e struct{ Data struct{ ID, Detail string } }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	return e.Data.ID, e.Data.Detail
}

// refusal is the one Problem of a failed answer, a problem/v1 in the envelope.
func refusal(t *testing.T, rec *httptest.ResponseRecorder, status int) problem.Problem {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status %d, want %d:\n%s", rec.Code, status, rec.Body)
	}
	var e struct{ Errors []problem.Problem }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || len(e.Errors) != 1 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	if e.Errors[0].APIVersion != problem.ReleasedAPIVersion || e.Errors[0].Kind != problem.Kind {
		t.Fatalf("not a problem/v1: %+v", e.Errors[0])
	}
	return e.Errors[0]
}

// states is the data of a FeatureList answer, checked against contracts mankit/v3 feature-list.
func states(t *testing.T, body []byte) []features.State {
	t.Helper()
	if err := contracts.Validate(schema, body); err != nil {
		t.Fatalf("not a FeatureList: %v\n%s", err, body)
	}
	var e struct{ Data []features.State }
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatal(err)
	}
	return e.Data
}

// on is whether id is on in ss.
func on(ss []features.State, id string) bool {
	return ss[slices.IndexFunc(ss, func(s features.State) bool { return s.ID == id })].On
}

// feature list answers every feature as a FeatureList of contracts mankit/v3, the license-closed one by license, and as a table.
func TestListAnswersTheContract(t *testing.T) {
	w := newWorld(t)
	for _, o := range []string{"json", "yaml"} {
		out, err := w.run("list", "-o", o)
		if err != nil {
			t.Fatal(err)
		}
		if o == "json" {
			ss := states(t, []byte(out))
			if len(ss) != len(all)+2 || !on(ss, "edit") || !on(ss, "publishing-events") || ss[3].By != features.License {
				t.Fatalf("states = %+v", ss)
			}
		} else if !bytes.Contains([]byte(out), []byte("kind: FeatureList")) {
			t.Fatalf("yaml:\n%s", out)
		}
	}
	out, err := w.run("list")
	if err != nil || !bytes.Contains([]byte(out), []byte("FEATURE")) || !bytes.Contains([]byte(out), []byte("license")) {
		t.Fatalf("table %v:\n%s", err, out)
	}
}

// mcp, mankit's own enterprise feature, is a row of every app's list though the app names it not (ADR-S24); a license that keeps it closed names it by license, and enable refuses it as feature_locked.
func TestListHoldsMCPAsAnEnterpriseFeature(t *testing.T) {
	w := newWorld(t)
	out, err := w.run("list", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	ss := states(t, []byte(out))
	if i := slices.IndexFunc(ss, func(s features.State) bool { return s.ID == "mcp" }); i < 0 || ss[i].Tier != features.Enterprise || !ss[i].On {
		t.Fatalf("states = %+v, want mcp on, enterprise", ss)
	}
	out, err = w.run("list")
	if err != nil || !regexp.MustCompile(`(?m)^mcp +enterprise +on +`).MatchString(out) {
		t.Fatalf("table %v:\n%s", err, out)
	}
	w.locked = append(w.locked, "mcp")
	if out, err = w.run("list", "-o", "json"); err != nil {
		t.Fatal(err)
	}
	ss = states(t, []byte(out))
	if i := slices.IndexFunc(ss, func(s features.State) bool { return s.ID == "mcp" }); ss[i].On || ss[i].By != features.License {
		t.Fatalf("mcp = %+v, want off by license", ss[i])
	}
	var p *problem.Problem
	if _, err := w.run("enable", "mcp", "--yes"); !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != features.ReasonLocked {
		t.Fatalf("enable mcp: %v", err)
	}
}

// enable and disable ask first, keep nothing without a yes, and with one print the list again.
func TestSwitchAsksThenAnswersTheList(t *testing.T) {
	w := newWorld(t)
	if _, err := w.run("disable", "export"); !errors.Is(err, ask.ErrRefused) || w.writes != 0 {
		t.Fatalf("err %v, writes %d", err, w.writes)
	}
	if w.asked != "switch the feature export off in Designer's config" {
		t.Fatalf("asked %q", w.asked)
	}
	out, err := w.run("disable", "export", "--yes", "-o", "json")
	if err != nil || on(states(t, []byte(out)), "export") {
		t.Fatalf("%v:\n%s", err, out)
	}
	w.asked = ""
	out, err = w.run("enable", "export", "--yes", "-o", "json")
	if err != nil || !on(states(t, []byte(out)), "export") || w.asked != "switch the feature export on in Designer's config" {
		t.Fatalf("%v, asked %q:\n%s", err, w.asked, out)
	}
}

// Switching on a feature a license keeps closed is refused before anything is asked; an unknown id is not_found, naming the features.
func TestSwitchRefusesUnasked(t *testing.T) {
	w := newWorld(t)
	_, err := w.run("enable", "sync", "--yes")
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != features.ReasonLocked || w.asked != "" || w.writes != 0 {
		t.Fatalf("err %v, asked %q, writes %d", err, w.asked, w.writes)
	}
	// Switched on by the owner and still locked, it is answered by license, and refused alike.
	w.on = append(w.on, "sync")
	out, err := w.run("list", "-o", "json")
	if err != nil || states(t, []byte(out))[3].By != features.License {
		t.Fatalf("%v:\n%s", err, out)
	}
	if _, err := w.run("enable", "sync", "--yes"); !errors.As(err, &p) || p.Reason != features.ReasonLocked || w.asked != "" {
		t.Fatalf("err %v, asked %q", err, w.asked)
	}
	_, err = w.run("disable", "nope", "--yes")
	if !errors.As(err, &p) || p.Type != problem.TypeNotFound || w.asked != "" || !bytes.Contains([]byte(p.Detail), []byte("edit, export, publishing-events, sync, mcp, streaming-logs")) {
		t.Fatalf("err %v, asked %q", err, w.asked)
	}
}

// Switching on a feature without the values it needs fails as everywhere a feature misses values: type failed, reason feature_needs_values; nothing is kept.
func TestSwitchOnWithoutItsValuesFails(t *testing.T) {
	w := newWorld(t)
	kept := 0
	store := features.Store{Off: func() ([]string, error) { return []string{"mail"}, nil }, Keep: func(string, bool) error { kept++; return nil }}
	list := features.New([]features.Feature{{ID: "mail", Title: "Mail", Covers: "mail", Needs: []features.Value{{Name: "SMTP_HOST", Purpose: "where mail goes"}}}}, store).
		WithLookup(func(string) bool { return false })
	root := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(cli.Command(w.app, list, func(*cobra.Command, ask.Action) error { return nil }))
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"feature", "enable", "mail", "--yes"})
	var p *problem.Problem
	if err := root.Execute(); !errors.As(err, &p) || p.Type != problem.TypeFailed || p.Reason != features.ReasonNeedsValues || kept != 0 {
		t.Fatalf("err %v, kept %d", err, kept)
	}
}

// Switching on over HTTP without the values the feature needs answers 503, type failed and reason feature_needs_values, as serve answers a feature on but broken; nothing is kept.
func TestHTTPSwitchOnWithoutItsValuesIs503(t *testing.T) {
	w := newWorld(t)
	kept := 0
	store := features.Store{Off: func() ([]string, error) { return []string{"mail"}, nil }, Keep: func(string, bool) error { kept++; return nil }}
	list := features.New([]features.Feature{{ID: "mail", Title: "Mail", Covers: "mail", Needs: []features.Value{{Name: "SMTP_HOST", Purpose: "where mail goes"}}}}, store).
		WithLookup(func(string) bool { return false })
	h := w.serverOf(list, nil, nil)
	if p := refusal(t, call(t, h, http.MethodPost, cli.Path+"/mail/enable?confirm=yes"), http.StatusServiceUnavailable); p.Type != problem.TypeFailed || p.Reason != features.ReasonNeedsValues {
		t.Fatalf("problem = %+v", p)
	}
	if kept != 0 {
		t.Fatalf("kept %d", kept)
	}
}

// GET /api/features is `feature list -o json`, byte for byte.
func TestHTTPListIsTheCLIAnswer(t *testing.T) {
	w := newWorld(t)
	rec := call(t, w.server(nil, nil), http.MethodGet, cli.Path)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	states(t, rec.Body.Bytes())
	out, err := w.run("list", "-o", "json")
	if err != nil || rec.Body.String() != out {
		t.Fatalf("%v\nHTTP:\n%s\nCLI:\n%s", err, rec.Body, out)
	}
}

// POST .../enable and .../disable ask the CLI's question, switch nothing without a yes, and switch on the yes to it, answering the list.
func TestHTTPSwitchAsksAndSwitches(t *testing.T) {
	w := newWorld(t)
	h := w.server(nil, nil)
	for _, c := range []struct {
		verb string
		on   bool
	}{{"disable", false}, {"enable", true}} {
		target := cli.Path + "/export/" + c.verb
		id, detail := question(t, call(t, h, http.MethodPost, target))
		writes := w.writes
		if _, err := w.run(c.verb, "export"); err == nil || detail != w.asked {
			t.Fatalf("HTTP asked %q, the CLI %q", detail, w.asked)
		}
		if w.writes != writes {
			t.Fatal("switched without a yes")
		}
		rec := call(t, h, http.MethodPost, target+"?confirm="+id)
		if rec.Code != http.StatusOK || on(states(t, rec.Body.Bytes()), "export") != c.on {
			t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
		}
	}
	// A script's yes in one call.
	rec := call(t, h, http.MethodPost, cli.Path+"/edit/disable?confirm=yes")
	if rec.Code != http.StatusOK || on(states(t, rec.Body.Bytes()), "edit") {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
}

// A license-closed enable is refused unasked, and an unknown id is not_found unasked; neither switches anything.
func TestHTTPSwitchRefusesUnasked(t *testing.T) {
	w := newWorld(t)
	h := w.server(nil, nil)
	if p := refusal(t, call(t, h, http.MethodPost, cli.Path+"/sync/enable"), http.StatusBadRequest); p.Type != problem.TypeRefused || p.Reason != features.ReasonLocked {
		t.Fatalf("problem = %+v", p)
	}
	if p := refusal(t, call(t, h, http.MethodPost, cli.Path+"/nope/enable"), http.StatusNotFound); p.Type != problem.TypeNotFound {
		t.Fatalf("problem = %+v", p)
	}
	if w.writes != 0 {
		t.Fatalf("writes %d", w.writes)
	}
}

// A license arriving between serve's look at a locked enable and its handler switches nothing: the request was never asked, so it is refused, reason changed, and sending it again asks.
func TestHTTPUnaskedSwitchIsRefusedWhenTheLicenseArrivesMeanwhile(t *testing.T) {
	w := newWorld(t)
	h := w.server(nil, nil)
	w.between = func() { w.mu.Lock(); w.locked = nil; w.mu.Unlock() }
	if p := refusal(t, call(t, h, http.MethodPost, cli.Path+"/sync/enable"), http.StatusBadRequest); p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged {
		t.Fatalf("problem = %+v", p)
	}
	if w.writes != 0 {
		t.Fatalf("switched without a yes: writes %d", w.writes)
	}
	w.between = nil
	question(t, call(t, h, http.MethodPost, cli.Path+"/sync/enable"))
}

// The switches are Gated: serve asks them by UserStyles, never by Styles, so an app whose Styles say Never, as its own routes ask themselves, still has them asked;
// forgetting UserStyles asks in every default, and the user's own never, handed to UserStyles, is still theirs.
func TestHTTPGatedAsksWhenStylesSayNever(t *testing.T) {
	w := newWorld(t)
	question(t, call(t, w.server(never, nil), http.MethodPost, cli.Path+"/export/disable"))
	if w.writes != 0 {
		t.Fatal("switched without a yes")
	}
	rec := call(t, w.server(never, never), http.MethodPost, cli.Path+"/export/disable")
	if rec.Code != http.StatusOK || w.writes != 1 {
		t.Fatalf("status %d, writes %d:\n%s", rec.Code, w.writes, rec.Body)
	}
	// Styles alone never lowers a Gated question.
	question(t, call(t, w.server(never, nil), http.MethodPost, cli.Path+"/export/enable"))
	if w.writes != 1 {
		t.Fatal("switched without a yes")
	}
}

// A read cannot be Gated: serve refuses it at start.
func TestGatedReadIsRefused(t *testing.T) {
	w := newWorld(t)
	w.server(nil, nil)
	_, err := w.app.Handler(serve.Site{Routes: []serve.Route{{Pattern: "GET /api/x", Gated: true, Handler: func(http.ResponseWriter, *http.Request) {}}}}, nil)
	if err == nil {
		t.Fatal("a Gated read was taken")
	}
}

// Each route's Command is the feature command it runs, so the CLI-only variable built from it names that command.
func TestRouteCommandsAreTheCLICommands(t *testing.T) {
	w := newWorld(t)
	root := &cobra.Command{Use: "nw-designer"}
	root.AddCommand(cli.Command(w.app, w.list(), nil))
	routetest.Commands(t, root, cli.Routes(w.app, w.list()))
}

// A feature this machine switched off is answered by env, and switching it on is refused before anything is asked, naming the variable; switching it off still asks and switches (ADR-E9).
func TestSwitchOnRefusedWhileTheVariableIsSet(t *testing.T) {
	t.Setenv("NW_DESIGNER_FEATURE_EXPORT_OFF", "true")
	w := newWorld(t)
	out, err := w.run("list", "-o", "json")
	if err != nil || states(t, []byte(out))[1].By != features.Env {
		t.Fatalf("%v:\n%s", err, out)
	}
	_, err = w.run("enable", "export", "--yes")
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != features.ReasonEnvOff || !strings.Contains(p.Detail, "NW_DESIGNER_FEATURE_EXPORT_OFF") || w.asked != "" || w.writes != 0 {
		t.Fatalf("err %v, asked %q, writes %d", err, w.asked, w.writes)
	}
	if _, err := w.run("disable", "export", "--yes"); err != nil || w.writes != 1 {
		t.Fatalf("disable: %v, writes %d", err, w.writes)
	}
}

// Over HTTP the list answers by env, so a page greys the switch, and enable is refused unasked, naming the variable.
func TestHTTPSwitchOnRefusedWhileTheVariableIsSet(t *testing.T) {
	t.Setenv("NW_DESIGNER_FEATURE_EXPORT_OFF", "true")
	w := newWorld(t)
	h := w.server(nil, nil)
	if rec := call(t, h, http.MethodGet, cli.Path); rec.Code != http.StatusOK || states(t, rec.Body.Bytes())[1].By != features.Env {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	p := refusal(t, call(t, h, http.MethodPost, cli.Path+"/export/enable"), http.StatusBadRequest)
	if p.Type != problem.TypeRefused || p.Reason != features.ReasonEnvOff || !strings.Contains(p.Detail, "NW_DESIGNER_FEATURE_EXPORT_OFF") || w.writes != 0 {
		t.Fatalf("problem = %+v, writes %d", p, w.writes)
	}
}

// A feature another lock keeps closed is refused as a license-closed one is, unasked, reason feature_locked, naming the lock.
func TestSwitchOnRefusedWhileALockCloses(t *testing.T) {
	w := newWorld(t)
	build := features.Closer{By: "build", Lock: true, Closed: func() ([]string, error) { return []string{"export"}, nil }}
	h := w.serverOf(features.New(all, features.Store{Off: func() ([]string, error) { return nil, nil }, On: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { w.writes++; return nil }}, build), nil, nil)
	p := refusal(t, call(t, h, http.MethodPost, cli.Path+"/export/enable"), http.StatusBadRequest)
	if p.Type != problem.TypeRefused || p.Reason != features.ReasonLocked || !strings.Contains(p.Detail, "locked by build") || w.writes != 0 {
		t.Fatalf("problem = %+v, writes %d", p, w.writes)
	}
}

// On envelope/v3 the list names the variable of a feature off by env (mankit/v4 feature-list); the released contract answers mankit/v3's, without it.
func TestHTTPListOnEnvelopeV3NamesTheVariable(t *testing.T) {
	t.Setenv("NW_DESIGNER_FEATURE_EXPORT_OFF", "true")
	w := newWorld(t)
	w.app.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}
	h := w.server(nil, nil)
	for _, c := range []struct{ contract, schema, variable string }{
		{"v2", "mankit/v4/feature-list.schema.json", "NW_DESIGNER_FEATURE_EXPORT_OFF"},
		{"v1", "mankit/v3/feature-list.schema.json", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7480"+cli.Path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(serve.ContractHeader, c.contract)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if err := contracts.Validate(c.schema, rec.Body.Bytes()); err != nil {
			t.Fatalf("contract %s: %v\n%s", c.contract, err, rec.Body)
		}
		var e struct{ Data []features.State }
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if e.Data[1].ID != "export" || e.Data[1].Variable != c.variable || e.Data[0].Variable != "" {
			t.Fatalf("contract %s: %+v", c.contract, e.Data)
		}
	}
}

// On a contract that declares mankit/v5 the list of an app with a pro feature meets mankit/v5 feature-list, the pro feature locked by the license.
func TestHTTPListWithAProFeatureMeetsMankitV5(t *testing.T) {
	w := newWorld(t)
	w.app = serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"export"}, nil }}
	h := w.serverOf(features.New(tiered, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, license), nil, nil)
	rec := call(t, h, http.MethodGet, cli.Path)
	if err := contracts.Validate("mankit/v5/feature-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a mankit/v5 FeatureList: %v\n%s", err, rec.Body)
	}
	var e struct{ Data []features.State }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if e.Data[1].ID != "export" || e.Data[1].Tier != features.Pro || e.Data[1].On || e.Data[1].By != features.License {
		t.Fatalf("data = %+v", e.Data)
	}
}

// An app with no contract on mankit/v5 cannot list a pro feature, as only mankit/v5's FeatureList has a pro tier: feature list, a switch and serve refuse it, naming the feature; one contract on Mankit v5 takes it.
func TestAProFeatureNeedsAContractOnMankitV5(t *testing.T) {
	newWorld(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	app := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v3"}}}
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}}
	list := features.New(tiered, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }})
	says := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "the feature export is pro") && strings.Contains(err.Error(), "no contract of the app answers mankit/v5")
	}
	for _, words := range [][]string{{"list"}, {"disable", "export", "--yes"}} {
		root := &cobra.Command{Use: "acme-app", SilenceUsage: true, SilenceErrors: true}
		root.AddCommand(cli.Command(app, list, func(*cobra.Command, ask.Action) error { return nil }))
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(append([]string{"feature"}, words...))
		if err := root.Execute(); !says(err) {
			t.Fatalf("feature %v: got %v", words, err)
		}
	}
	if _, err := app.Handler(serve.Site{Features: list}, nil); !says(err) {
		t.Fatalf("serve: got %v", err)
	}
	app.Contracts = append(app.Contracts, serve.Contract{Version: "v2", Org: "naywee", Envelope: "v3", Mankit: "v5"})
	if err := app.CheckFeatures(list); err != nil {
		t.Fatal(err)
	}
	// A contract on mankit/v6 answers mankit/v5's FeatureList, pro tier and all.
	app.Contracts = []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v3"}, {Version: "v2", Org: "naywee", Envelope: "v3", Mankit: "v6"}}
	if err := app.CheckFeatures(list); err != nil {
		t.Fatal(err)
	}
}

// An app answering mankit/v4, mankit/v5 and mankit/v6 lists a pro feature: a reader of the v4 contract gets the list without it, meeting mankit/v4 feature-list, and one of the v5 contract gets it,
// as does one of the v6 contract, whose FeatureList is mankit/v5's (mankit/v6 holds only ConfigList), and one of a contract on envelope/v4, where mankit's answers stay mankit/v5's on envelope/v3; the license gates it either way.
func TestAnOlderContractListsNoProFeature(t *testing.T) {
	w := newWorld(t)
	w.app = serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v3"}, {Version: "v2", Org: "naywee", Envelope: "v3", Mankit: "v5"}, {Version: "v3", Org: "naywee", Envelope: "v3", Mankit: "v6"}, {Version: "v4", Org: "naywee", Envelope: "v4"}}}
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"export"}, nil }}
	list := features.New(tiered, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, license)
	h := w.serverOf(list, nil, nil)
	for _, c := range []struct {
		contract, schema string
		pro              bool
	}{{"v1", "mankit/v4/feature-list.schema.json", false}, {"v2", "mankit/v5/feature-list.schema.json", true}, {"v3", "mankit/v5/feature-list.schema.json", true}, {"v4", "mankit/v5/feature-list.schema.json", true}} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7480"+cli.Path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(serve.ContractHeader, c.contract)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if err := contracts.Validate(c.schema, rec.Body.Bytes()); err != nil {
			t.Fatalf("contract %s: not %s: %v\n%s", c.contract, c.schema, err, rec.Body)
		}
		var e struct{ Data []features.State }
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(e.Data, func(s features.State) bool { return s.ID == "export" }); got != c.pro {
			t.Fatalf("contract %s lists export: %v, want %v: %+v", c.contract, got, c.pro, e.Data)
		}
	}
	if on, _ := list.On("export"); on {
		t.Fatal("export is open with no license")
	}
}
