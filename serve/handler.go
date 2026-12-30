package serve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/mankitset"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

// The words of a request: the header a reader asks a contract with, and the query that carries the user's yes to a change.
// A person's yes on the page is confirm=<id>, the Question's one-time id, with remember=yes to stop asking for its type: the id makes the yes count for exactly the change they were shown.
// A program's yes in one call is confirm=yes with its token in Authorization: Bearer, as a script or curl sends it, HTTP's --yes; from the page's cookie it is no yes, and the change is asked.
// The guard already refuses a request from another page (Origin, Sec-Fetch-Site); the id is defence in depth.
const (
	ContractHeader = "Accept-Contract"
	ConfirmParam   = "confirm"
	RememberParam  = "remember"
	RememberYes    = "yes"
	ConfirmYes     = "yes" // with Bearer only
	// ChoiceParam carries the option picked for a choose question (Route.ChoiceFor): confirm=<id>&choice=<option>.
	ChoiceParam = "choice"
)

// QuestionKind and QuestionAPIVersion are the kind and the form of the answer to a change waiting for a yes, the same for every app (contracts question/v2); a contract on envelope/v1 or v2 answers it in its released form, ReleasedQuestionAPIVersion (question/v1).
const (
	QuestionKind               = "Question"
	QuestionAPIVersion         = "naywee/contracts/question/v2"
	ReleasedQuestionAPIVersion = "elderlygate/contracts/question/v1"
)

// VersionKind is the kind of the GET /api/version answer.
const VersionKind = "Version"

// CommandsPath is where serve answers, for every app, the commands this server serves over HTTP and which of them are CLI only, so a page knows what it can run and shows a CLI-only action before a click (contracts mankit/v3 commands).
// It is a read no command names, so it is never CLI only itself.
const CommandsPath = "/api/commands"

// CommandsKind is the kind of the GET CommandsPath answer.
const CommandsKind = "CommandList"

// CommandsData is the data of the GET CommandsPath answer (contracts mankit/v3 commands): what each field is for is said there.
type CommandsData struct {
	Command  string        `json:"command"`
	Commands []CommandData `json:"commands"`
}

// CommandData is one command of the GET CommandsPath answer.
type CommandData struct {
	Name     string `json:"name"`
	CLIOnly  bool   `json:"cliOnly"`
	Variable string `json:"variable,omitempty"` // CLIOnlyVariable; on envelope/v3 only (mankit/v4 commands)
}

// Released is d without each command's variable, as mankit/v3 commands answers it (inReleased).
func (d CommandsData) Released() any {
	d.Commands = slices.Clone(d.Commands)
	for i := range d.Commands {
		d.Commands[i].Variable = ""
	}
	return d
}

// Route is one API route of an app; a change (POST, PUT, PATCH, DELETE) names the action type it asks as, a read names none.
type Route struct {
	Pattern string // a method and a path under /api/, such as "POST /api/designs/{design}/blocks"
	Action  ask.Action
	Handler http.HandlerFunc
	Changes Change // the thing a change route changes, for a feature's module to hear of without the handler calling it
	// ActionFor, when set, is the change one request makes, and whether it asks at all: a request that only follows a yes the person already gave, rehearses, or changes nothing they would be asked about does not ask.
	// Nil is Action, asked every time. Action still names the route's type, the one asked when ActionFor gives none it knows, and a change to the system itself stays one whatever ActionFor says.
	// ActionFor may read the body: it gets a copy, and the handler gets the body whole. A request that does not ask goes through as it is, so remember=yes on it remembers nothing; one that asks remembers the type ActionFor gave.
	// The confirm is a question to the person, never a guard: the token is the guard, so a client sending a request that does not ask only skips a question.
	ActionFor func(*http.Request) (a ask.Action, asks bool)
	// ChoiceFor, instead of ActionFor, is the choose question one request asks, and whether it asks: the person picks one of its options rather than saying yes.
	// It answers 428 with a Question of style choose whatever style the user picked, since a remembered yes picks no option; the answer is confirm=<id>&choice=<option>, and a program's yes in one call takes the suggested option.
	// The handler reads the option picked with Chosen. remember=yes on its answer remembers nothing. It may read the body: it gets a copy, as ActionFor does.
	// An answer is taken only while ChoiceFor still gives the question it answers (ask.Choice.Same): one that changed since writes nothing and is refused with reason changed, as Unasked answers, and sending the request again asks the question as it is now.
	// The handler reads the question answered with AskedChoice and checks it again against its own plan, since ChoiceFor and the handler run apart.
	ChoiceFor func(*http.Request) (c ask.Choice, asks bool)
	// Command is the thing-first command the route runs over HTTP, such as config apply, so a machine can make it CLI only (CLIOnlyVariable, ADR-S04); empty, with no Commands, is a route no command names, never CLI only.
	// Two routes may name one command, such as license show with and without an id: one variable makes both CLI only.
	Command string
	// Commands, instead of Command, are the commands a route runs when each request picks one, such as vocabulary add, rename, move, remove and edit on one POST:
	// each has its own CLI-only variable and is one command of GET CommandsPath and mcp, and CommandFor names the one a request runs, so a variable refuses only its own command's requests.
	Commands []string
	// CommandFor names the one of Commands the request r runs; Commands and CommandFor come together. It may read the body: it gets a copy, and the handler gets the body whole.
	// It fails closed: while any of Commands is CLI only on this machine, a request whose command it cannot tell (a name not among Commands, empty, or a panic) is refused cli_only, so the gate never rests on the handler refusing the verb.
	// While none is CLI only, CommandFor is not called and the handler answers every request.
	CommandFor func(r *http.Request) string
	// Gated marks a change whose only question is serve's, such as mankit's own license and feature routes: it asks in the style Site.UserStyles gives, never Site.Styles,
	// so an app whose Styles say Never because its own routes ask themselves cannot let a Gated change through unasked by forgetting a field.
	Gated bool
	// Machine marks a route of a command for the machine itself rather than the app's data, such as license, feature and config, or the list of projects the machine knows: the CLI and `mcp` serve it, /mcp does not (ADR-S24). It needs a Command.
	Machine bool
	// NoTool keeps the route's commands off MCP: no tool over /mcp nor `mcp` runs them, such as a change no command undoes; each is still a route, still in GET CommandsPath, and can still be made CLI only. It needs a Command or Commands.
	// One command on two routes is one tool, so NoTool on either keeps it off.
	NoTool bool
	// Reads marks a POST that only reads, such as a check whose text is too long for an address: it never asks, and tells only the log and the notice event, and its tool changes nothing.
	// It is for a POST alone, and takes no Action, ActionFor, Gated or Changes, so serve has one place saying a route changes nothing.
	Reads bool
}

// Change is the thing a change route changes: its kind, and its id in the data the change answers with.
type Change struct {
	Thing string                // the kind of thing, such as resource
	ID    func(data any) string // the thing's id from the answer's data
}

// Part is what a feature's module attaches to the app's feature list for serve; while the feature is off serve neither serves its routes nor tells it of a change.
type Part interface {
	// Mount checks the app's routes when the server starts and gives the routes the module adds.
	Mount(routes []Route) ([]Route, error)
	// Changed is told of each change answered well with Write while the feature is on.
	Changed(a Answered)
	// Skipped is told instead of Changed while the feature is off or broken, so the module knows it missed one.
	Skipped(a Answered)
}

// Answered is a change serve answered well: the request, its route, and what Write answered.
type Answered struct {
	Request *http.Request
	Route   Route
	Status  int
	Kind    string
	Data    any
}

// Site is what an app serves: its routes, its page, and the thing it serves.
type Site struct {
	Name     string                                 // named in every answer's source.name; empty is the app's ID
	Routes   []Route                                // every API route but GET /api/version and GET CommandsPath, which serve answers
	UI       http.Handler                           // the page and its files at /; nil serves the API alone
	Styles   func() (map[ask.Type]ask.Style, error) // the user's asking style per type, read on every change; nil is every default
	Remember func(ask.Type) error                   // saves never for a type after "Remember my answer" (remember=yes), in the app's config, such as prefs.Asker.Remember (checked by the app's door) or ask.Remember
	Features *features.List                         // the app's feature list; the Part attached to a feature adds routes and hears of changes while it is on
	Needs    []features.Value                       // the values the app's core cannot run without; serve refuses to start while one is missing (G-CODE-8)
	Lookup   features.Lookup                        // finds a value of Needs; nil finds none, so any Needs refuses the start
	Log      io.Writer                              // the app's log, for what goes wrong after an answer is sent; nil is standard error
	// Telemetry, when set, starts what also sends the server's log records elsewhere, such as otlp.For(list, id, version) for the telemetry feature (ADR-E5); nil sends nothing, and the server links no OpenTelemetry.
	Telemetry logs.Exporter
	// Started, when set, is called once as serve starts, after its start warnings and before it serves, with the server's own logger: its file when detached, else stdout; serve waits for it, so it must return quickly; nil changes nothing.
	Started func(*slog.Logger)
	// Logged, when set, is called once as serve starts, just before Started, with the same logger and the path of the log file it writes, as the server's record names it: a detached server's file, named for the address it bound;
	// "" when it logs to stdout, in the foreground, so there is no file and nothing to read back. serve waits for it, so it must return quickly; nil changes nothing.
	// The logger and the path are known only after the routes are built, so a route reads them on each request, as Notices.Send and Notices.RouteLogged do:
	// `var log *slog.Logger; var logPath string; site.Logged = func(l *slog.Logger, p string) { log, logPath = l, p }; logged := func() *slog.Logger { return log }`, then
	// `site.Routes = append(site.Routes, n.Send(logged), n.RouteLogged(func() string { return logPath }, logged))`; Logged runs before serve serves, so a plain variable is safe for the routes,
	// but a value that goroutines started before Logged also read needs an atomic, such as an atomic.Pointer[slog.Logger], whose Load fits Notices.Send.
	Logged func(log *slog.Logger, path string)
	// Running, when set, runs beside the server on its own goroutine, such as settings.Door.Watch: started just after Started, with the server's logger and a context that ends when the server stops; serve waits for it to return before it exits, so it leaks no goroutine: it must return quickly once the context ends, and a panic in it is logged.
	Running func(ctx context.Context, log *slog.Logger)
	// UserStyles is the user's real asking style per type, read on every Gated change; nil is every default, so a Gated change asks until the app hands the user's styles here.
	// Styles is never read for a Gated change: an app whose own routes ask themselves may set Styles Never for those, and mankit's own routes still ask.
	UserStyles func() (map[ask.Type]ask.Style, error)
}

// VersionData is the data of the GET /api/version answer (contracts version/v2, and version/v1 before envelope/v3): the app, its build and the contract the answer is in are in its source, or ran.
type VersionData struct {
	SupportedContracts []string `json:"supportedContracts"`
}

// VersionAPIVersion is the form of the version answer to a reader that asks for a contract on envelope/v3 or after (on envelope/v3 still), the same for every app (contracts version/v2); a contract on envelope/v1 or v2, and a request that names no contract, get ReleasedVersionAPIVersion (version/v1), on envelope/v1 for good.
const (
	VersionAPIVersion         = "naywee/contracts/version/v2"
	ReleasedVersionAPIVersion = "elderlygate/contracts/version/v1"
)

var writing = map[string]bool{http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true}

// Handler serves site behind the guard, with this machine's token read on every request, so server token renew counts at once.
func (a App) Handler(site Site, hosts []string) (http.Handler, error) {
	return a.handler(site, hosts, nil, "")
}

// handler is Handler, with the MCP door at mcpPath that mcpDoor gives for the routes served, when it is given: serve gives it, as the door runs the app's commands;
// and the log stream of the log file at logPath, empty for a server that logs to its terminal: serve gives it, as only a detached server has a file.
func (a App) handler(site Site, hosts []string, mcpDoor func(all []mounted) http.Handler, logPath string) (http.Handler, error) {
	if err := a.check(); err != nil {
		return nil, err
	}
	dir, err := a.serversDir()
	if err != nil {
		return nil, err
	}
	if _, err := a.ensureToken(dir); err != nil {
		return nil, err
	}
	if missing := features.Missing(site.Needs, site.Lookup); len(missing) > 0 {
		return nil, problem.Fail(problem.TypeFailed, ReasonCoreNeedsValues, fmt.Sprintf("%s cannot start: it needs values that are not set: %s", a.command(), features.Names(missing)))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, r *http.Request) {
		s := answering(r, "")
		e := a.Answer(s.name, s.contract, VersionKind, VersionData{SupportedContracts: a.versions()})
		e.APIVersion = VersionAPIVersion
		// version/v1 stays on envelope/v1 for good, for every contract before envelope/v3 and for a probe that names no contract, so an outside check never breaks.
		if !nayweeForms(e.form) || strings.TrimSpace(r.Header.Get(ContractHeader)) == "" {
			e.APIVersion, e.form = ReleasedVersionAPIVersion, "v1"
		}
		writeEnvelope(w, http.StatusOK, e)
	})
	if err := a.CheckFeatures(site.Features); err != nil {
		return nil, err
	}
	parts, err := attached(site.Features)
	if err != nil {
		return nil, err
	}
	all, err := mount(site, parts)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	variables := map[string]string{} // each CLI-only variable, and the command it was built from
	add := func(rt Route, h http.Handler) error {
		if err := rt.check(); err != nil {
			return err
		}
		if seen[rt.Pattern] {
			return fmt.Errorf("serve: route %q is given twice", rt.Pattern)
		}
		if err := a.checkCommand(rt, variables); err != nil {
			return err
		}
		seen[rt.Pattern] = true
		mux.Handle(rt.Pattern, h)
		return nil
	}
	questions := ask.NewQuestions()
	for _, m := range all {
		// A module is told of the Site's own changes, never of a module's.
		told := parts
		if m.feature != "" {
			told = nil
		}
		h := a.cliOnly(site, m.Route, a.gate(site, m.Route, told, questions))
		if m.feature != "" {
			h = a.feature(site.Features, m.feature, h)
		}
		if err := add(m.Route, h); err != nil {
			return nil, err
		}
	}
	// The log stream is mankit's own feature streaming-logs (features.StreamingLogs), in every app's list, gated here like a part's route; an app without a list has no switch to read.
	logRoute := Route{Pattern: http.MethodGet + " " + LogsPath, Handler: a.logStream(site.Features, logPath)}
	h := http.Handler(logRoute.Handler)
	if site.Features != nil {
		h = a.feature(site.Features, features.StreamingLogs.ID, h)
	}
	if err := add(logRoute, h); err != nil {
		return nil, err
	}
	// Its history is gated by the same feature.
	historyRoute := Route{Pattern: http.MethodGet + " " + LogsHistoryPath, Handler: a.logHistory(logPath)}
	h = http.Handler(historyRoute.Handler)
	if site.Features != nil {
		h = a.feature(site.Features, features.StreamingLogs.ID, h)
	}
	if err := add(historyRoute, h); err != nil {
		return nil, err
	}
	listed := CommandsData{Command: a.command(), Commands: []CommandData{}}
	for _, c := range a.served(all) {
		listed.Commands = append(listed.Commands, CommandData{Name: c.name, CLIOnly: c.cliOnly, Variable: a.CLIOnlyVariable(c.name)})
	}
	mux.HandleFunc(http.MethodGet+" "+CommandsPath, func(w http.ResponseWriter, r *http.Request) {
		Write(w, r, http.StatusOK, CommandsKind, listed)
	})
	if mcpDoor != nil {
		mux.Handle(mcpPath, mcpDoor(all))
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, http.StatusNotFound, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s has no %s %s", a.command(), r.Method, r.URL.Path)))
	})
	if site.UI != nil {
		mux.Handle("/", site.UI)
	}
	return a.guard(dir, hosts, site.Name, a.choose(site.Name, mux)), nil
}

// Write answers kind with data, in the envelope and the contract the request was answered in.
func Write(w http.ResponseWriter, r *http.Request, status int, kind string, data any) {
	WriteNamed(w, r, "", status, kind, data)
}

// WriteNamed answers like Write, naming the thing the answer is about, such as a project when one server serves many.
func WriteNamed(w http.ResponseWriter, r *http.Request, name string, status int, kind string, data any) {
	if c, ok := r.Context().Value(answeredKey{}).(*Answered); ok {
		c.Status, c.Kind, c.Data = status, kind, data
	}
	s := answering(r, name)
	writeEnvelope(w, status, s.app.Answer(s.name, s.contract, kind, data))
}

// WriteError answers err with status, in the envelope, or as a readable page to a person's browser; an err that is not a *Problem is type failed.
func WriteError(w http.ResponseWriter, r *http.Request, status int, err error) {
	WriteErrorNamed(w, r, "", status, err)
}

// StatusOf is the HTTP status of err: not_found 404, refused 400, refused too_large 413, failed with reason feature_needs_values 503, anything else the server's own failure.
func StatusOf(err error) int {
	var p *problem.Problem
	if errors.As(err, &p) {
		switch p.Type {
		case problem.TypeNotFound:
			return http.StatusNotFound
		case problem.TypeRefused:
			if p.Reason == ReasonTooLarge {
				return http.StatusRequestEntityTooLarge
			}
			return http.StatusBadRequest
		case problem.TypeFailed:
			if p.Reason == features.ReasonNeedsValues {
				return http.StatusServiceUnavailable
			}
		}
	}
	return http.StatusInternalServerError
}

// WriteErrorNamed answers err like WriteError, naming the thing the answer is about.
func WriteErrorNamed(w http.ResponseWriter, r *http.Request, name string, status int, err error) {
	s := answering(r, name)
	s.app.writeRefusal(w, r, status, s.name, s.contract, err)
}

func writeEnvelope(w http.ResponseWriter, status int, e Envelope) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = Encode(w, e)
}

// state is what an answer needs to say where it comes from.
type state struct {
	app      App
	name     string
	contract string
}

type stateKey struct{}

// answering is the request's state, about the thing name when it is given, else the site's; a handler called outside Handler answers as an app without a name.
func answering(r *http.Request, name string) state {
	s, ok := r.Context().Value(stateKey{}).(state)
	if !ok {
		s = state{app: App{ID: "unknown", Version: "unknown"}, contract: "v1"}
	}
	if name != "" {
		s.name = name
	}
	return s
}

type stoppingKey struct{}

// StopOnShutdown makes Stopping close when srv begins to shut down; serve does it for its own server, an app that runs its own http.Server calls it once before serving.
func StopOnShutdown(srv *http.Server) {
	stopping := make(chan struct{})
	srv.BaseContext = func(net.Listener) context.Context {
		return context.WithValue(context.Background(), stoppingKey{}, stopping)
	}
	srv.RegisterOnShutdown(func() { close(stopping) })
}

// Stopping is closed once the server begins to stop, so a long answer such as a stream ends instead of holding the server open; outside serve it never closes.
func Stopping(r *http.Request) <-chan struct{} {
	ch, _ := r.Context().Value(stoppingKey{}).(chan struct{})
	return ch
}

// choose picks the contract an API reader asked for, or answers 406 with the ones the app answers; the page gets the default.
func (a App) choose(name string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked := ""
		if strings.HasPrefix(r.URL.Path, "/api/") {
			asked = strings.TrimSpace(r.Header.Get(ContractHeader))
		}
		contract, err := a.Contract(asked)
		// The version answer never refuses a contract: it is in the asked one when served, otherwise the newest (ADR-S03).
		if err != nil && r.URL.Path == "/api/version" {
			contract, err = a.Contract("")
		}
		if err != nil {
			fallback, _ := a.Contract("")
			a.writeRefusal(w, r, http.StatusNotAcceptable, name, fallback, err)
			return
		}
		// Each request gets its trace here, its headers' or its context's, so a handler's events and its change's share one (Trace, TraceOf).
		next.ServeHTTP(w, withTrace(r.WithContext(context.WithValue(r.Context(), stateKey{}, state{app: a, name: name, contract: contract}))))
	})
}

type part struct {
	id   string
	part Part
}

// attached is every module on the list that serve can use; a module serve cannot use is refused, so a wrong wiring shows at start.
func attached(list *features.List) ([]part, error) {
	if list == nil {
		return nil, nil
	}
	var out []part
	for _, p := range list.Parts() {
		sp, ok := p.Part.(Part)
		if !ok {
			return nil, fmt.Errorf("serve: the module of feature %s is not a serve.Part", p.ID)
		}
		out = append(out, part{id: p.ID, part: sp})
	}
	return out, nil
}

// mounted is a route and the feature whose module added it, "" for the Site's own.
type mounted struct {
	Route
	feature string
}

// mount is every route of site: its own, then each module's, Mounted once.
func mount(site Site, parts []part) ([]mounted, error) {
	all := make([]mounted, 0, len(site.Routes))
	for _, rt := range site.Routes {
		all = append(all, mounted{Route: rt})
	}
	for _, p := range parts {
		routes, err := p.part.Mount(site.Routes)
		if err != nil {
			return nil, fmt.Errorf("serve: feature %s: %w", p.id, err)
		}
		for _, rt := range routes {
			all = append(all, mounted{Route: rt, feature: p.id})
		}
	}
	return all, nil
}

// servedCommand is one command the routes name, as every door sees it (GET CommandsPath, mcp): one command on two routes is one command.
type servedCommand struct {
	name        string
	cliOnly     bool   // CLI only on this machine, read as the door starts
	changes     bool   // a route of it changes something (POST, PUT, PATCH, DELETE)
	destructive bool   // a change of it is to the system itself, or deletes, archives or closes
	feature     string // the feature whose module adds it, "" for the Site's own
	machine     bool   // for the machine itself, not the app's data (Route.Machine): no tool over /mcp
	noTool      bool   // kept off MCP (Route.NoTool): no tool over /mcp nor stdio
}

// served is every command the routes in all name, sorted by name.
func (a App) served(all []mounted) []servedCommand {
	byName := map[string]*servedCommand{}
	for _, m := range all {
		for _, name := range m.commands() {
			c := byName[name]
			if c == nil {
				c = &servedCommand{name: name, cliOnly: a.cliOnlyHere(name)}
				byName[name] = c
			}
			if m.changes() {
				c.changes = true
				switch m.Action.Type {
				case ask.Delete, ask.Archive, ask.Close:
					c.destructive = true
				}
				c.destructive = c.destructive || m.Action.System
			}
			if m.feature != "" {
				c.feature = m.feature
			}
			c.machine = c.machine || m.Machine
			c.noTool = c.noTool || m.NoTool
		}
	}
	out := make([]servedCommand, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		out = append(out, *byName[name])
	}
	return out
}

// feature serves next only while the feature id is on; off, the route answers as if it were not there, and broken, it names the values it misses.
// Off by a lock or this machine's variable, the answer carries Closed's reason and names what closes it, so a reader such as server events says so by the reason.
func (a App) feature(list *features.List, id string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		on, err := list.On(id)
		var nv *features.NeedsValues
		if errors.As(err, &nv) {
			err := problem.Fail(problem.TypeFailed, features.ReasonNeedsValues, nv.Error())
			WriteError(w, r, StatusOf(err), err)
			return
		}
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, problem.Fail(problem.TypeFailed, ReasonConfigUnreadable, fmt.Sprintf("the feature %s cannot be read: %v", id, err)))
			return
		}
		if !on {
			what := fmt.Sprintf("%s has no %s %s", a.command(), r.Method, r.URL.Path)
			off := problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s: the feature %s is off; `%s feature enable %s` switches it on", what, id, a.command(), id))
			var closed *problem.Problem
			if errors.As(a.Closed(list, id, what), &closed) {
				off = problem.Fail(problem.TypeNotFound, closed.Reason, closed.Detail)
			}
			WriteError(w, r, http.StatusNotFound, off)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Closed is the refusal, type refused, of opening the feature id while a lock or this machine's variable keeps it closed, or nil when none does; result says what refusing means, such as "switching it on would change nothing".
// A lock is feature_locked, naming the license's `license show` when the license is the lock (ADR-L2, G-STACK-19); the variable is feature_env_off, naming it (ADR-E9).
// It is the one text of both: `feature enable` refuses with it, and so does `mcp` as it starts.
func (a App) Closed(list *features.List, id, result string) error {
	lock, err := list.LockedBy(id)
	if err != nil {
		return err
	}
	if lock == features.License {
		return problem.Fail(problem.TypeRefused, features.ReasonLocked, fmt.Sprintf("the feature %s is closed by the license: no license opens it, so %s; `license show` says where it is unlocked from", id, result))
	}
	if lock != "" {
		return problem.Fail(problem.TypeRefused, features.ReasonLocked, fmt.Sprintf("the feature %s is locked by %s: no switch opens it, so %s", id, lock, result))
	}
	off, err := list.OffByEnv(id)
	if err != nil {
		return err
	}
	if off {
		name := a.FeatureOffVariable(id)
		return problem.Fail(problem.TypeRefused, features.ReasonEnvOff, fmt.Sprintf("the feature %s is off on this machine, as %s=%s says, so %s; unset %s and start again", id, name, features.OffValue, result, name))
	}
	return nil
}

// CheckFeatures refuses list when it holds a pro feature and no contract of the app answers mankit/v5, the one set whose FeatureList and LicenseShow have a pro tier.
// A contract on a set before v5 answers both without the pro features (features.StateList and licenses.Show ForMankit), so a released contract keeps its shape (CT-RULE-1); the license still gates the feature whatever contract a reader asks for.
// Handler checks the Site's list before it serves, and the things feature and license check theirs before they answer; a nil list holds nothing.
// It reads only the wiring (List.Features), never the store or a closer, so a store that cannot be read still fails per request, not here.
func (a App) CheckFeatures(list *features.List) error {
	if list == nil {
		return nil
	}
	if slices.ContainsFunc(a.Contracts, func(c Contract) bool { return mankitset.HasV5(c.mankit()) }) {
		return nil
	}
	for _, f := range list.Features() {
		if f.Tier == features.Pro {
			return fmt.Errorf("serve: the feature %s is %s, and no contract of the app answers mankit/v5, the one feature list with a %s tier; an older contract answers without it, so a contract that declares Mankit: \"v5\" comes with the app's next contract version (CT-RULE-1)", f.ID, features.Pro, features.Pro)
		}
	}
	return nil
}

// CLIOnlyValue is the one value of a CLI-only variable that makes its command CLI only; unset or any other value leaves the route served.
const CLIOnlyValue = "true"

// CLIOnlyVariable is the environment variable that makes command CLI only on this machine (ADR-S04): NW_{PRODUCT}_COMMAND_{COMMAND}_CLI_ONLY,
// PRODUCT as envProduct says, COMMAND the thing-first command in capitals with spaces and dashes as _:
// config apply on nw-designer is NW_DESIGNER_COMMAND_CONFIG_APPLY_CLI_ONLY, and work list on e-control-room NW_E_CONTROL_ROOM_COMMAND_WORK_LIST_CLI_ONLY.
// The name is built from the route's Command, so no app keeps a list of them; the CLI never reads it.
func (a App) CLIOnlyVariable(command string) string {
	return a.envProduct() + "_COMMAND_" + envWord(command) + "_CLI_ONLY"
}

// FeatureOffVariable is the environment variable that switches the feature id off on this machine (ADR-E9): NW_{PRODUCT}_FEATURE_{FEATURE}_OFF,
// PRODUCT as envProduct says, FEATURE the feature's id in capitals with dashes as _: streaming-events on nw-designer is NW_DESIGNER_FEATURE_STREAMING_EVENTS_OFF.
// An app hands it to features.EnvOff, which reads each once at start.
func (a App) FeatureOffVariable(id string) string {
	return a.envProduct() + "_FEATURE_" + envWord(id) + "_OFF"
}

// envProduct is NW_ and the PRODUCT of a machine's variables: the app's command without a leading nw-, else the whole command (its ID when it has none), in capitals with dashes as _.
func (a App) envProduct() string { return "NW_" + envWord(strings.TrimPrefix(a.command(), "nw-")) }

var envWords = strings.NewReplacer(" ", "_", "-", "_")

func envWord(s string) string { return strings.ToUpper(envWords.Replace(s)) }

// checkCommand refuses a route command whose CLI-only variable another command gives too, which variables holds so far: the variable could not say which it means.
func (a App) checkCommand(rt Route, variables map[string]string) error {
	for _, command := range rt.commands() {
		name := a.CLIOnlyVariable(command)
		if other, ok := variables[name]; ok && other != command {
			return fmt.Errorf("serve: route %q names the command %q, whose CLI-only variable %s is %q's too", rt.Pattern, command, name, other)
		}
		variables[name] = command
	}
	return nil
}

// cliOnlyHere reports whether this machine makes command CLI only now; a route that names no command never is.
func (a App) cliOnlyHere(command string) bool {
	return command != "" && os.Getenv(a.CLIOnlyVariable(command)) == CLIOnlyValue
}

// cliOnly refuses every request to rt with 403 while this machine makes its command CLI only, so nothing is asked or changed; the variable is read here, once, as the server starts, so changing it needs a restart.
// A route of Commands refuses only the requests whose command, as CommandFor names it, is CLI only, and, while any is, every request whose command CommandFor cannot tell.
func (a App) cliOnly(site Site, rt Route, next http.Handler) http.Handler {
	refuse := map[string]http.Handler{}
	for _, command := range rt.commands() {
		if a.cliOnlyHere(command) {
			refuse[command] = a.cliOnlyRefusal(command)
		}
	}
	switch {
	case len(refuse) == 0:
		return next
	case rt.CommandFor == nil:
		return refuse[rt.Command]
	}
	var names []string
	for _, command := range slices.Sorted(maps.Keys(refuse)) {
		names = append(names, a.CLIOnlyVariable(command)+"="+CLIOnlyValue)
	}
	// The page names the app's command alone, as which of the route's commands the request meant is not known.
	unknown := a.refusing(a.command(), problem.Fail(problem.TypeRefused, ReasonCLIOnly, fmt.Sprintf("%s: this route's command could not be told from the request, and %s makes some of its commands CLI only on this machine: run the command in a terminal", rt.Pattern, strings.Join(names, ", "))))
	log := site.Log
	if log == nil {
		log = os.Stderr
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		command, err := rt.commandOf(r, log)
		if err != nil {
			writeBodyError(w, r, err)
			return
		}
		if h, ok := refuse[command]; ok {
			h.ServeHTTP(w, r)
			return
		}
		if !slices.Contains(rt.Commands, command) {
			unknown.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// cliOnlyRefusal answers 403, reason cli_only, naming command's variable and the whole command to run.
func (a App) cliOnlyRefusal(command string) http.Handler {
	name := a.CLIOnlyVariable(command)
	run := a.command() + " " + command
	// A browser's page names the whole command to run, not the app's command alone.
	return a.refusing(run, problem.Fail(problem.TypeRefused, ReasonCLIOnly, fmt.Sprintf("%s is CLI only on this machine, as %s=%s says: run %s in a terminal; unset %s and restart the server to run it here", command, name, CLIOnlyValue, run, name)))
}

// refusing answers 403 with refusal, or to a person's browser as a page naming run, the command to run in a terminal.
func (a App) refusing(run string, refusal error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantsPage(r) {
			writePage(w, http.StatusForbidden, a.command(), run, "", problemOf(refusal))
			return
		}
		WriteError(w, r, http.StatusForbidden, refusal)
	})
}

// commandOf is the command CommandFor names for r, read from a copy of the body as actionOf reads it, so the handler still gets it whole; a CommandFor that panics is said on log and names none.
func (rt Route) commandOf(r *http.Request, log io.Writer) (command string, err error) {
	body, err := ReadBody(r)
	if err != nil {
		return "", err
	}
	read := r.Clone(r.Context())
	read.Body = io.NopCloser(bytes.NewReader(body))
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(log, "%s %s: the route's CommandFor failed: %v\n", r.Method, r.URL.Path, p)
			command, err = "", nil
		}
	}()
	return rt.CommandFor(read), nil
}

type answeredKey struct{}

// told runs the change, then tells each module of a change answered well, or that it missed one while its feature is off or broken; the answer is already sent, so a module never changes it.
func told(h http.HandlerFunc, rt Route, list *features.List, parts []part, log io.Writer) http.HandlerFunc {
	if len(parts) == 0 {
		return h
	}
	return func(w http.ResponseWriter, r *http.Request) {
		c := &Answered{Request: r, Route: rt}
		h(w, r.WithContext(context.WithValue(r.Context(), answeredKey{}, c)))
		// Status 0 here means the handler never called Write, so no module is told; statusWriter counts 0 as 200 because net/http sends 200 when nothing is written.
		if c.Status < 200 || c.Status > 299 {
			return
		}
		// The states are read once for every module; unreadable, every module hears it missed the change, and the log says why.
		states, err := list.States()
		if err != nil {
			fmt.Fprintf(log, "%s %s: the features cannot be read, so every module missed this change: %v\n", r.Method, r.URL.Path, err)
		}
		for _, p := range parts {
			if i := slices.IndexFunc(states, func(s features.State) bool { return s.ID == p.id }); i >= 0 && states[i].On && !states[i].Broken() {
				p.part.Changed(*c)
			} else {
				p.part.Skipped(*c)
			}
		}
	}
}

// statusWriter sees the status the handler answered; zero is none written yet, which net/http sends as 200.
// Handlers must reach Flush and Hijack through http.ResponseController: the wrapper hides direct interface assertions on the writer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer, for Flush and the like.
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// gate answers 428 with a Question to a change that asks and came without the user's yes, unless the user picked never for its type; the yes is confirm=<id> for the Question asked, once, or a program's confirm=yes with Bearer.
func (a App) gate(site Site, rt Route, parts []part, questions *ask.Questions) http.Handler {
	if !rt.changes() {
		return rt.Handler
	}
	log := site.Log
	if log == nil {
		log = os.Stderr
	}
	rt.Handler = withLog(told(rt.Handler, rt, site.Features, parts, log), log)
	// A change to the system itself is never remembered (G-STACK-13); without Site.Remember the app keeps no answer, so remember is a yes.
	// The answer is kept once the change worked (a 2xx), never before, by ask.Keep; a save that fails then is logged and the change stays.
	run := func(w http.ResponseWriter, r *http.Request, action ask.Action, remember bool) {
		sw := &statusWriter{ResponseWriter: w}
		rt.Handler(sw, r)
		worked := sw.status == 0 || sw.status >= 200 && sw.status <= 299
		if err := ask.Keep(action, remember, worked, site.Remember); err != nil {
			fmt.Fprintf(log, "%s %s: the change was made, but the answer for %s could not be saved: %v\n", r.Method, r.URL.Path, action.Type, err)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action, choice, asks, err := rt.actionOf(r, log)
		if err != nil {
			writeBodyError(w, r, err)
			return
		}
		if !asks {
			rt.Handler(w, r)
			return
		}
		// From here the request is asked, or resolved by the user's style; the handler reads it with Asked.
		r = r.WithContext(context.WithValue(r.Context(), askedKey{}, true))
		if choice != nil {
			choose(w, r, *choice, questions, run)
			return
		}
		if YesInOneCall(r) {
			// A program's yes in one call, its token in the header the guard checked.
			rt.Handler(w, r)
			return
		}
		confirm := r.URL.Query().Get(ConfirmParam)
		// The yes to the Question asked: taken once, for the same request; any other id asks again, as the token, not the id, is the guard.
		if confirm != "" {
			req, err := requestOf(r)
			if err != nil {
				writeBodyError(w, r, err)
				return
			}
			if asked, ok := questions.Take(confirm, req); ok {
				run(w, r, asked, r.URL.Query().Get(RememberParam) == RememberYes)
				return
			}
		}
		styles, read := map[ask.Type]ask.Style{}, site.Styles
		if rt.Gated {
			read = site.UserStyles
		}
		if read != nil {
			read, err := read()
			if err != nil {
				WriteError(w, r, http.StatusInternalServerError, problem.Fail(problem.TypeFailed, ReasonConfigUnreadable, err.Error()))
				return
			}
			styles = read
		}
		// G-STACK-13: the user may pick "not at all" for a type; Resolve never gives that for a change to the system itself.
		style, _ := ask.Resolve(action, styles)
		if style == ask.Never {
			rt.Handler(w, r)
			return
		}
		req, err := requestOf(r)
		if err != nil {
			writeBodyError(w, r, err)
			return
		}
		s := answering(r, "")
		writeEnvelope(w, http.StatusPreconditionRequired, s.app.question(s.name, s.contract, questions.Ask(action, style, req)))
	})
}

// choose asks the choose question c for r: a program's yes in one call takes c's suggested option, confirm=<id>&choice=<option> the option picked for the Question asked, once; anything else is 428 with the Question.
func choose(w http.ResponseWriter, r *http.Request, c ask.Choice, questions *ask.Questions, run func(http.ResponseWriter, *http.Request, ask.Action, bool)) {
	picked := func(option string) *http.Request {
		return r.WithContext(context.WithValue(r.Context(), chosenKey{}, option))
	}
	answered := func(option string, asked ask.Choice) *http.Request {
		p := picked(option)
		return p.WithContext(context.WithValue(p.Context(), askedChoiceKey{}, asked))
	}
	if YesInOneCall(r) {
		run(w, picked(c.Suggested), c.Action, false)
		return
	}
	req, err := requestOf(r)
	if err != nil {
		writeBodyError(w, r, err)
		return
	}
	if confirm := r.URL.Query().Get(ConfirmParam); confirm != "" {
		option := r.URL.Query().Get(ChoiceParam)
		if asked, ok := questions.TakeChoice(confirm, option, req); ok {
			if !asked.Same(c) {
				// The question asked is no longer the one ChoiceFor gives: the option was picked for another, so nothing is run.
				WriteError(w, r, http.StatusConflict, Unasked("the question", nil))
				return
			}
			run(w, answered(option, asked), asked.Action, false)
			return
		}
	}
	s := answering(r, "")
	// A choose question is question/v2's alone: a contract before envelope/v3 is refused before any question is kept.
	if err := s.app.choosable(s.contract); err != nil {
		WriteError(w, r, http.StatusNotAcceptable, err)
		return
	}
	q, err := questions.Choose(c, req)
	if err != nil {
		WriteError(w, r, http.StatusInternalServerError, problem.Fail(problem.TypeFailed, "", "nothing was changed: "+err.Error()))
		return
	}
	writeEnvelope(w, http.StatusPreconditionRequired, s.app.question(s.name, s.contract, q))
}

// choosable refuses contract when a choose question cannot be answered in it: question/v1, the Question before envelope/v3, has no style choose; the problem names the contracts that can.
func (a App) choosable(contract string) error {
	if nayweeForms(a.question("", contract, nil).form) {
		return nil
	}
	var can []string
	for _, c := range a.Contracts {
		if nayweeForms(a.question("", c.Version, nil).form) {
			can = append(can, c.Version)
		}
	}
	use := "none of its contracts can: it needs one on envelope/v3 or after"
	if len(can) > 0 {
		use = "ask with contract " + strings.Join(can, " or ")
	}
	return problem.Fail(problem.TypeUnsupportedContract, "", fmt.Sprintf("%s cannot ask a question with options in contract %s, whose Question has no style choose; %s", a.command(), contract, use))
}

// chosenKey is the context key of the option a choose question's answer picked.
type chosenKey struct{}

// Chosen is the option the person picked for the choose question (Route.ChoiceFor) serve's gate asked for r, or the suggested one for a program's yes in one call; empty for any other request.
func Chosen(r *http.Request) string {
	option, _ := r.Context().Value(chosenKey{}).(string)
	return option
}

// askedChoiceKey is the context key of the choose question an answer answered.
type askedChoiceKey struct{}

// AskedChoice is the choose question (Route.ChoiceFor) serve's gate asked and r answers, and true; false when serve asked none, a program's yes in one call included.
// ChoiceFor and the handler run apart, so the handler checks it again against its own plan, as it does for ActionFor: when the question it would ask now is not the same one (ask.Choice.Same), it writes nothing and answers Unasked.
func AskedChoice(r *http.Request) (ask.Choice, bool) {
	c, ok := r.Context().Value(askedChoiceKey{}).(ask.Choice)
	return c, ok
}

// question is the answer that carries q, a change waiting for a yes, about name in contract: in question/v2, or question/v1 for a contract on envelope/v1 or v2.
func (a App) question(name, contract string, q any) Envelope {
	e := a.Answer(name, contract, QuestionKind, q)
	e.APIVersion = QuestionAPIVersion
	if !nayweeForms(e.form) {
		e.APIVersion = ReleasedQuestionAPIVersion
	}
	return e
}

// askedKey marks in a request's context that serve's gate asked it, or resolved it by the user's style.
type askedKey struct{}

// logKey is the context key of the app's log in a change serve's gate hands on.
type logKey struct{}

// withLog hands log on to h in the request's context, for LogOf.
func withLog(h http.HandlerFunc, log io.Writer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h(w, r.WithContext(context.WithValue(r.Context(), logKey{}, log)))
	}
}

// LogOf is the app's log (Site.Log, else standard error) for r, a change serve's gate handed on, so a route says on it what went wrong beside its answer; standard error for any other request.
func LogOf(r *http.Request) io.Writer {
	if log, ok := r.Context().Value(logKey{}).(io.Writer); ok {
		return log
	}
	return os.Stderr
}

// Asked reports whether serve's gate asked the request r, or resolved it by the user's style, before its handler ran; a request that came with its yes counts as asked, whether confirm=<id> or confirm=yes with Bearer; it is false for a request ActionFor said asks nothing, and for a read.
// ActionFor or ChoiceFor and the handler run apart, so what they saw may have changed by then: a handler whose request was not asked writes only what nothing asks about: it checks again with the same check ActionFor or ChoiceFor made, and when a question has come up since, it writes nothing and answers Unasked.
func Asked(r *http.Request) bool {
	asked, _ := r.Context().Value(askedKey{}).(bool)
	return asked
}

// Unasked is the answer to a change serve did not ask, from err, the check ActionFor made run again now: the check's own Problem while it still refuses,
// else refused with reason changed, since what was refused when the request came would now go through without a yes; nothing is changed either way, and sending the request again asks.
// what names the thing, such as "the feature sync".
func Unasked(what string, err error) error {
	if err != nil {
		return err
	}
	return problem.Fail(problem.TypeRefused, store.ReasonChanged, what+" changed after the request came: it was not asked then, so nothing is changed; send the request again to be asked")
}

// ReadBody is r's body, read once within serve's cap and handed on whole; one past the cap is too_large, which StatusOf answers 413.
func ReadBody(r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, problem.Fail(problem.TypeRefused, ReasonTooLarge, fmt.Sprintf("the request body is larger than the %d bytes serve takes", tooLarge.Limit))
		}
		return nil, problem.Fail(problem.TypeFailed, "", "nothing was changed: the request body could not be read: "+err.Error())
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body, nil
}

// writeBodyError answers a body ReadBody could not take: 413 for one too large, 500 for one that could not be read.
func writeBodyError(w http.ResponseWriter, r *http.Request, err error) {
	WriteError(w, r, StatusOf(err), err)
}

// requestOf is what a yes to r binds to: its method, path, query without the answer's own words, body and type.
func requestOf(r *http.Request) (ask.Request, error) {
	body, err := ReadBody(r)
	if err != nil {
		return ask.Request{}, err
	}
	q := r.URL.Query()
	q.Del(ConfirmParam)
	q.Del(RememberParam)
	q.Del(ChoiceParam)
	return ask.Request{Method: r.Method, Path: r.URL.Path, Query: q, Body: body, ContentType: r.Header.Get("Content-Type")}, nil
}

// actionOf is the change the request r makes on rt, and whether it asks: ActionFor's when set, with rt's type for one it does not know, and never lowered from a change to the system itself;
// with ChoiceFor it is ChoiceFor's choose question, its action set so too, and c is that question, nil for a yes.
func (rt Route) actionOf(r *http.Request, log io.Writer) (a ask.Action, c *ask.Choice, asks bool, err error) {
	if rt.ActionFor == nil && rt.ChoiceFor == nil {
		return rt.Action, nil, true, nil
	}
	body, err := ReadBody(r)
	if err != nil {
		return ask.Action{}, nil, false, err
	}
	read := r.Clone(r.Context())
	read.Body = io.NopCloser(bytes.NewReader(body))
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(log, "%s %s: the route's ActionFor failed: %v\n", r.Method, r.URL.Path, p)
			a, c, asks, err = ask.Action{}, nil, false, problem.Fail(problem.TypeFailed, "", fmt.Sprintf("nothing was changed: %s %s could not say what it changes", r.Method, r.URL.Path))
		}
	}()
	if rt.ChoiceFor != nil {
		var choice ask.Choice
		choice, asks = rt.ChoiceFor(read)
		c = &choice
		a = choice.Action
	} else {
		a, asks = rt.ActionFor(read)
	}
	if !ask.ValidType(string(a.Type)) {
		a.Type = rt.Action.Type
	}
	a.System = a.System || rt.Action.System
	asks = asks || a.System
	if c != nil {
		c.Action = a
		// One check for every choose question, before any answer, a program's yes in one call included: a choice no one can answer is the route's failure, as a panic is.
		if err := c.Check(); asks && err != nil {
			fmt.Fprintf(log, "%s %s: the route's ChoiceFor gave a question no one can answer: %v\n", r.Method, r.URL.Path, err)
			return ask.Action{}, nil, false, problem.Fail(problem.TypeFailed, "", fmt.Sprintf("nothing was changed: %s %s asked a question no one can answer", r.Method, r.URL.Path))
		}
	}
	return a, c, asks, nil
}

func (rt Route) method() string {
	method, _, _ := strings.Cut(rt.Pattern, " ")
	return method
}

// commands is every command rt names: its Command, or its Commands.
func (rt Route) commands() []string {
	if rt.Command != "" {
		return []string{rt.Command}
	}
	return rt.Commands
}

// changes reports whether rt changes something: a POST, PUT, PATCH or DELETE that is not Reads.
func (rt Route) changes() bool { return writing[rt.method()] && !rt.Reads }

// commandWords is the form of Route.Command: thing-first words in small letters, one space apart, as a CLI-only variable is built from them.
var commandWords = regexp.MustCompile(`^[a-z][a-z0-9-]*( [a-z][a-z0-9-]*)*$`)

// check refuses a route serve cannot guard: one without a method, outside /api/, a change without its action type, a read with what only a change takes, a Machine or NoTool route without its command, Commands without CommandFor, beside a Command or naming one twice, or a command not in thing-first words.
func (rt Route) check() error {
	method, path, ok := strings.Cut(rt.Pattern, " ")
	changes := rt.changes()
	switch {
	case !ok || !writing[method] && method != http.MethodGet && method != http.MethodHead:
		return fmt.Errorf("serve: route %q needs a method: GET, HEAD, POST, PUT, PATCH or DELETE", rt.Pattern)
	case !strings.HasPrefix(path, "/api/"):
		return fmt.Errorf("serve: route %q is not under /api/", rt.Pattern)
	case path == "/api/version" || path == CommandsPath:
		return fmt.Errorf("serve: route %q is answered by serve", rt.Pattern)
	case rt.Handler == nil:
		return fmt.Errorf("serve: route %q has no handler", rt.Pattern)
	case rt.Reads && method != http.MethodPost:
		return fmt.Errorf("serve: route %q is Reads, which is for a POST alone", rt.Pattern)
	case changes && !ask.ValidType(string(rt.Action.Type)):
		return fmt.Errorf("serve: change %q needs its action type, one of %v", rt.Pattern, ask.Types())
	case !changes && rt.Action.Type != "":
		return fmt.Errorf("serve: read %q never asks, so it takes no action type", rt.Pattern)
	case !changes && rt.Gated:
		return fmt.Errorf("serve: read %q never asks, so it is not Gated", rt.Pattern)
	case !changes && (rt.ActionFor != nil || rt.ChoiceFor != nil):
		return fmt.Errorf("serve: read %q never asks, so it takes no ActionFor or ChoiceFor", rt.Pattern)
	case rt.ActionFor != nil && rt.ChoiceFor != nil:
		return fmt.Errorf("serve: route %q takes ActionFor or ChoiceFor, not both", rt.Pattern)
	case !changes && rt.Changes.Thing != "":
		return fmt.Errorf("serve: read %q changes nothing", rt.Pattern)
	case rt.Changes.Thing != "" && rt.Changes.ID == nil:
		return fmt.Errorf("serve: change %q says the thing it changes but not how to find its id", rt.Pattern)
	case rt.Command != "" && len(rt.Commands) > 0:
		return fmt.Errorf("serve: route %q names a Command and Commands; a route of one command names it as Command", rt.Pattern)
	case len(rt.Commands) > 0 != (rt.CommandFor != nil):
		return fmt.Errorf("serve: route %q needs Commands and CommandFor together: CommandFor names which of Commands a request runs", rt.Pattern)
	case rt.Machine && len(rt.commands()) == 0:
		return fmt.Errorf("serve: route %q is Machine but names no command", rt.Pattern)
	case rt.NoTool && len(rt.commands()) == 0:
		return fmt.Errorf("serve: route %q is NoTool but names no command", rt.Pattern)
	}
	for i, command := range rt.commands() {
		if !commandWords.MatchString(command) {
			return fmt.Errorf("serve: route %q names the command %q, which is not thing-first words in small letters, such as config apply", rt.Pattern, command)
		}
		if slices.Contains(rt.Commands[:i], command) {
			return fmt.Errorf("serve: route %q names the command %q twice in Commands", rt.Pattern, command)
		}
	}
	return nil
}
