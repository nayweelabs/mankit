// Package events is an app's live events: CloudEvents 1.0 in structured JSON, checked against the app's catalog,
// sent on GET /api/events as Server-Sent Events through serve. It is a feature of its own: attached to the app's feature list,
// it hears of each change through serve (Config.Causes), so a handler calls it only to tell more than its change's one event (Tell),
// work with no request tells its events by its context (TellContext), a caller that keeps the event it told, such as noticehub, takes TellEvent, and a Source finds changes no request made;
// a told event shares the trace of its request, or of the work its context carries (serve.TraceOf, serve.WithTrace).
// Removing it touches only the list and the code that tells.
package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/historypage"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/serve"
)

// Feature is streaming events for the app's list: GET /api/events, the live stream of the server's own events, free on every tier (its Tier left zero, features.Free) and on until switched off (ADR-E9).
// serve gates the stream and Changed by it like any part's: off, there is no stream and the broker is not fed; NW_<PRODUCT>_FEATURE_STREAMING_EVENTS_OFF=true closes it on a machine.
var Feature = features.Feature{ID: "streaming-events", Title: "Streaming events", Covers: "GET /api/events, the live stream of the server's own events, and GET /api/events/history, those it keeps"}

// Event is one CloudEvent 1.0 in structured JSON with the distributed tracing extension (contracts event/v1),
// and with Config.Actor, who caused it (contracts event/v2).
// It is also the event/v3 event, event/v2 with markers: the wire carries no event version, so an app declaring its events on event/v3 gets the same event.
type Event struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Subject         string          `json:"subject"`
	Time            time.Time       `json:"time"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
	TraceParent     string          `json:"traceparent"`
	TraceState      string          `json:"tracestate,omitempty"`
	Actor           string          `json:"actor,omitempty"`
	ActorSource     string          `json:"actorsource,omitempty"`
}

// Gapped ends the type of the event a stream gets when it missed events: <product>.stream.gapped, subject stream (contracts mankit/v1).
const Gapped = "stream.gapped"

// Gap is the data of the gapped event: the last event this server knows the client had (empty when it is not one of this server's),
// and the oldest event still kept (empty when none is). The client reloads its state.
type Gap struct {
	LastKnown  string `json:"lastKnown"`
	OldestKept string `json:"oldestKept,omitempty"`
}

// ReasonTooManyStreams is the reason events refuses a stream with, type refused: the request is not taken while the server keeps its most streams; a program decides by type and reason, never by the detail.
const ReasonTooManyStreams = serve.ReasonTooManyStreams

// ErrNotInCatalog is an event type the app did not declare; a program tells it by errors.Is, never by the message.
var ErrNotInCatalog = errors.New("not in the app's event catalog")

// ErrNotAttached is a feature list events was not attached to (Attach), so Tell has no broker to send through; a program tells it by errors.Is.
var ErrNotAttached = errors.New("events is not attached to the feature list")

// ErrNotAThing is a thing events does not take, as Tell refuses it: more than 64 characters, only dots, or other than letters, digits, '.', '_' and '-'; a program tells it by errors.Is.
var ErrNotAThing = errors.New("a thing events does not take (at most 64 letters, digits, '.', '_' and '-', not only dots)")

// Config is what an app tells events about itself.
type Config struct {
	Product string // the product ID: the first part of every type and of the source
	Thing   string // the thing served, the source's second part (/<product>/<thing>); empty is Product
	// ThingFor is the thing a change is about, read from its routed request, such as its project when one server serves many (ADR-S08); nil or "" keeps Thing.
	ThingFor func(*http.Request) string
	Catalog  []string         // every type the app sends, <product>.<thing>.<verb> with the verb in the past
	Causes   map[string]Cause // the event each change route causes, by the route's pattern
	// Source finds events no route causes, such as a change made outside the server; the broker runs it while a stream is open.
	Source    Source
	Heartbeat time.Duration // how often an idle stream gets a comment, and the feature is asked again; zero is 15s
	Keep      int           // how many events are kept for Last-Event-ID; zero is 256
	Streams   int           // how many streams may be open at once; zero is 64
	// Actor stamps every event with who made the change it reports (G-STACK-20), as contracts event/v2 says: a route's, the actor of its request
	// (the NW-Actor header of a signed-in request, else who runs the server, which made it); a Source's, Found.Actor, read from the store's change log (store.Scope.WhoLeft),
	// and none when the Source names none, such as an edit made outside the store; the server's own events, the gapped one, who runs the server.
	// Off sends event/v1, for an app whose contract's events still name it, as event/v1 takes no field beyond its own.
	Actor bool
}

// Cause is the event a change route causes; the route's serve.Change gives the subject.
type Cause struct {
	Type string             // in the catalog, and its thing is the one the route changes
	Data func(data any) any // the event's data from the answer's data; nil is the answer's data
}

// A Source finds events no change route causes, such as a file changed by another program; the broker runs it while at least one stream is open,
// so an app looks for changes only while somebody listens, and stops it when the last stream ends or the feature goes off. Runs never overlap: a new one starts once the one before has returned.
// It runs until ctx ends, and must return promptly once it does; it gives each event it finds to send. It never writes to a stream, so the broker stays the only sender: it checks each against the catalog, numbers it, keeps it and sends it, and drops a send from a run that was stopped.
// A run starts knowing nothing of the changes made while nobody listened: the broker starts a new run of event ids when the last stream ends, so a stream that comes back with an id from before gets the gapped event and reads everything again, and a new stream reads everything as it opens. A panic in a Source is said once in the log and ends its run; the next stream starts it again.
type Source func(ctx context.Context, send func(Found))

// Found is one event a Source found.
type Found struct {
	Type    string // in the catalog
	Thing   string // the thing it is about, the source's second part, such as a project; empty is the context's thing (WithThing) where one is told, else Config.Thing
	Subject string // the id of the thing that changed
	Data    any    // the event's data
	// Actor is who made the change, such as store.Scope.WhoLeft's for the key and what the Source found there; empty names nobody, and the event has no actor.
	Actor actor.Actor
}

// broker builds an app's events and sends each to every open stream, keeping the last few for a stream that comes back.
type broker struct {
	cfg    Config
	list   *features.List
	source string
	log    io.Writer
	actor  actor.Actor // who runs the server, the actor of an event no change names; empty without Config.Actor

	saidMu sync.Mutex
	said   map[string]bool // the ThingFor answers already said in the log, so a bad one is said once

	mu   sync.Mutex
	run  string
	seq  uint64
	kept []frame
	subs map[chan []byte]struct{}
	// stopSource ends the running Source; nil while none runs.
	stopSource context.CancelFunc
	// sourceRun counts the Source's runs, so a send from a run that was stopped is dropped.
	sourceRun uint64
	// sourceDone is closed when the latest run has returned, so the next waits for it.
	sourceDone chan struct{}
	// hist is the event history on disk while a server records it (Record); nil keeps events in memory only, as in a CLI process.
	hist *history
	// pages counts the history pages being read (historyPage).
	pages historypage.Gate
}

// frame is one event as the stream sends it, and its seq in its run; holeBefore marks the first event the history keeps after a hole.
type frame struct {
	id         string
	text       []byte
	seq        uint64
	holeBefore bool
}

var (
	productPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	thingPattern   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	typePattern    = regexp.MustCompile(`^[a-z][a-z0-9-]*\.[a-z][a-z0-9-]*\.[a-z][a-z0-9-]*$`)
)

// Attach puts live events on the app's feature list, which must hold Feature; serve then adds GET /api/events and tells events of each change.
// It refuses a product, thing or type that breaks the event names (ADR-E2), and a cause whose type is not in the catalog.
func Attach(list *features.List, cfg Config) error {
	if !productPattern.MatchString(cfg.Product) {
		return fmt.Errorf("events: product %q is not a product ID", cfg.Product)
	}
	if cfg.Thing == "" {
		cfg.Thing = cfg.Product
	}
	if !thingPattern.MatchString(cfg.Thing) {
		return fmt.Errorf("events: thing %q may hold only letters, digits, '.', '_' and '-'", cfg.Thing)
	}
	for _, t := range cfg.Catalog {
		if !typePattern.MatchString(t) || !strings.HasPrefix(t, cfg.Product+".") {
			return fmt.Errorf("events: catalog type %q is not %s.<thing>.<verb>", t, cfg.Product)
		}
	}
	for pattern, c := range cfg.Causes {
		if !slices.Contains(cfg.Catalog, c.Type) {
			return fmt.Errorf("events: route %q causes %q: %w", pattern, c.Type, ErrNotInCatalog)
		}
	}
	if list == nil {
		return errors.New("events: needs the app's feature list")
	}
	if cfg.Heartbeat <= 0 {
		cfg.Heartbeat = 15 * time.Second
	}
	if cfg.Keep <= 0 {
		cfg.Keep = 256
	}
	if cfg.Streams <= 0 {
		cfg.Streams = 64
	}
	b := newBroker(cfg)
	b.list = list
	if cfg.Actor {
		b.actor = actor.Who()
	}
	if err := list.Attach(Feature.ID, b); err != nil {
		return fmt.Errorf("events: %w", err)
	}
	return nil
}

// newBroker is the broker of cfg, whose Thing is set, on no list yet: the one place its source, /<product>/<thing>, is made.
func newBroker(cfg Config) *broker {
	return &broker{cfg: cfg, source: "/" + cfg.Product + "/" + cfg.Thing, log: os.Stderr, run: newRun(), subs: map[chan []byte]struct{}{}}
}

// unsentLocked is the event typ from source would be while nobody can be told, numbered in a run of its own, as Skipped starts one, so a stream that comes back after it gets the gapped event; the lock is held.
func (b *broker) unsentLocked(tp, ts, source, typ, subject string, data any, who actor.Actor) (Event, error) {
	b.forgetLocked()
	b.seq++
	if subject == "" {
		return Event{}, fmt.Errorf("events: %s: its subject is empty", typ)
	}
	e, _, err := b.event(tp, ts, source, b.run+"-"+strconv.FormatUint(b.seq, 10), typ, subject, data, who)
	if err != nil {
		return Event{}, fmt.Errorf("events: %s: its data is not JSON: %w", typ, err)
	}
	return e, nil
}

// newRun names a run of events: a stream that comes back with an id of another run missed events, and gets the gapped event.
func newRun() string {
	run := make([]byte, 8)
	_, _ = rand.Read(run)
	return hex.EncodeToString(run)
}

// Mount refuses a cause whose route is not a change of the thing its type names, and adds the stream and the history page.
func (b *broker) Mount(routes []serve.Route) ([]serve.Route, error) {
	for pattern, c := range b.cfg.Causes {
		i := slices.IndexFunc(routes, func(rt serve.Route) bool { return rt.Pattern == pattern })
		if i < 0 {
			return nil, fmt.Errorf("events: no route %q causes %s", pattern, c.Type)
		}
		if thing := strings.Split(c.Type, ".")[1]; routes[i].Changes.Thing != thing {
			return nil, fmt.Errorf("events: route %q causes %s, so it must say it changes %s", pattern, c.Type, thing)
		}
	}
	return []serve.Route{b.route(), b.historyRoute()}, nil
}

// Changed sends the event the change's route causes. One that cannot be built is said on stderr, without its data,
// and takes its place as a gapped event, so a stream knows it missed one.
func (b *broker) Changed(a serve.Answered) {
	c, ok := b.cfg.Causes[a.Route.Pattern]
	if !ok {
		return
	}
	data := a.Data
	if c.Data != nil {
		data = c.Data(a.Data)
	}
	// Before publish takes the lock, so a slow or failing ThingFor never runs under it.
	source := b.sourceOf(a.Request)
	who := b.actor
	if a.Request != nil {
		who = actor.Of(a.Request.Context())
	}
	tp, ts := serve.Trace(a.Request)
	if _, err := b.publish(tp, ts, source, c.Type, a.Route.Changes.ID(a.Data), data, who); err != nil {
		fmt.Fprintf(b.log, "events: %s from %s was not sent: %v\n", c.Type, a.Route.Pattern, err)
	}
}

// Tell sends the catalog event f while answering r, for a handler whose change is more than one route's one event (Config.Causes), such as one event per step, of any type in the catalog.
// It goes through the broker as a change's event does: numbered, kept, sent to every open stream, its data redacted, and a gapped event in its place when it cannot be built, which Tell answers as an error.
// It is traced by r as a change's event is: r's traceparent and tracestate, or when r has none valid, the one new trace serve made for r on its first use (serve.Trace),
// so every Tell in one request and the change's own event share one trace. The actor is r's (actor.Of) unless f.Actor names one; the source is f.Thing's, else that of r's context (WithThing), else ThingFor(r)'s, else Thing's.
// It refuses a type not in the catalog (ErrNotInCatalog), a thing events does not take (ErrNotAThing), and a list events was not attached to (ErrNotAttached).
// While the feature is off or broken it sends nothing and answers nil, as a change is Skipped: every stream that comes back gets the gapped event.
// A told event is sent when Tell is called, whatever the handler answers after: a handler that then fails leaves its told events sent, and only its change's own event unsent.
// A nil r is work without a request: its event has a trace of its own, Config.Actor's actor unless f.Actor names one, and f.Thing's source, else Thing's.
// Tell is TellContext on r's context with r's trace (serve.WithTrace), and f.Thing filled by ThingFor(r) when it is empty; ThingFor runs only for an event the checks let through.
func Tell(list *features.List, r *http.Request, f Found) error {
	b := brokerOf(list)
	if b == nil {
		return ErrNotAttached
	}
	ctx, thing := context.Context(nil), func() string { return "" }
	if r != nil {
		tp, ts := serve.Trace(r)
		ctx, thing = serve.WithTrace(r.Context(), tp, ts), func() string { return b.thingOf(r) }
	}
	_, _, err := tell(ctx, b, f, thing, false)
	return err
}

// TellContext sends the catalog event f for work with no request, such as a start that shows a waiting upgrade report, as Tell does for a request: checked, numbered, kept, sent to every open stream and redacted, with the same errors.
// It is traced by ctx: serve.TraceOf(ctx) when it answers one, else one new trace for this call alone. A caller that sends several events for one piece of work gives ctx a trace first with serve.WithTrace, so they share it.
// The actor is f.Actor when it names one, else ctx's (actor.Of: who runs the server when ctx names nobody). The source is f.Thing's, else ctx's thing (WithThing); with neither it is Config.Thing's, as a Source's is, since there is no request for ThingFor to read.
// While the feature is off or broken it sends nothing and answers nil, as Tell; a nil ctx is work with no context, with a trace of its own and Config.Actor's actor, as a nil r's Tell, and never panics.
func TellContext(ctx context.Context, list *features.List, f Found) error {
	b := brokerOf(list)
	if b == nil {
		return ErrNotAttached
	}
	_, _, err := tell(ctx, b, f, func() string { return "" }, false)
	return err
}

// TellEvent tells the catalog event f as TellContext does, traced by ctx, and answers the event built as a sent one is, and whether it was sent,
// for a caller that keeps the event it told, such as noticehub's log line. While the feature is off or broken nobody is told, yet the event is answered all the same, with sent false and no error,
// so the caller keeps one shape. A nil list, or one events was not attached to, tells nobody and builds the event too: f.Type needs only the event names' form, <product>.<thing>.<verb>,
// the source is /<product>/<product> unless f.Thing or ctx's thing (WithThing) names one, and the event names no actor, neither ctx's nor f.Actor's, as a zero Config (Actor false) says.
func TellEvent(ctx context.Context, list *features.List, f Found) (e Event, sent bool, err error) {
	b := brokerOf(list)
	if b == nil {
		if !typePattern.MatchString(f.Type) {
			return Event{}, false, fmt.Errorf("events: type %q is not <product>.<thing>.<verb>", f.Type)
		}
		product, _, _ := strings.Cut(f.Type, ".")
		b = newBroker(Config{Product: product, Thing: product, Catalog: []string{f.Type}})
	}
	return tell(ctx, b, f, func() string { return "" }, true)
}

// tell is Tell, TellContext and TellEvent, the one home of a told event: it checks f, then, while the feature is on, sends it traced by ctx and answers it with sent true.
// While the feature is off or broken it sends nothing and forgets, so every stream that comes back gets the gapped event; with build it still answers the event f would be, numbered in a run of its own (TellEvent), else none and nil (Tell, TellContext).
// Whether it is served is asked under the lock, so a stream that opens after a switch-on is never forgotten by an event told while it was off.
// An empty f.Thing takes ctx's (WithThing), checked as f.Thing is; thing names the source of one still empty, and runs only once the checks let f through and it can be sent or built, before the lock is taken.
// The actor is one rule, a change's: f.Actor when it names one, else ctx's (actor.Of), else with no ctx at all Config.Actor's, the broker's actor.
// The trace is ctx's (serve.TraceOf), else one new trace for this call alone.
func tell(ctx context.Context, b *broker, f Found, thing func() string, build bool) (Event, bool, error) {
	if !slices.Contains(b.cfg.Catalog, f.Type) {
		return Event{}, false, fmt.Errorf("events: %s: %w", f.Type, ErrNotInCatalog)
	}
	if f.Thing == "" {
		f.Thing = thingIn(ctx)
	}
	if f.Thing != "" && !validThing(f.Thing) {
		return Event{}, false, fmt.Errorf("events: %s is about %q: %w", f.Type, f.Thing, ErrNotAThing)
	}
	// Before the lock, so a slow or failing ThingFor never runs under it, and only when the event can be sent or built.
	asked := build || (b.list != nil && b.served())
	if asked && f.Thing == "" {
		f.Thing = thing()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	on := b.list != nil && b.served()
	switch {
	case !on && !build:
		b.forgetLocked()
		return Event{}, false, nil
	case !asked:
		// Told while off, switched on since: it is not sent, and the streams opened since are kept.
		return Event{}, false, nil
	}
	source := b.source
	if f.Thing != "" {
		source = "/" + b.cfg.Product + "/" + f.Thing
	}
	who := f.Actor
	if who.Name == "" {
		who = b.actor
		if ctx != nil {
			who = actor.Of(ctx)
		}
	}
	tp, ts, ok := serve.TraceOf(ctx)
	if !ok {
		tp, ts = serve.Trace(nil)
	}
	if !on {
		e, err := b.unsentLocked(tp, ts, source, f.Type, f.Subject, f.Data, who)
		return e, false, err
	}
	e, err := b.publishLocked(tp, ts, source, f.Type, f.Subject, f.Data, who)
	if err != nil {
		return Event{}, false, fmt.Errorf("events: %s was not sent: %w", f.Type, err)
	}
	return e, true, nil
}

// thingKey is the context key of the thing WithThing names.
type thingKey struct{}

// WithThing is ctx naming thing, such as a project, as the thing its told events are about: Tell, TellContext and TellEvent take it for an f.Thing left empty,
// so a caller that tells through another package, such as noticehub, names the thing without a field of its own. A set f.Thing wins; an empty thing names none, which keeps Config.Thing (or Tell's ThingFor(r)).
// It is checked as f.Thing is: one events does not take is refused (ErrNotAThing). An empty thing answers ctx unchanged, so it never hides a thing set further out;
// a nil ctx is context.Background(), so it never panics.
func WithThing(ctx context.Context, thing string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if thing == "" {
		return ctx
	}
	return context.WithValue(ctx, thingKey{}, thing)
}

// thingIn is the thing WithThing put on ctx, empty when none.
func thingIn(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	thing, _ := ctx.Value(thingKey{}).(string)
	return thing
}

// ThingOf is the thing the events attached to list name for r through Config.ThingFor, as a change of r is about (ADR-S08), empty when none or when events is not attached;
// a ThingFor that panics or answers a thing events does not take names none, and is said once per answer, as for a change. A handler that tells through another package hands it on with WithThing.
func ThingOf(list *features.List, r *http.Request) string {
	b := brokerOf(list)
	if b == nil {
		return ""
	}
	return b.thingOf(r)
}

// brokerOf is the broker attached to list, nil when events is not.
func brokerOf(list *features.List) *broker {
	if list == nil {
		return nil
	}
	for _, p := range list.Parts() {
		if p.ID == Feature.ID {
			b, _ := p.Part.(*broker)
			return b
		}
	}
	return nil
}

// Skipped forgets everything: a change went by while the feature was off, so every stream that comes back gets the gapped event.
func (b *broker) Skipped(serve.Answered) { b.forget() }

// SwitchedOff lets go of every stream and kept event as soon as the owner switches the feature off.
func (b *broker) SwitchedOff() { b.forget() }

// served says whether the stream runs: the feature is on.
func (b *broker) served() bool {
	on, err := b.list.On(Feature.ID)
	return err == nil && on
}

// publish builds the event typ about subject with data, traced by tp and ts, the trace of the work that caused it, sends it to every open stream and answers it.
// An event that cannot be built takes its place as a gapped event.
func (b *broker) publish(tp, ts, source, typ, subject string, data any, who actor.Actor) (Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.publishLocked(tp, ts, source, typ, subject, data, who)
}

// publishLocked is publish under the lock already held.
func (b *broker) publishLocked(tp, ts, source, typ, subject string, data any, who actor.Actor) (Event, error) {
	b.seq++
	id := b.run + "-" + strconv.FormatUint(b.seq, 10)
	why := "its subject is empty"
	if subject != "" {
		e, text, err := b.event(tp, ts, source, id, typ, subject, data, who)
		if err == nil {
			b.keep(frame{id: id, text: text, seq: b.seq})
			return e, nil
		}
		why = "its data is not JSON"
	}
	gap := Gap{}
	if len(b.kept) > 0 {
		gap.LastKnown = b.kept[len(b.kept)-1].id
	}
	_, text, err := b.event(tp, ts, source, id, b.cfg.Product+"."+Gapped, "stream", gap, b.actor)
	if err != nil {
		return Event{}, err
	}
	b.keep(frame{id: id, text: text, seq: b.seq})
	return Event{}, fmt.Errorf("%s; streams got %s", why, Gapped)
}

// keep adds f to the kept events, and to the history while a server records it, and sends it to every open stream.
func (b *broker) keep(f frame) {
	if b.hist != nil {
		b.hist.pend(f)
	}
	b.kept = append(b.kept, f)
	if len(b.kept) > b.cfg.Keep {
		b.kept = slices.Delete(b.kept, 0, len(b.kept)-b.cfg.Keep)
	}
	for ch := range b.subs {
		select {
		case ch <- f.text:
		default:
			// A stream that cannot keep up is ended; it comes back with Last-Event-ID and gets what it missed.
			delete(b.subs, ch)
			close(ch)
		}
	}
}

// event is one event from source as a stream frame, traced by tp and ts (every event carries traceparent, ADR-E6), its data without a secret (redact.JSON), a secret key's value hidden whole, naming who made it with Config.Actor; an empty who leaves actor and actorsource out, as event/v2 allows the pair left out.
func (b *broker) event(tp, ts, source, id, typ, subject string, data any, who actor.Actor) (Event, []byte, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, nil, err
	}
	// Scrubbed before it is kept, so neither a stream nor a replay ever sends a secret the data quotes.
	raw = redact.JSON(raw, true)
	if !b.cfg.Actor {
		who = actor.Actor{}
	}
	e := Event{
		SpecVersion: "1.0", ID: id, Source: source, Type: typ, Subject: subject,
		Time: time.Now().UTC(), DataContentType: "application/json", Data: raw, TraceParent: tp, TraceState: ts,
		Actor: who.Name, ActorSource: who.Source,
	}
	text, err := json.Marshal(e)
	if err != nil {
		return Event{}, nil, err
	}
	return e, []byte("id: " + id + "\ndata: " + string(text) + "\n\n"), nil
}

// sourceOf is the event's source: /<product>/<thing>, the thing the change is about when ThingFor names one that keeps the event names whole, else Thing.
// A ThingFor that panics or answers a name events does not take keeps Thing, and is said once per answer.
func (b *broker) sourceOf(r *http.Request) string {
	if thing := b.thingOf(r); thing != "" {
		return "/" + b.cfg.Product + "/" + thing
	}
	return b.source
}

// thingOf is the thing ThingFor names for r when it keeps the event names whole, else empty, which is Thing.
func (b *broker) thingOf(r *http.Request) (thing string) {
	if b.cfg.ThingFor == nil || r == nil {
		return ""
	}
	defer func() {
		if p := recover(); p != nil {
			b.say(fmt.Sprint(p), "panicked with")
			thing = ""
		}
	}()
	thing = b.cfg.ThingFor(r)
	if thing != "" && !validThing(thing) {
		b.say(thing, "answered a thing events does not take (at most 64 letters, digits, '.', '_' and '-', not only dots):")
		return ""
	}
	return thing
}

// maxThing is the longest thing ThingFor or a Source may name, so a source stays a short path segment.
const maxThing = 64

// validThing says whether a thing keeps the event names whole: at most 64 letters, digits, '.', '_' and '-', not only dots.
func validThing(thing string) bool {
	return len(thing) <= maxThing && strings.Trim(thing, ".") != "" && thingPattern.MatchString(thing)
}

// say logs a ThingFor answer events did not take, once per answer and cut to 64 characters, so a bad value from every request does not fill the log.
func (b *broker) say(answer, what string) {
	cut := answer
	if len(cut) > maxThing {
		cut = cut[:maxThing] + "…"
	}
	b.saidMu.Lock()
	defer b.saidMu.Unlock()
	if b.said[cut] {
		return
	}
	if b.said == nil {
		b.said = map[string]bool{}
	}
	b.said[cut] = true
	fmt.Fprintf(b.log, "events: ThingFor %s %q; the event names %s\n", what, cut, b.source)
}

// sayOnce logs what events did not take from a Source, once per message, so a bad value from every look does not fill the log.
func (b *broker) sayOnce(what string) {
	b.saidMu.Lock()
	defer b.saidMu.Unlock()
	if b.said == nil {
		b.said = map[string]bool{}
	}
	if b.said[what] {
		return
	}
	b.said[what] = true
	fmt.Fprintf(b.log, "events: %s\n", what)
}

var errTooManyStreams = errors.New("too many streams")

// subscribe opens a stream: the kept events after last, then every new one. A last older than the ring is looked up in the history while a server records it,
// through this server's runs since last's, so a stream that comes back after a restart or a drop gets what it missed with no gap, as long as it is still kept and no hole lies between.
// When last is not followed by what is kept, the stream gets the gapped event first, then every kept event; its id stands just before the oldest kept, so coming back with it is no gap.
// Without last, it gets the newest recent kept events first, so a page or a watcher that opens late sees what just happened.
func (b *broker) subscribe(r *http.Request, last string, recent int) ([][]byte, chan []byte, error) {
	source := b.sourceOf(r)
	var older *recorded
	if h, cur, prev := b.historyFor(r, last); h != nil {
		// Held until the stream is open, so no written event leaves pending between the disk read and the events still held.
		h.mu.RLock()
		defer h.mu.RUnlock()
		var err error
		older, err = b.fromHistory(h, last, cur, prev)
		if err != nil && !errors.Is(err, errNotKept) && h.readSaid.CompareAndSwap(false, true) {
			h.rec.Log.Warn("the event history cannot be read; a resume from it gets the gapped event", "problem", problem.Fail(problem.TypeFailed, serve.ReasonRetentionFailed, err.Error()))
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subs) >= b.cfg.Streams {
		return nil, nil, errTooManyStreams
	}
	oldest := b.seq + 1 - uint64(len(b.kept))
	var replay [][]byte
	switch seq, ours := b.position(last); {
	case last == "":
		for _, f := range b.kept[len(b.kept)-min(recent, len(b.kept)):] {
			replay = append(replay, f.text)
		}
	case ours && seq+1 >= oldest && seq <= b.seq:
		for _, f := range b.kept[seq+1-oldest:] {
			replay = append(replay, f.text)
		}
	case older != nil && b.spliced(older, &replay):
	default:
		gap := Gap{}
		if ours && len(last) <= 128 {
			gap.LastKnown = last
		}
		if len(b.kept) > 0 {
			gap.OldestKept = b.kept[0].id
		}
		mark := make([]byte, 4)
		_, _ = rand.Read(mark)
		tp, ts := serve.Trace(r)
		_, text, err := b.event(tp, ts, source, fmt.Sprintf("%s-%d-gap-%s", b.run, oldest-1, hex.EncodeToString(mark)), b.cfg.Product+"."+Gapped, "stream", gap, b.actor)
		if err != nil {
			return nil, nil, err
		}
		replay = append(replay, text)
		for _, f := range b.kept {
			replay = append(replay, f.text)
		}
	}
	ch := make(chan []byte, 64)
	b.subs[ch] = struct{}{}
	b.startSource()
	return replay, ch, nil
}

// historyFor is the history to look last up in, the current run and the run before it on this server, when a server records and last is not in the ring; nil otherwise.
// It waits until the history knows the run before, as it does once it has listed the disk.
func (b *broker) historyFor(r *http.Request, last string) (*history, string, string) {
	if last == "" {
		return nil, "", ""
	}
	b.mu.Lock()
	h := b.hist
	b.mu.Unlock()
	if h == nil {
		return nil, "", ""
	}
	select {
	case <-h.ready:
	case <-r.Context().Done():
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hist != h {
		return nil, "", ""
	}
	if seq, ours := b.position(last); ours && seq+1 >= b.seq+1-uint64(len(b.kept)) && seq <= b.seq {
		return nil, "", ""
	}
	prev := b.hist.prev
	if b.run != b.hist.run {
		prev = b.hist.run
	}
	return b.hist, b.run, prev
}

// spliced puts the resume found on disk, ended with what the broker holds, in replay, and says whether nothing was missing; called under the lock.
func (b *broker) spliced(o *recorded, replay *[][]byte) bool {
	texts, ok := b.splice(o)
	if ok {
		*replay = texts
	}
	return ok
}

// startSource runs the Source once the first stream opens, after the run before it has returned; called under the lock.
func (b *broker) startSource() {
	if b.cfg.Source == nil || b.stopSource != nil {
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	b.stopSource = stop
	b.sourceRun++
	run, before, done := b.sourceRun, b.sourceDone, make(chan struct{})
	b.sourceDone = done
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		defer func() {
			if p := recover(); p != nil {
				b.sayOnce("the source panicked with " + fmt.Sprint(p) + "; it starts again with the next stream")
			}
			// Ended on its own, by a panic or a return, so the next stream starts it again.
			b.mu.Lock()
			if b.sourceRun == run && b.stopSource != nil {
				b.stopSource()
				b.stopSource = nil
			}
			b.mu.Unlock()
		}()
		if ctx.Err() == nil {
			b.cfg.Source(ctx, func(f Found) { b.found(run, f) })
		}
	}()
}

// endSource stops the Source once no stream is open, and starts a new run of event ids, since what changes while nobody listens is not looked for; called under the lock.
func (b *broker) endSource() {
	if b.stopSource != nil && len(b.subs) == 0 {
		b.stopSource()
		b.stopSource = nil
		b.kept = nil
		b.run, b.seq = newRun(), 0
		if b.hist != nil {
			b.hist.hole(b.run)
		}
	}
}

// found sends an event the Source's run found, as a change's, unless that run was stopped: a type not in the catalog, or a thing that breaks the event names, is said once on stderr and not sent.
func (b *broker) found(run uint64, f Found) {
	if !slices.Contains(b.cfg.Catalog, f.Type) {
		b.sayOnce(fmt.Sprintf("the source found %s: %v", f.Type, ErrNotInCatalog))
		return
	}
	source := b.source
	if f.Thing != "" {
		if !validThing(f.Thing) {
			b.sayOnce(fmt.Sprintf("the source found %s about a thing events does not take; it was not sent", f.Type))
			return
		}
		source = "/" + b.cfg.Product + "/" + f.Thing
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if run != b.sourceRun || b.stopSource == nil {
		return
	}
	// An event a Source found has no request, so it starts a trace of its own.
	tp, ts := serve.Trace(nil)
	if _, err := b.publishLocked(tp, ts, source, f.Type, f.Subject, f.Data, f.Actor); err != nil {
		fmt.Fprintf(b.log, "events: %s from the source was not sent: %v\n", f.Type, err)
	}
}

// position is the place of id in this run's events: <run>-<seq>, or <run>-<seq>-gap-<mark> for a gapped event.
func (b *broker) position(id string) (uint64, bool) {
	run, rest, ok := strings.Cut(id, "-")
	if !ok || run != b.run {
		return 0, false
	}
	seq, _, _ := strings.Cut(rest, "-")
	n, err := strconv.ParseUint(seq, 10, 64)
	return n, err == nil
}

func (b *broker) unsubscribe(ch chan []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, open := b.subs[ch]; open {
		delete(b.subs, ch)
		close(ch)
	}
	b.endSource()
}

// forget ends every stream and every kept event and starts a new run, so a stream that comes back gets the gapped event.
func (b *broker) forget() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.forgetLocked()
}

// forgetLocked is forget under the lock already held.
func (b *broker) forgetLocked() {
	for ch := range b.subs {
		delete(b.subs, ch)
		close(ch)
	}
	b.endSource()
	b.kept = nil
	b.run, b.seq = newRun(), 0
	if b.hist != nil {
		b.hist.hole(b.run)
	}
}
