package cli_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings/cli"
)

// valueRow is one row of a ConfigList answer, as mankit/v7 writes it.
type valueRow struct {
	Key, Source, Default string
	Set                  bool
	IsDefault            *bool
}

// valueRows is the rows of a 200 ConfigList answer.
func valueRows(t *testing.T, body []byte) (string, []valueRow) {
	t.Helper()
	var e struct {
		Kind string
		Data struct {
			File string
			Rows []valueRow
		}
	}
	if err := json.Unmarshal(body, &e); err != nil || e.Kind != cli.ListKind {
		t.Fatalf("not a ConfigList: %v\n%s", err, body)
	}
	return e.Data.File, e.Data.Rows
}

// GET /api/config/values on mankit/v7 says of each row whether it is default (isDefault, D1135), false as well as true: background, which the file does not hold, is; theme, which it holds at another value than its default, is not, as it is set by you.
func TestGetValuesOnMankitV7SaysWhichKeysAreDefault(t *testing.T) {
	s := newSite(t)
	h := onV7(s)
	rec := call(t, h, http.MethodGet, cli.ValuesPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	_, rows := valueRows(t, rec.Body.Bytes())
	got := map[string]bool{}
	for _, r := range rows {
		if r.IsDefault == nil {
			t.Fatalf("%s has no isDefault:\n%s", r.Key, rec.Body)
		}
		got[r.Key] = *r.IsDefault
	}
	if got["theme"] || !got["background"] {
		t.Errorf("is default %v, want background and not theme", got)
	}
}

// GET /api/config/values on mankit/v6, which Designer's app/v8 and v9 serve, says each row's isDefault as v7 does, false as well as true, and meets contracts mankit/v6 config-list.
func TestGetValuesOnMankitV6SaysWhichKeysAreDefault(t *testing.T) {
	s := newSite(t)
	s.contracts = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v6"}}
	rec := call(t, s.server(nil), http.MethodGet, cli.ValuesPath, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v6/config-list.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a mankit/v6 ConfigList: %v\n%s", err, rec.Body)
	}
	_, rows := valueRows(t, rec.Body.Bytes())
	got := map[string]bool{}
	for _, r := range rows {
		if r.IsDefault == nil {
			t.Fatalf("%s has no isDefault:\n%s", r.Key, rec.Body)
		}
		got[r.Key] = *r.IsDefault
	}
	if got["theme"] || !got["background"] {
		t.Errorf("is default %v, want background and not theme", got)
	}
}

// PUT and DELETE /api/config/values/{key} put a key back to its default as config set <key> "" does: asked first, as a change to the system itself, nothing written before the yes, and then answered with the key's row as config values gives it.
func TestResetAsksThenPutsTheKeyBackToItsDefault(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		s := newSite(t)
		h := onV7(s)
		target := strings.Replace(cli.ResetPath, "{key}", "theme", 1)
		q := question(t, call(t, h, method, target, ""))
		if !q.System || q.Action != ask.Settings || !strings.Contains(q.Detail, "theme") {
			t.Fatalf("%s: question %#v", method, q)
		}
		if s.file() != original {
			t.Fatalf("%s: written without a yes:\n%s", method, s.file())
		}
		rec := call(t, h, method, target+"?confirm="+q.ID, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d:\n%s", method, rec.Code, rec.Body)
		}
		file, rows := valueRows(t, rec.Body.Bytes())
		if file != s.path || len(rows) != 1 || rows[0].Key != "theme" || rows[0].Set || rows[0].IsDefault == nil || !*rows[0].IsDefault || rows[0].Source != "default" {
			t.Fatalf("%s: answer %+v from %s", method, rows, file)
		}
		if got := s.file(); strings.Contains(got, "theme") || !strings.Contains(got, "token: abc") {
			t.Errorf("%s: file after the reset:\n%s", method, got)
		}
	}
}

// A key the config does not have is not_found, and a read-only one refused, before any question, and nothing is written; a request sent without a question writes nothing either.
func TestResetRefusesAKeyItCannotPutBack(t *testing.T) {
	s := newSite(t)
	h := onV7(s)
	if p := refusal(t, call(t, h, http.MethodPut, strings.Replace(cli.ResetPath, "{key}", "nothing.here", 1), ""), http.StatusNotFound); p.Type != problem.TypeNotFound {
		t.Errorf("unknown key: %+v", p)
	}
	if p := refusal(t, call(t, h, http.MethodDelete, strings.Replace(cli.ResetPath, "{key}", "commands", 1), ""), http.StatusBadRequest); p.Type != problem.TypeRefused {
		t.Errorf("read-only key: %+v", p)
	}
	if s.file() != original {
		t.Fatalf("written:\n%s", s.file())
	}
}
