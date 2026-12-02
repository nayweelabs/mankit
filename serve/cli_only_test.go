package serve_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ElderlyGate/contracts"
	naywee "go.naywee.com/contracts/v2"

	"github.com/tugbayatilla/mankit/v4/ask"
	"github.com/tugbayatilla/mankit/v4/features"
	"github.com/tugbayatilla/mankit/v4/problem"
	"github.com/tugbayatilla/mankit/v4/serve"
)

// The variable is NW_, the app's command without a leading nw- (else whole, else its ID), the thing-first command, then _CLI_ONLY, in capitals with spaces and dashes as _.
func TestCLIOnlyVariableIsBuiltFromTheCommand(t *testing.T) {
	for _, c := range []struct {
		app     serve.App
		command string
		want    string
	}{
		{serve.App{ID: "designer", Command: "nw-designer"}, "config apply", "NW_DESIGNER_CONFIG_APPLY_CLI_ONLY"},
		{serve.App{ID: "designer", Command: "nw-designer"}, "store unfinished remove", "NW_DESIGNER_STORE_UNFINISHED_REMOVE_CLI_ONLY"},
		// An invented command, for a dash inside a word.
		{serve.App{ID: "designer", Command: "nw-designer"}, "widget re-index", "NW_DESIGNER_WIDGET_RE_INDEX_CLI_ONLY"},
		{serve.App{ID: "control-room", Command: "nw-control-room"}, "work list", "NW_CONTROL_ROOM_WORK_LIST_CLI_ONLY"},
		{serve.App{ID: "control-room", Command: "e-control-room"}, "work list", "NW_E_CONTROL_ROOM_WORK_LIST_CLI_ONLY"},
		{serve.App{ID: "kanban"}, "card move", "NW_KANBAN_CARD_MOVE_CLI_ONLY"},
	} {
		if got := c.app.CLIOnlyVariable(c.command); got != c.want {
			t.Errorf("%s %q: got %s, want %s", c.app.Command, c.command, got, c.want)
		}
	}
}

// cliOnlySite serves a read and a change that name commands, and one route that names none; ran counts the handlers that ran.
func cliOnlySite(ran *int) serve.Site {
	h := func(w http.ResponseWriter, r *http.Request) {
		*ran++
		serve.Write(w, r, http.StatusOK, "Greeting", greeting{Text: "hello"})
	}
	return serve.Site{Name: "shop", Routes: []serve.Route{
		{Pattern: "GET /api/greeting", Command: "greeting show", Handler: h},
		{Pattern: "POST /api/greeting", Command: "greeting set", Action: ask.Action{Type: ask.Edit}, Handler: h},
		{Pattern: "GET /api/other", Handler: h},
	}}
}

// cliApp answers on envelope/v2, as an app with the config door does, so a refusal carries its type and reason.
var cliApp = serve.App{ID: "designer", Command: "nw-designer", Version: "10.0.0", Contracts: []serve.Contract{{Version: "v1", Envelope: "v2"}}, Addr: "127.0.0.1:0"}

const greetingSet = "NW_DESIGNER_GREETING_SET_CLI_ONLY"

// cliOnly checks w is the 403 refused cli_only answer (problem/v1 on envelope/v2) and returns its Problem.
func cliOnly(t *testing.T, w *httptest.ResponseRecorder) problem.Problem {
	t.Helper()
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403: %s", w.Code, w.Body)
	}
	if err := contracts.Validate("envelope/v2/envelope.schema.json", w.Body.Bytes()); err != nil {
		t.Fatalf("not a contracts envelope/v2: %v\n%s", err, w.Body)
	}
	var e serve.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	if len(e.Errors) != 1 || e.Errors[0].Type != problem.TypeRefused || e.Errors[0].Reason != serve.ReasonCLIOnly {
		t.Fatalf("errors %+v, want one refused cli_only", e.Errors)
	}
	return e.Errors[0]
}

// Set to true, the route refuses with 403 refused cli_only naming the variable, before anything is asked or run; the other routes are served.
func TestACLIOnlyRouteRefusesNamingItsVariable(t *testing.T) {
	t.Setenv(greetingSet, "true")
	var ran int
	h, err := serveHandler(t, cliApp, cliOnlySite(&ran), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/api/greeting", "/api/greeting?confirm=yes"} {
		p := cliOnly(t, call(t, h, http.MethodPost, target, "{}", nil))
		if !strings.Contains(p.Detail, greetingSet+"=true") || !strings.Contains(p.Detail, "nw-designer greeting set") {
			t.Fatalf("detail %q names neither the variable nor the command", p.Detail)
		}
	}
	if ran != 0 {
		t.Fatalf("the handler ran %d times", ran)
	}
	for _, target := range []string{"/api/greeting", "/api/other"} {
		if w := call(t, h, http.MethodGet, target, "", nil); w.Code != http.StatusOK {
			t.Fatalf("GET %s: status %d: %s", target, w.Code, w.Body)
		}
	}
}

// A read names its command too, and is refused the same way.
func TestACLIOnlyReadRefuses(t *testing.T) {
	t.Setenv("NW_DESIGNER_GREETING_SHOW_CLI_ONLY", "true")
	var ran int
	h, err := serveHandler(t, cliApp, cliOnlySite(&ran), nil)
	if err != nil {
		t.Fatal(err)
	}
	cliOnly(t, call(t, h, http.MethodGet, "/api/greeting", "", nil))
	if ran != 0 {
		t.Fatalf("the handler ran %d times", ran)
	}
}

// Unset, or any value but true, changes nothing: the change asks as before.
func TestOnlyTrueMakesARouteCLIOnly(t *testing.T) {
	for _, value := range []string{"", "1", "TRUE", "True", "yes", "on", " true"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(greetingSet, value)
			var ran int
			h, err := serveHandler(t, cliApp, cliOnlySite(&ran), nil)
			if err != nil {
				t.Fatal(err)
			}
			asked(t, call(t, h, http.MethodPost, "/api/greeting", "{}", nil))
			if w := call(t, h, http.MethodPost, "/api/greeting?confirm=yes", "{}", nil); w.Code != http.StatusOK || ran != 1 {
				t.Fatalf("status %d, ran %d: %s", w.Code, ran, w.Body)
			}
		})
	}
}

// The variable is read once, when the server starts: changing it later changes nothing until a restart.
func TestTheVariableIsReadOnceAtStart(t *testing.T) {
	var ran int
	t.Setenv(greetingSet, "true")
	refusing, err := serveHandler(t, cliApp, cliOnlySite(&ran), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(greetingSet, "")
	serving, err := serveHandler(t, cliApp, cliOnlySite(&ran), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(greetingSet, "true")
	cliOnly(t, call(t, refusing, http.MethodPost, "/api/greeting?confirm=yes", "{}", nil))
	if w := call(t, serving, http.MethodPost, "/api/greeting?confirm=yes", "{}", nil); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// A browser gets the refusal as a readable page, with the same status, naming the command to run.
func TestACLIOnlyRefusalIsAPageInABrowser(t *testing.T) {
	t.Setenv("NW_DESIGNER_GREETING_SHOW_CLI_ONLY", "true")
	var ran int
	h, err := serveHandler(t, cliApp, cliOnlySite(&ran), nil)
	if err != nil {
		t.Fatal(err)
	}
	w := call(t, h, http.MethodGet, "/api/greeting", "", map[string]string{"Accept": "text/html"})
	// What to do names the whole command to run, not the app's command alone.
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "This command runs from the terminal only") || !strings.Contains(w.Body.String(), "Run `nw-designer greeting show` in a terminal") {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// A command that is not thing-first words in small letters is refused at start, as its variable could not be read back.
func TestARouteCommandMustBeThingFirstWords(t *testing.T) {
	for _, command := range []string{"Config apply", "config  apply", "config_apply", " config apply", "config apply ", "config/apply"} {
		s := serve.Site{Routes: []serve.Route{{Pattern: "GET /api/greeting", Command: command, Handler: func(http.ResponseWriter, *http.Request) {}}}}
		if _, err := serveHandler(t, app, s, nil); err == nil || !strings.Contains(err.Error(), "thing-first") {
			t.Errorf("%q: err %v", command, err)
		}
	}
}

// cliOnlyList checks w is the CliOnlyList answer, against contracts mankit/v3 cli-only, naming the app's command as the refusal does, and returns its commands.
func cliOnlyList(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := naywee.Validate("mankit/v3/cli-only.schema.json", w.Body.Bytes()); err != nil {
		t.Fatalf("not a CliOnlyList: %v\n%s", err, w.Body)
	}
	var e struct {
		Kind string
		Data serve.CLIOnlyData
	}
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Kind != serve.CLIOnlyKind {
		t.Fatalf("not a CliOnlyList: %v\n%s", err, w.Body)
	}
	if e.Data.Command != cliApp.Command {
		t.Fatalf("command %q, want %q", e.Data.Command, cliApp.Command)
	}
	return e.Data.Commands
}

// GET /api/cli-only lists every command made CLI only, once each and sorted, and an empty list when none is.
func TestCLIOnlyListsTheCommandsMadeCLIOnly(t *testing.T) {
	var ran int
	s := cliOnlySite(&ran)
	// A second route of greeting show: one variable makes both CLI only, and the list names it once.
	s.Routes = append(s.Routes, serve.Route{Pattern: "GET /api/greeting/{id}", Command: "greeting show", Handler: s.Routes[0].Handler})
	h, err := serveHandler(t, cliApp, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := cliOnlyList(t, call(t, h, http.MethodGet, serve.CLIOnlyPath, "", nil)); len(got) != 0 {
		t.Fatalf("got %v, want none", got)
	}
	t.Setenv(greetingSet, "true")
	t.Setenv("NW_DESIGNER_GREETING_SHOW_CLI_ONLY", "true")
	if h, err = serveHandler(t, cliApp, s, nil); err != nil {
		t.Fatal(err)
	}
	// Read once at start: unset now, the list still names both until a restart.
	t.Setenv(greetingSet, "")
	if got := cliOnlyList(t, call(t, h, http.MethodGet, serve.CLIOnlyPath, "", nil)); strings.Join(got, ",") != "greeting set,greeting show" {
		t.Fatalf("got %v", got)
	}
}

// serve answers GET /api/cli-only itself: an app's route there is refused at start.
func TestAnAppCannotServeTheCLIOnlyList(t *testing.T) {
	s := serve.Site{Routes: []serve.Route{{Pattern: "GET " + serve.CLIOnlyPath, Handler: func(http.ResponseWriter, *http.Request) {}}}}
	if _, err := serveHandler(t, cliApp, s, nil); err == nil || !strings.Contains(err.Error(), "answered by serve") {
		t.Fatalf("err %v", err)
	}
}

// A route a feature's module adds is made CLI only like any other: it refuses while the feature is on, and the list names it.
func TestAFeatureRouteMadeCLIOnlyRefuses(t *testing.T) {
	t.Setenv("NW_DESIGNER_HEARD_SHOW_CLI_ONLY", "true")
	list := features.New([]features.Feature{{ID: "hear", Title: "Hear", Covers: "changes"}}, features.Store{
		Off:  func() ([]string, error) { return nil, nil },
		Keep: func(string, bool) error { return nil },
	})
	if err := list.Attach("hear", &commanded{}); err != nil {
		t.Fatal(err)
	}
	var ran int
	s := cliOnlySite(&ran)
	s.Features = list
	h, err := serveHandler(t, cliApp, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	cliOnly(t, call(t, h, http.MethodGet, "/api/heard", "", nil))
	if got := cliOnlyList(t, call(t, h, http.MethodGet, serve.CLIOnlyPath, "", nil)); strings.Join(got, ",") != "heard show" {
		t.Fatalf("got %v", got)
	}
}

// commanded is a feature's module adding GET /api/heard as the command heard show.
type commanded struct{}

func (commanded) Mount([]serve.Route) ([]serve.Route, error) {
	return []serve.Route{{Pattern: "GET /api/heard", Command: "heard show", Handler: func(w http.ResponseWriter, r *http.Request) {
		serve.Write(w, r, http.StatusOK, "Heard", 0)
	}}}, nil
}

func (commanded) Changed(serve.Answered) {}

func (commanded) Skipped(serve.Answered) {}

// An app command without nw- is its PRODUCT whole, and an app with no command its ID: neither is refused, its routes are made CLI only by that name, and the refusal and the list name the same command to run.
func TestAnAppWithoutNWIsMadeCLIOnlyByItsOwnName(t *testing.T) {
	for _, c := range []struct{ command, variable, named string }{
		{"e-designer", "NW_E_DESIGNER_GREETING_SHOW_CLI_ONLY", "e-designer"},
		{"", "NW_DESIGNER_GREETING_SHOW_CLI_ONLY", "designer"},
	} {
		t.Run(c.command, func(t *testing.T) {
			t.Setenv(c.variable, "true")
			a := cliApp
			a.Command = c.command
			var ran int
			h, err := serveHandler(t, a, cliOnlySite(&ran), nil)
			if err != nil {
				t.Fatal(err)
			}
			if p := cliOnly(t, call(t, h, http.MethodGet, "/api/greeting", "", nil)); !strings.Contains(p.Detail, c.variable) || !strings.Contains(p.Detail, "run "+c.named+" greeting show") {
				t.Fatalf("detail %q", p.Detail)
			}
			// The list names the same command the refusal tells to run.
			w := call(t, h, http.MethodGet, serve.CLIOnlyPath, "", nil)
			var e struct{ Data serve.CLIOnlyData }
			if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Data.Command != c.named {
				t.Fatalf("%v: %s", err, w.Body)
			}
		})
	}
}

// Two commands giving one variable are refused at start, as the variable could not say which it means; one command on two routes is one variable.
func TestTwoCommandsGivingOneVariableAreRefused(t *testing.T) {
	ok := func(http.ResponseWriter, *http.Request) {}
	s := serve.Site{Routes: []serve.Route{
		{Pattern: "GET /api/a", Command: "greeting re-index", Handler: ok},
		{Pattern: "GET /api/b", Command: "greeting re index", Handler: ok},
	}}
	if _, err := serveHandler(t, cliApp, s, nil); err == nil || !strings.Contains(err.Error(), "NW_DESIGNER_GREETING_RE_INDEX_CLI_ONLY") {
		t.Fatalf("err %v", err)
	}
	s.Routes[1].Command = "greeting re-index"
	if _, err := serveHandler(t, cliApp, s, nil); err != nil {
		t.Fatal(err)
	}
}
