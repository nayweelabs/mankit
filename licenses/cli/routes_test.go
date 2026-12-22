package cli_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/licenses"
	"go.naywee.com/mankit/v5/licenses/cli"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/store"
)

const token = "s3cret"

// server is the app's server with the thing license mounted by cli.Routes, behind serve's guard with a token of the test's own.
func (w *world) server() http.Handler {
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
	c, list := w.door()
	routes := cli.Routes(c, list)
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
	h, err := w.app.Handler(serve.Site{Routes: routes}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return h
}

// call is one request to h with the token, as a script sends it, with body as JSON when there is one.
func call(t *testing.T, h http.Handler, method, target string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7480"+target, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
	var e struct {
		Data struct{ ID, Detail string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	return e.Data.ID, e.Data.Detail
}

// refusal is the one Problem of a failed answer, checked against problem/v1 through the envelope.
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

// The door's GET is the CLI's `license show -o json`, byte for byte, for free, trial and licensed, and a LicenseShow of contracts mankit/v3.
func TestHTTPShowIsTheCLIAnswer(t *testing.T) {
	for _, c := range []struct {
		name  string
		put   func(*world)
		state string
	}{
		{"free", func(*world) {}, licenses.StateFree},
		{"trial", func(w *world) { w.note("2026-12-03") }, licenses.StateTrial},
		{"licensed", func(w *world) { w.putOrg(w.license([]string{"publishing-events"}, "2026-11-06", "2027-11-06")) }, licenses.StateLicensed},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "2026-12-07")
			c.put(w)
			rec := call(t, w.server(), http.MethodGet, cli.Path, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
			}
			if err := contracts.Validate(schema, rec.Body.Bytes()); err != nil {
				t.Fatalf("not a LicenseShow answer: %v\n%s", err, rec.Body)
			}
			out, err := w.run("show", "-o", "json")
			if err != nil {
				t.Fatal(err)
			}
			if rec.Body.String() != out {
				t.Fatalf("HTTP:\n%s\nCLI:\n%s", rec.Body, out)
			}
			if s := w.show(); s.State != c.state {
				t.Fatalf("state %s, want %s", s.State, c.state)
			}
		})
	}
}

// GET .../licenses and .../licenses/{id} are the CLI's `license list -o json` and `license show <id> -o json`, byte for byte, a LicenseList and a License of contracts mankit/v3; an id with no license is a problem/v1 not_found.
func TestHTTPListAndShowIDAreTheCLIAnswers(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	w.putOrg(w.license([]string{"publishing-events"}, "2026-11-06", "2027-11-06"))
	w.putApp(w.licenseOf("ada-2026", "Ada", []string{"sync"}, "2026-01-01", "2027-11-06"))
	w.write(filepath.Join(w.appDir(), "licenses", "junk.license"), []byte("garbage"))
	h := w.server()
	for target, c := range map[string]struct {
		schema string
		words  []string
	}{
		cli.ListPath:                {listSchema, []string{"list"}},
		cli.ListPath + "/acme-2026": {licenseSchema, []string{"show", "acme-2026"}},
		cli.ListPath + "/ada-2026":  {licenseSchema, []string{"show", "ada-2026"}},
	} {
		rec := call(t, h, http.MethodGet, target, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d:\n%s", target, rec.Code, rec.Body)
		}
		if err := contracts.Validate(c.schema, rec.Body.Bytes()); err != nil {
			t.Fatalf("%s: %v\n%s", target, err, rec.Body)
		}
		if out := w.mustRun(append(c.words, "-o", "json")...); rec.Body.String() != out {
			t.Fatalf("%s: HTTP:\n%s\nCLI:\n%s", target, rec.Body, out)
		}
	}
	if p := refusal(t, call(t, h, http.MethodGet, cli.ListPath+"/nobody", nil), http.StatusNotFound); p.Type != problem.TypeNotFound {
		t.Fatalf("problem = %+v", p)
	}
	if p := refusal(t, call(t, h, http.MethodGet, cli.ListPath+"/junk", nil), http.StatusBadRequest); p.Type != problem.TypeRefused {
		t.Fatalf("problem = %+v", p)
	}
}

// The CLI's refusal of show <id> and the HTTP refusal of the same id carry the same problem, for a file in the app's folder and in the org's.
func TestHTTPAndCLIRefuseAnIDAlike(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	w.write(filepath.Join(w.appDir(), "licenses", "junk.license"), []byte("garbage"))
	w.write(filepath.Join(w.org, "licenses", "broken.license"), []byte(`{"metadata":{}}`))
	h := w.server()
	for _, id := range []string{"junk", "broken"} {
		_, err := w.run("show", id, "-o", "json")
		var cp *problem.Problem
		if !errors.As(err, &cp) || cp.Type != problem.TypeRefused {
			t.Fatalf("show %s: %v", id, err)
		}
		hp := refusal(t, call(t, h, http.MethodGet, cli.ListPath+"/"+id, nil), http.StatusBadRequest)
		if hp.Type != cp.Type || hp.Reason != cp.Reason || hp.Detail != cp.Detail || !reflect.DeepEqual(hp.At, cp.At) {
			t.Fatalf("%s: HTTP %+v, CLI %+v", id, hp, *cp)
		}
	}
}

// POST keeps nothing without a yes, asks the CLI's question, and keeps the license on the yes to it, or on a script's confirm=yes; org=true is --org.
func TestHTTPAddAsksAndKeeps(t *testing.T) {
	for _, c := range []struct {
		query string
		flags []string
		kept  func(w *world) string
	}{
		{"", nil, func(w *world) string { return filepath.Join(w.appDir(), "licenses", "acme-2026.license") }},
		{"?org=true", []string{"--org"}, func(w *world) string { return filepath.Join(w.org, "licenses", "acme-2026.license") }},
	} {
		w := newWorld(t, "2026-11-19")
		h := w.server()
		raw := w.license([]string{"sync"}, "2026-11-06", "2027-11-06")
		sep := "?"
		if c.query != "" {
			sep = "&"
		}
		id, detail := question(t, call(t, h, http.MethodPost, cli.ListPath+c.query, raw))
		if _, err := os.Stat(c.kept(w)); !os.IsNotExist(err) {
			t.Fatal("kept without a yes")
		}
		if _, err := w.run(append([]string{"add", w.file(raw)}, c.flags...)...); err == nil || detail != w.asked {
			t.Fatalf("HTTP asked %q, the CLI %q", detail, w.asked)
		}
		rec := call(t, h, http.MethodPost, cli.ListPath+c.query+sep+"confirm="+id, raw)
		if rec.Code != http.StatusOK || contracts.Validate(schema, rec.Body.Bytes()) != nil {
			t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
		}
		if got, err := os.ReadFile(c.kept(w)); err != nil || !bytes.Equal(got, raw) {
			t.Fatalf("kept %q, %v", got, err)
		}
		if s := w.show(); s.State != licenses.StateLicensed || !w.list().Licenses[0].Active {
			t.Fatalf("show = %+v", s)
		}
		// A script's yes in one call keeps a license of the same id that replaces it.
		longer := w.license([]string{"sync"}, "2026-11-06", "2028-11-06")
		if rec := call(t, h, http.MethodPost, cli.ListPath+c.query+sep+"confirm=yes", longer); rec.Code != http.StatusOK {
			t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
		}
		if got, _ := os.ReadFile(c.kept(w)); !bytes.Equal(got, longer) {
			t.Fatal("the license was not replaced")
		}
	}
}

// A body that is no license file, or a file the app does not take, is refused without a question and keeps nothing.
func TestHTTPAddRefusesWhatItCannotTake(t *testing.T) {
	w := newWorld(t, "2026-11-19")
	h := w.server()
	for name, c := range map[string]struct {
		body   []byte
		reason string
	}{
		"an empty body":              {nil, licenses.ReasonUnreadable},
		"JSON that is not a license": {[]byte(`{"hello": "world"}`), licenses.ReasonUnreadable},
		"an old trial":               {w.old(oldPersonTrial), licenses.ReasonUnreadable},
		"an old org license":         {w.old(oldOrg), licenses.ReasonUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			for _, confirm := range []string{"", "?confirm=yes", "?org=true&confirm=yes"} {
				p := refusal(t, call(t, h, http.MethodPost, cli.ListPath+confirm, c.body), http.StatusBadRequest)
				if p.Type != problem.TypeRefused || p.Reason != c.reason {
					t.Fatalf("%q: %+v, want refused %s", confirm, p, c.reason)
				}
			}
			for _, d := range []string{filepath.Join(w.org, "licenses"), filepath.Join(w.appDir(), "licenses")} {
				if _, err := os.Stat(d); !os.IsNotExist(err) {
					t.Fatal("kept a refused file")
				}
			}
		})
	}
	// A body that is not JSON is refused by serve's guard.
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7480"+cli.ListPath+"?confirm=yes", bytes.NewReader([]byte("not json")))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if p := refusal(t, rec, http.StatusUnsupportedMediaType); p.Reason != serve.ReasonNotJSON {
		t.Fatalf("%+v", p)
	}
}

// POST .../{id}/use asks the CLI's question and makes the license active on the yes; a license not there is not_found and one refused is refused, unasked.
func TestHTTPUseAsksAndChooses(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	w.putOrg(w.license([]string{"publishing-events"}, "2026-11-06", "2027-11-06"))
	w.putApp(w.licenseOf("ada-2026", "Ada", []string{"sync"}, "2026-01-01", "2027-11-06"))
	w.putApp([]byte(`{"metadata":{"id":"broken"}}`))
	h := w.server()
	use := cli.ListPath + "/ada-2026/use"
	id, detail := question(t, call(t, h, http.MethodPost, use, nil))
	if l := w.list(); l.Licenses[0].Active {
		t.Fatalf("chose without a yes: %+v", l.Licenses)
	}
	if _, err := w.run("use", "ada-2026"); err == nil || detail != w.asked {
		t.Fatalf("HTTP asked %q, the CLI %q", detail, w.asked)
	}
	rec := call(t, h, http.MethodPost, use+"?confirm="+id, nil)
	if rec.Code != http.StatusOK || contracts.Validate(schema, rec.Body.Bytes()) != nil {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if l := w.list(); !l.Licenses[0].Active || l.Licenses[0].ID != "ada-2026" {
		t.Fatalf("list = %+v", l.Licenses)
	}
	for target, want := range map[string]int{cli.ListPath + "/nobody/use": http.StatusNotFound, cli.ListPath + "/broken/use": http.StatusBadRequest} {
		for _, confirm := range []string{"", "?confirm=yes"} {
			refusal(t, call(t, h, http.MethodPost, target+confirm, nil), want)
		}
	}
	if l := w.list(); !l.Licenses[0].Active {
		t.Fatalf("the choice changed: %+v", l.Licenses)
	}
}

// DELETE .../{id} asks the CLI's question, takes the license away on the yes and leaves the trial; a license not there is not_found, unasked.
func TestHTTPRemoveAsksAndLeavesTheTrial(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	w.putOrg(w.license([]string{"publishing-events"}, "2026-11-06", "2027-11-06"))
	w.note("2026-12-03")
	h := w.server()
	target := cli.ListPath + "/acme-2026"
	id, detail := question(t, call(t, h, http.MethodDelete, target, nil))
	if s := w.show(); s.State != licenses.StateLicensed {
		t.Fatalf("removed without a yes: %+v", s)
	}
	if _, err := w.run("remove", "acme-2026"); err == nil || detail != w.asked {
		t.Fatalf("HTTP asked %q, the CLI %q", detail, w.asked)
	}
	rec := call(t, h, http.MethodDelete, target+"?confirm="+id, nil)
	if rec.Code != http.StatusOK || contracts.Validate(schema, rec.Body.Bytes()) != nil {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if s := w.show(); s.State != licenses.StateTrial || len(w.list().Licenses) != 0 || s.Trial == nil {
		t.Fatalf("show = %+v", s)
	}
	for _, confirm := range []string{"", "?confirm=yes"} {
		if p := refusal(t, call(t, h, http.MethodDelete, target+confirm, nil), http.StatusNotFound); p.Type != problem.TypeNotFound {
			t.Fatalf("%q: %+v", confirm, p)
		}
	}
}

// A failure that is not a refusal or a missing license, here a config folder that cannot be found, still asks, and a script's yes is answered with the error: nothing is kept or removed.
func TestHTTPChangeWithAnotherFailureWritesNothing(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	kept := w.license([]string{"publishing-events"}, "2026-11-06", "2027-11-06")
	w.putOrg(kept)
	h := w.server()
	file := filepath.Join(w.org, "licenses", "acme-2026.license")
	config := os.Getenv("XDG_CONFIG_HOME")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	for _, c := range []struct{ method, target string }{{http.MethodPost, cli.ListPath}, {http.MethodPost, cli.ListPath + "/acme-2026/use"}, {http.MethodDelete, cli.ListPath + "/acme-2026"}} {
		body := []byte(nil)
		if c.target == cli.ListPath {
			body = w.perpetual()
		}
		question(t, call(t, h, c.method, c.target, body))
		if p := refusal(t, call(t, h, c.method, c.target+"?confirm=yes", body), http.StatusInternalServerError); p.Type == problem.TypeRefused || p.Type == problem.TypeNotFound {
			t.Fatalf("%s %s: %+v", c.method, c.target, p)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", config)
	if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, kept) {
		t.Fatalf("the license changed: %q, %v", got, err)
	}
}

// A license arriving between serve's look at a use or remove of a license not there and the handler changes nothing: the request was never asked, so it is refused, reason changed, and sending it again asks.
func TestHTTPUnaskedChangeIsRefusedWhenTheLicenseArrivesMeanwhile(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	w.putOrg(w.license([]string{"publishing-events"}, "2026-11-06", "2027-11-06"))
	h := w.server()
	ada := w.licenseOf("ada-2026", "Ada", []string{"sync"}, "2026-01-01", "2027-11-06")
	for _, c := range []struct{ method, target string }{{http.MethodPost, cli.ListPath + "/ada-2026/use"}, {http.MethodDelete, cli.ListPath + "/ada-2026"}} {
		w.between = func() { w.putApp(ada) }
		if p := refusal(t, call(t, h, c.method, c.target, nil), http.StatusBadRequest); p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged {
			t.Fatalf("%s %s: %+v", c.method, c.target, p)
		}
		w.between = nil
		l := w.list()
		if len(l.Licenses) != 2 {
			t.Fatalf("%s %s removed without a yes: %+v", c.method, c.target, l.Licenses)
		}
		for _, f := range l.Licenses {
			if f.ID == "ada-2026" && f.Active {
				t.Fatalf("%s %s chose without a yes: %+v", c.method, c.target, l.Licenses)
			}
		}
		question(t, call(t, h, c.method, c.target, nil))
		if err := os.Remove(filepath.Join(w.appDir(), "licenses", "ada-2026.license")); err != nil {
			t.Fatal(err)
		}
	}
}

// A license file refused when serve looks at an add and accepted by the time the handler reads it is kept by nothing: the request was never asked, so it is refused, reason changed, and sending it again asks.
func TestHTTPUnaskedAddIsRefusedWhenTheFileIsAcceptedMeanwhile(t *testing.T) {
	w := newWorld(t, "2026-12-07")
	h := w.server()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w.keys["late-2026"] = priv
	raw := w.signed(licenses.License{ID: "late-2026", For: "Ada", Kind: licenses.KindLicense, Products: map[string][]string{"designer": {"sync"}}, Issued: day("2026-11-06"), Until: day("2027-11-06"), KeyID: "late-2026"})
	w.between = func() { w.trust.Prod["late-2026"] = pub }
	if p := refusal(t, call(t, h, http.MethodPost, cli.ListPath, raw), http.StatusBadRequest); p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged {
		t.Fatalf("%+v", p)
	}
	w.between = nil
	for _, d := range []string{filepath.Join(w.org, "licenses"), filepath.Join(w.appDir(), "licenses")} {
		if _, err := os.Stat(filepath.Join(d, "late-2026.license")); !os.IsNotExist(err) {
			t.Fatal("kept without a yes")
		}
	}
	question(t, call(t, h, http.MethodPost, cli.ListPath, raw))
}

// On envelope/v3 license show names the variable of a feature off by env (mankit/v4 license-show, and mankit/v5's for a contract that declares it); the released contract answers mankit/v3's, without it.
func TestHTTPShowOnEnvelopeV3NamesTheVariable(t *testing.T) {
	t.Setenv("NW_DESIGNER_FEATURE_EDIT_OFF", "true")
	w := newWorld(t, "2026-12-07")
	w.app.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}, {Version: "v3", Org: "naywee", Envelope: "v3", Mankit: "v5"}}
	h := w.server()
	for _, c := range []struct{ contract, schema, variable string }{
		{"v3", "mankit/v5/license-show.schema.json", "NW_DESIGNER_FEATURE_EDIT_OFF"},
		{"v2", "mankit/v4/license-show.schema.json", "NW_DESIGNER_FEATURE_EDIT_OFF"},
		{"v1", "mankit/v3/license-show.schema.json", ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7480"+cli.Path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(serve.ContractHeader, c.contract)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if err := contracts.Validate(c.schema, rec.Body.Bytes()); err != nil {
			t.Fatalf("contract %s: %v\n%s", c.contract, err, rec.Body)
		}
		var e struct{ Data licenses.Show }
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		f := e.Data.Features[0]
		if f.ID != "edit" || f.By != features.Env || f.Variable != c.variable || e.Data.Features[1].Variable != "" {
			t.Fatalf("contract %s: %+v", c.contract, e.Data.Features)
		}
	}
}
