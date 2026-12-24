package serve_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// The variable is NW_, the app's command without a leading nw- (else whole, else its ID), _COMMAND_, the thing-first command, then _CLI_ONLY, in capitals with spaces and dashes as _.
func TestCLIOnlyVariableIsBuiltFromTheCommand(t *testing.T) {
	for _, c := range []struct {
		app     serve.App
		command string
		want    string
	}{
		{serve.App{ID: "designer", Command: "nw-designer"}, "config apply", "NW_DESIGNER_COMMAND_CONFIG_APPLY_CLI_ONLY"},
		{serve.App{ID: "designer", Command: "nw-designer"}, "store unfinished remove", "NW_DESIGNER_COMMAND_STORE_UNFINISHED_REMOVE_CLI_ONLY"},
		// An invented command, for a dash inside a word.
		{serve.App{ID: "designer", Command: "nw-designer"}, "widget re-index", "NW_DESIGNER_COMMAND_WIDGET_RE_INDEX_CLI_ONLY"},
		{serve.App{ID: "control-room", Command: "nw-control-room"}, "work list", "NW_CONTROL_ROOM_COMMAND_WORK_LIST_CLI_ONLY"},
		{serve.App{ID: "control-room", Command: "e-control-room"}, "work list", "NW_E_CONTROL_ROOM_COMMAND_WORK_LIST_CLI_ONLY"},
		{serve.App{ID: "kanban"}, "card move", "NW_KANBAN_COMMAND_CARD_MOVE_CLI_ONLY"},
	} {
		if got := c.app.CLIOnlyVariable(c.command); got != c.want {
			t.Errorf("%s %q: got %s, want %s", c.app.Command, c.command, got, c.want)
		}
	}
}

// A feature's off variable is built as the CLI-only one: NW_, the same PRODUCT, _FEATURE_, the feature's id, then _OFF, in capitals with dashes as _ (ADR-E9).
func TestFeatureOffVariableIsBuiltFromTheFeature(t *testing.T) {
	for _, c := range []struct {
		app  serve.App
		id   string
		want string
	}{
		{serve.App{ID: "designer", Command: "nw-designer"}, "streaming-events", "NW_DESIGNER_FEATURE_STREAMING_EVENTS_OFF"},
		// An invented feature, for a dash inside an id.
		{serve.App{ID: "designer", Command: "nw-designer"}, "live-share", "NW_DESIGNER_FEATURE_LIVE_SHARE_OFF"},
		{serve.App{ID: "control-room", Command: "e-control-room"}, "sync", "NW_E_CONTROL_ROOM_FEATURE_SYNC_OFF"},
		{serve.App{ID: "kanban"}, "telemetry", "NW_KANBAN_FEATURE_TELEMETRY_OFF"},
	} {
		if got := c.app.FeatureOffVariable(c.id); got != c.want {
			t.Errorf("%s %q: got %s, want %s", c.app.Command, c.id, got, c.want)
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
var cliApp = serve.App{ID: "designer", Command: "nw-designer", Version: "10.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}}, Addr: "127.0.0.1:0"}

const greetingSet = "NW_DESIGNER_COMMAND_GREETING_SET_CLI_ONLY"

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
	t.Setenv("NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "true")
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
	t.Setenv("NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "true")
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

// A route of Commands takes its command per request: CommandFor picks it from the body, and one command's variable refuses only that command's requests; the others run with the body whole, and the list names each command.
func TestARouteOfCommandsRefusesOnlyTheCLIOnlyOne(t *testing.T) {
	const wordRename = "NW_DESIGNER_COMMAND_WORD_RENAME_CLI_ONLY"
	t.Setenv(wordRename, "true")
	var bodies []string
	op := func(r *http.Request) string {
		var b struct{ Op string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Op == "" {
			return ""
		}
		return "word " + b.Op
	}
	s := serve.Site{Routes: []serve.Route{{
		Pattern: "POST /api/words", Commands: []string{"word add", "word rename", "word remove"}, CommandFor: op, Action: ask.Action{Type: ask.Edit},
		Handler: func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
			serve.Write(w, r, http.StatusOK, "Greeting", greeting{Text: "hello"})
		},
	}}}
	h, err := serveHandler(t, cliApp, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := cliOnly(t, call(t, h, http.MethodPost, "/api/words?confirm=yes", `{"op":"rename"}`, nil))
	if !strings.Contains(p.Detail, wordRename+"=true") || !strings.Contains(p.Detail, "nw-designer word rename") {
		t.Fatalf("detail %q names neither the variable nor the command", p.Detail)
	}
	for _, body := range []string{`{"op":"add"}`, `{"op":"remove"}`} {
		if w := call(t, h, http.MethodPost, "/api/words?confirm=yes", body, nil); w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", body, w.Code, w.Body)
		}
	}
	if want := []string{`{"op":"add"}`, `{"op":"remove"}`}; !slices.Equal(bodies, want) {
		t.Fatalf("the handler got %v, want %v", bodies, want)
	}
	if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", nil), cliApp.Command); got != "word add=false,word remove=false,word rename=true" {
		t.Fatalf("got %v", got)
	}
	for _, bad := range []serve.Route{
		{Pattern: "POST /api/words", Commands: []string{"word add"}, Action: ask.Action{Type: ask.Edit}, Handler: s.Routes[0].Handler},
		{Pattern: "POST /api/words", CommandFor: op, Action: ask.Action{Type: ask.Edit}, Handler: s.Routes[0].Handler},
		{Pattern: "POST /api/words", Command: "word add", Commands: []string{"word add"}, CommandFor: op, Action: ask.Action{Type: ask.Edit}, Handler: s.Routes[0].Handler},
		{Pattern: "POST /api/words", Commands: []string{"Word add"}, CommandFor: op, Action: ask.Action{Type: ask.Edit}, Handler: s.Routes[0].Handler},
	} {
		if _, err := serveHandler(t, cliApp, serve.Site{Routes: []serve.Route{bad}}, nil); err == nil {
			t.Errorf("%+v served", bad)
		}
	}
	twice := serve.Route{Pattern: "POST /api/words", Commands: []string{"word add", "word rename", "word add"}, CommandFor: op, Action: ask.Action{Type: ask.Edit}, Handler: s.Routes[0].Handler}
	if _, err := serveHandler(t, cliApp, serve.Site{Routes: []serve.Route{twice}}, nil); err == nil || !strings.Contains(err.Error(), `"word add" twice`) {
		t.Errorf("a command twice in Commands: err %v", err)
	}
}

// A route of Commands fails closed: while one of its commands is CLI only, a request whose command CommandFor cannot tell (an unknown name, none, or a panic) is refused cli_only, naming the variable; while none is, it runs.
func TestARouteOfCommandsRefusesAnUnknownPickWhileOneIsCLIOnly(t *testing.T) {
	const wordRename = "NW_DESIGNER_COMMAND_WORD_RENAME_CLI_ONLY"
	var ran int
	var log strings.Builder
	site := func(pick func(*http.Request) string) serve.Site {
		return serve.Site{Log: &log, Routes: []serve.Route{{
			Pattern: "POST /api/words", Commands: []string{"word add", "word rename"}, CommandFor: pick, Action: ask.Action{Type: ask.Edit},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				ran++
				serve.Write(w, r, http.StatusOK, "Greeting", greeting{Text: "hello"})
			},
		}}}
	}
	unknown := func(*http.Request) string { return "word fly" }
	empty := func(*http.Request) string { return "" }
	panics := func(*http.Request) string { panic("no op") }
	t.Setenv(wordRename, "true")
	for name, pick := range map[string]func(*http.Request) string{"unknown": unknown, "empty": empty, "panic": panics} {
		h, err := serveHandler(t, cliApp, site(pick), nil)
		if err != nil {
			t.Fatal(err)
		}
		if p := cliOnly(t, call(t, h, http.MethodPost, "/api/words?confirm=yes", `{}`, nil)); !strings.Contains(p.Detail, wordRename+"=true") || !strings.Contains(p.Detail, "could not be told") {
			t.Fatalf("%s: detail %q", name, p.Detail)
		}
	}
	if ran != 0 {
		t.Fatalf("the handler ran %d times", ran)
	}
	if !strings.Contains(log.String(), "POST /api/words: the route's CommandFor failed: no op") {
		t.Fatalf("the panic is not logged: %q", log.String())
	}
	t.Setenv(wordRename, "")
	h, err := serveHandler(t, cliApp, site(unknown), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, http.MethodPost, "/api/words?confirm=yes", `{}`, nil); w.Code != http.StatusOK || ran != 1 {
		t.Fatalf("status %d, ran %d: %s", w.Code, ran, w.Body)
	}
}

// A browser gets the refusal of a request whose command cannot be told as a readable page too, with the same status.
func TestAnUnknownPickRefusalIsAPageInABrowser(t *testing.T) {
	t.Setenv("NW_DESIGNER_COMMAND_WORD_RENAME_CLI_ONLY", "true")
	s := serve.Site{Routes: []serve.Route{{
		Pattern: "POST /api/words", Commands: []string{"word add", "word rename"}, CommandFor: func(*http.Request) string { return "word fly" }, Action: ask.Action{Type: ask.Edit},
		Handler: func(http.ResponseWriter, *http.Request) { t.Error("the handler ran") },
	}}}
	h, err := serveHandler(t, cliApp, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := call(t, h, http.MethodPost, "/api/words", "{}", map[string]string{"Accept": "text/html"})
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "This command runs from the terminal only") || !strings.Contains(w.Body.String(), "Run `nw-designer` in a terminal") {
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

// commandList checks w is the CommandList answer, against contracts mankit/v3 commands, naming the app's command as the refusal does, and returns its commands as name=cliOnly, in its order.
func commandList(t *testing.T, w *httptest.ResponseRecorder, command string) string {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := contracts.Validate("mankit/v3/commands.schema.json", w.Body.Bytes()); err != nil {
		t.Fatalf("not a CommandList: %v\n%s", err, w.Body)
	}
	var e struct {
		Kind string
		Data serve.CommandsData
	}
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Kind != serve.CommandsKind {
		t.Fatalf("not a CommandList: %v\n%s", err, w.Body)
	}
	if e.Data.Command != command {
		t.Fatalf("command %q, want %q", e.Data.Command, command)
	}
	var out []string
	for _, c := range e.Data.Commands {
		out = append(out, fmt.Sprintf("%s=%t", c.Name, c.CLIOnly))
	}
	return strings.Join(out, ",")
}

// GET /api/commands lists every command a route names, sorted and once each, with whether it is CLI only; a route naming none is not there.
func TestCommandsListsEveryCommandAndWhichAreCLIOnly(t *testing.T) {
	var ran int
	s := cliOnlySite(&ran)
	// A second route of greeting show: one variable makes both CLI only, and the list names it once.
	// GET /api/other names no command, so it is not listed.
	s.Routes = append(s.Routes, serve.Route{Pattern: "GET /api/greeting/{id}", Command: "greeting show", Handler: s.Routes[0].Handler})
	h, err := serveHandler(t, cliApp, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", nil), cliApp.Command); got != "greeting set=false,greeting show=false" {
		t.Fatalf("got %v", got)
	}
	t.Setenv("NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "true")
	if h, err = serveHandler(t, cliApp, s, nil); err != nil {
		t.Fatal(err)
	}
	// Read once at start: unset now, the list still says it is CLI only until a restart.
	t.Setenv("NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "")
	if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", nil), cliApp.Command); got != "greeting set=false,greeting show=true" {
		t.Fatalf("got %v", got)
	}
}

// On envelope/v3 each command names its CLI-only variable (mankit/v4 commands), made CLI only or not; the released forms answer without it.
func TestCommandsOnEnvelopeV3NameEachVariable(t *testing.T) {
	var ran int
	v3 := cliApp
	v3.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}
	t.Setenv("NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "true")
	h, err := serveHandler(t, v3, cliOnlySite(&ran), nil)
	if err != nil {
		t.Fatal(err)
	}
	w := call(t, h, http.MethodGet, serve.CommandsPath, "", map[string]string{serve.ContractHeader: "v2"})
	if err := contracts.Validate("mankit/v4/commands.schema.json", w.Body.Bytes()); err != nil {
		t.Fatalf("not a v4 CommandList: %v\n%s", err, w.Body)
	}
	var e struct{ Data serve.CommandsData }
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range e.Data.Commands {
		got = append(got, c.Variable)
	}
	if want := []string{"NW_DESIGNER_COMMAND_GREETING_SET_CLI_ONLY", "NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY"}; !slices.Equal(got, want) {
		t.Fatalf("variables %v, want %v", got, want)
	}
	// The released contract answers mankit/v3 commands, whose command has no variable.
	if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", map[string]string{serve.ContractHeader: "v1"}), cliApp.Command); got != "greeting set=false,greeting show=true" {
		t.Fatalf("got %v", got)
	}
}

// An app whose routes name no command lists none.
func TestCommandsIsEmptyWhenNoRouteNamesOne(t *testing.T) {
	ok := func(http.ResponseWriter, *http.Request) {}
	h, err := serveHandler(t, cliApp, serve.Site{Routes: []serve.Route{{Pattern: "GET /api/other", Handler: ok}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", nil), cliApp.Command); got != "" {
		t.Fatalf("got %v", got)
	}
}

// serve answers GET /api/commands itself: an app's route there is refused at start.
func TestAnAppCannotServeTheCommandList(t *testing.T) {
	s := serve.Site{Routes: []serve.Route{{Pattern: "GET " + serve.CommandsPath, Handler: func(http.ResponseWriter, *http.Request) {}}}}
	if _, err := serveHandler(t, cliApp, s, nil); err == nil || !strings.Contains(err.Error(), "answered by serve") {
		t.Fatalf("err %v", err)
	}
}

// A route a feature's module adds is made CLI only like any other: it refuses while the feature is on, and the list names it.
func TestAFeatureRouteMadeCLIOnlyRefuses(t *testing.T) {
	t.Setenv("NW_DESIGNER_COMMAND_HEARD_SHOW_CLI_ONLY", "true")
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
	if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", nil), cliApp.Command); got != "greeting set=false,greeting show=false,heard show=true" {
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
		{"e-designer", "NW_E_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "e-designer"},
		{"", "NW_DESIGNER_COMMAND_GREETING_SHOW_CLI_ONLY", "designer"},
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
			if got := commandList(t, call(t, h, http.MethodGet, serve.CommandsPath, "", nil), c.named); got != "greeting set=false,greeting show=true" {
				t.Fatalf("got %v", got)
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
	if _, err := serveHandler(t, cliApp, s, nil); err == nil || !strings.Contains(err.Error(), "NW_DESIGNER_COMMAND_GREETING_RE_INDEX_CLI_ONLY") {
		t.Fatalf("err %v", err)
	}
	s.Routes[1].Command = "greeting re-index"
	if _, err := serveHandler(t, cliApp, s, nil); err != nil {
		t.Fatal(err)
	}
}

// An app's command, or its ID when it has none, is one word of small letters, digits and dashes, so the command list always meets its schema; any other is refused at start.
func TestAnAppCommandMustBeOneWord(t *testing.T) {
	ok := func(http.ResponseWriter, *http.Request) {}
	site := serve.Site{Routes: []serve.Route{{Pattern: "GET /api/greeting", Command: "greeting show", Handler: ok}}}
	for _, c := range []struct{ id, command string }{
		{"designer", "nw-designer config"},
		{"designer", "NW-designer"},
		{"designer", "nw_designer"},
		{"designer", "-designer"},
		{"designer", "1designer"},
		{"Designer", ""},
		{"my app", ""},
	} {
		a := cliApp
		a.ID, a.Command = c.id, c.command
		if _, err := serveHandler(t, a, site, nil); err == nil || !strings.Contains(err.Error(), "one word") {
			t.Errorf("%q %q: err %v", c.id, c.command, err)
		}
	}
	for _, c := range []struct{ id, command string }{{"designer", "nw-designer"}, {"designer", "e-designer"}, {"designer", ""}, {"control-room", ""}} {
		a := cliApp
		a.ID, a.Command = c.id, c.command
		if _, err := serveHandler(t, a, site, nil); err != nil {
			t.Errorf("%q %q: %v", c.id, c.command, err)
		}
	}
}
