package prefs_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/routetest"
	"go.naywee.com/mankit/v5/prefs"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	settingscli "go.naywee.com/mankit/v5/settings/cli"
)

const token = "s3cret"

var app = serve.App{ID: "designer", Command: "nw-designer", Title: "Designer", Version: "11.0.0", Contracts: []serve.Contract{{Version: "v3", Envelope: "v2"}}}

// served is prefs over a config.yaml of the test's own, behind serve's guard: the options, the handler and the config's path.
func served(t *testing.T) (prefs.Options, http.Handler, string) {
	t.Helper()
	data := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	tokens := filepath.Join(data, home.Org, home.Folder(app.ID), "servers")
	if err := os.MkdirAll(tokens, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokens, "token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "config.yaml")
	o := prefs.Options{App: app, Config: func() string { return config }, Types: []ask.Type{ask.Edit, ask.Delete}, System: []ask.Type{ask.Delete},
		Asker: prefs.Asker{Config: func() string { return config }},
		Extra: func() []prefs.Location {
			return []prefs.Location{{Key: "token", Label: "The server's token", Path: filepath.Join(tokens, "token"), Note: "its path only"}}
		}}
	h, err := app.Handler(serve.Site{Routes: prefs.Routes(o)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return o, h, config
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

// answer checks rec is a 200 answer meeting schema and returns its data.
func answer[T any](t *testing.T, rec *httptest.ResponseRecorder, schema string) T {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if err := contracts.Validate(schema, rec.Body.Bytes()); err != nil {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	var e struct{ Data T }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	return e.Data
}

// GET /api/confirm and GET /api/locations answer as confirm list and location list do, with each type's default and system style, and each place's key.
func TestTheGetsAnswerAsTheCLI(t *testing.T) {
	_, h, config := served(t)
	list := answer[prefs.Confirm](t, call(t, h, "GET", prefs.ConfirmPath), "mankit/v3/confirm-list.schema.json")
	if list.File != config || len(list.Rows) != 2 || list.Rows[1].Type != ask.Delete || list.Rows[1].Default != ask.YesNo || list.Rows[1].System != ask.Name || list.Rows[0].System != "" {
		t.Fatalf("confirm list = %+v", list)
	}
	locs := answer[[]prefs.Location](t, call(t, h, "GET", prefs.LocationPath), "mankit/v3/location-list.schema.json")
	if len(locs) != 3 || locs[0].Key != "config" || locs[0].Path != config || locs[1].Key != "data" || locs[2].Key != "token" {
		t.Fatalf("location list = %+v", locs)
	}
}

// PUT /api/confirm/<type>/<style> asks first, as config set confirm.<type> does, writes on the yes, and answers the list again; default puts the type back.
func TestPutSetsATypesStyleAfterAsking(t *testing.T) {
	_, h, config := served(t)
	asked := call(t, h, "PUT", prefs.ConfirmPath+"/delete/never")
	if asked.Code != http.StatusPreconditionRequired || !strings.Contains(asked.Body.String(), "set confirm.delete to never in "+config) {
		t.Fatalf("not asked with the CLI's words: %d %s", asked.Code, asked.Body)
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Fatal("written before the yes")
	}
	list := answer[prefs.Confirm](t, call(t, h, "PUT", prefs.ConfirmPath+"/delete/never?confirm=yes"), "mankit/v3/confirm-list.schema.json")
	if list.Rows[1].Style != ask.Never || list.Rows[1].Source != ask.FromProduct || list.Rows[1].System != ask.Name {
		t.Fatalf("after the yes: %+v", list.Rows[1])
	}
	list = answer[prefs.Confirm](t, call(t, h, "PUT", prefs.ConfirmPath+"/delete/default?confirm=yes"), "mankit/v3/confirm-list.schema.json")
	if list.Rows[1].Style != ask.YesNo || list.Rows[1].Source != ask.FromDefault {
		t.Fatalf("after default: %+v", list.Rows[1])
	}
}

// A style that is not one is refused 400 without a question and writes nothing; a type the app does not use has no route.
func TestPutRefusesWhatItCannotUseUnasked(t *testing.T) {
	_, h, config := served(t)
	rec := call(t, h, "PUT", prefs.ConfirmPath+"/delete/sometimes")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"out_of_range"`) {
		t.Fatalf("a bad style: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, h, "PUT", prefs.ConfirmPath+"/archive/never?confirm=yes"); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("a type the app does not use: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Fatal("a refused PUT wrote")
	}
}

// Each route's Command is the CLI command it runs, so the CLI-only variable built from it names that command.
func TestRouteCommandsAreTheCLICommands(t *testing.T) {
	o, _, config := served(t)
	root := &cobra.Command{Use: "nw-designer"}
	settingscli.AddTo(root, app, nil, func() string { return config })
	if err := prefs.AddTo(root, o); err != nil {
		t.Fatal(err)
	}
	routetest.Commands(t, root, prefs.Routes(o))
}

// With no config folder there is no file to name: confirm list and location list are refused, never answered with an empty file.
func TestNoConfigFolderIsRefusedNotAnEmptyFile(t *testing.T) {
	o, _, _ := served(t)
	o.Config = func() string { return "" }
	o.Asker = prefs.Asker{Config: o.Config}
	h, err := app.Handler(serve.Site{Routes: prefs.Routes(o)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{prefs.ConfirmPath, prefs.LocationPath} {
		if rec := call(t, h, "GET", path); rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "no config folder") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	root := &cobra.Command{Use: "nw-designer"}
	settingscli.AddTo(root, app, nil, o.Config)
	if err := prefs.AddTo(root, o); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"confirm", "list"}, {"location", "list"}, {"config", "list"}} {
		root.SetArgs(append(args, "-o", "json"))
		root.SetOut(io.Discard)
		root.SetErr(io.Discard)
		if err := root.Execute(); !errors.Is(err, settings.ErrNoConfigDir) {
			t.Errorf("%v: %v", args, err)
		}
	}
}
