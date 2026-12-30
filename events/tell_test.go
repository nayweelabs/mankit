package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/serve"
)

// telling is the shop with two more routes whose handler runs tell, then answers: POST /api/steps, a change that causes shop.item.added itself,
// and GET /api/steps, no change, so only tell sends. What tell answers comes back on the channel.
func telling(t *testing.T, tell func(list *features.List, r *http.Request) error, tweak ...func(*events.Config)) (*shop, <-chan error) {
	t.Helper()
	return tellingVia(t, nil, tell, tweak...)
}

// tellingVia is telling with its server's handler wrapped by wrap, when not nil.
func tellingVia(t *testing.T, wrap func(http.Handler) http.Handler, tell func(list *features.List, r *http.Request) error, tweak ...func(*events.Config)) (*shop, <-chan error) {
	t.Helper()
	sw := &switches{}
	all := []features.Feature{events.Feature}
	list := features.New(all, sw.store(), sw.license(), features.EnvOff(all, app.FeatureOffVariable))
	cs := map[string]events.Cause{"POST /api/steps": {Type: "shop.item.added"}}
	for p, c := range causes {
		cs[p] = c
	}
	cfg := events.Config{Product: "shop", Thing: "main", Catalog: catalog, Causes: cs, Heartbeat: 20 * time.Millisecond}
	for _, f := range tweak {
		f(&cfg)
	}
	if err := events.Attach(list, cfg); err != nil {
		t.Fatal(err)
	}
	if err := list.Set(events.Feature.ID, true); err != nil {
		t.Fatal(err)
	}
	told := make(chan error, 1)
	steps := func(w http.ResponseWriter, r *http.Request) {
		told <- tell(list, r)
		serve.Write(w, r, http.StatusOK, "Item", item{ID: "steps"})
	}
	rs := append(routes(),
		serve.Route{Pattern: "POST /api/steps", Action: serveEdit, Changes: serve.Change{Thing: "item", ID: itemID}, Handler: steps},
		serve.Route{Pattern: "GET /api/steps", Handler: steps},
	)
	h, err := serveHandler(t, app, serve.Site{Routes: rs, Features: list}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		h = wrap(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &shop{list: list, sw: sw, url: srv.URL}, told
}

// tellAll tells every f, stopping at the first error.
func tellAll(fs ...events.Found) func(*features.List, *http.Request) error {
	return func(list *features.List, r *http.Request) error {
		for _, f := range fs {
			if err := events.Tell(list, r, f); err != nil {
				return err
			}
		}
		return nil
	}
}

func step(n string) events.Found {
	return events.Found{Type: "shop.item.added", Subject: "step-" + n, Data: item{ID: "step-" + n}}
}

// read gets the GET /api/steps answer, with the token and header, and what the handler's tell answered.
func (s *shop) read(t *testing.T, told <-chan error, header map[string]string) error {
	t.Helper()
	h := map[string]string{"Authorization": "Bearer " + token}
	for k, v := range header {
		h[k] = v
	}
	resp, cancel := s.do(t, http.MethodGet, "/api/steps", h)
	defer cancel()
	resp.Body.Close()
	return <-told
}

func TestTellsInOneRequestCarryItsTrace(t *testing.T) {
	removed := events.Found{Type: "shop.item.removed", Thing: "proj-1", Subject: "step-2", Data: item{ID: "step-2"}}
	s, told := telling(t, tellAll(step("1"), removed, step("3")))
	live := s.open(t, "")
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if status := s.change(t, http.MethodPost, "/api/steps", map[string]string{"traceparent": tp, "tracestate": "shop=1"}); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if err := <-told; err != nil {
		t.Fatal(err)
	}
	want := []struct{ typ, source, subject string }{
		{"shop.item.added", "/shop/main", "step-1"}, {"shop.item.removed", "/shop/proj-1", "step-2"}, {"shop.item.added", "/shop/main", "step-3"},
		{"shop.item.added", "/shop/main", "steps"}, // the change's own event, after the handler's
	}
	for _, w := range want {
		e, _ := live.next(t)
		if e.Type != w.typ || e.Source != w.source || e.Subject != w.subject || e.TraceParent != tp || e.TraceState != "shop=1" {
			t.Fatalf("event %+v, want %+v under %s", e, w, tp)
		}
	}
}

// The board's own upgrade is one browser request that may send no traceparent: its events still share one trace, made for it, and the next request gets another.
func TestTellsInARequestWithoutATraceShareOneNewTrace(t *testing.T) {
	s, told := telling(t, tellAll(step("1"), step("2"), step("3")))
	live := s.open(t, "")
	traces := map[string]int{}
	for range 2 {
		s.change(t, http.MethodPost, "/api/steps", nil)
		if err := <-told; err != nil {
			t.Fatal(err)
		}
		first, _ := live.next(t)
		if !validTrace(first.TraceParent) || first.TraceState != "" {
			t.Fatalf("event %+v has no trace of its own", first)
		}
		for range 3 { // two more steps, then the change's own event
			if e, _ := live.next(t); e.TraceParent != first.TraceParent {
				t.Fatalf("event %+v, want the request's trace %s", e, first.TraceParent)
			}
		}
		traces[first.TraceParent]++
	}
	if len(traces) != 2 {
		t.Fatalf("two requests shared a trace: %v", traces)
	}
}

func TestTellRefusesATypeNotInTheCatalog(t *testing.T) {
	s, told := telling(t, tellAll(events.Found{Type: "shop.item.sold", Subject: "item-1"}))
	live := s.open(t, "")
	if err := s.read(t, told, nil); !errors.Is(err, events.ErrNotInCatalog) {
		t.Fatalf("told %v, want ErrNotInCatalog", err)
	}
	s.add(t, "item-2")
	e, _ := live.next(t)
	if e.Subject != "item-2" {
		t.Fatalf("event %+v, want item-2 first: the type outside the catalog was sent", e)
	}
	run, _, _ := strings.Cut(e.ID, "-")
	if kept, _ := s.open(t, run+"-0").next(t); kept.ID != e.ID {
		t.Fatalf("kept %+v first, want item-2: the type outside the catalog was kept", kept)
	}
}

func TestTellRefusesAThingEventsDoesNotTake(t *testing.T) {
	s, told := telling(t, tellAll(events.Found{Type: "shop.item.added", Thing: "../etc", Subject: "item-1"}))
	live := s.open(t, "")
	if err := s.read(t, told, nil); !errors.Is(err, events.ErrNotAThing) {
		t.Fatalf("told %v, want ErrNotAThing", err)
	}
	s.add(t, "item-2")
	if e, _ := live.next(t); e.Subject != "item-2" {
		t.Fatalf("event %+v, want item-2 first: the bad thing was sent", e)
	}
}

func TestTellWhileTheFeatureIsOffSendsNothingAndAStreamThatComesBackGetsAGap(t *testing.T) {
	s, told := telling(t, tellAll(step("1")))
	live := s.open(t, "")
	s.add(t, "item-1")
	first := live.ids(t, 1)[0]
	if err := s.list.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.read(t, told, nil); err != nil {
		t.Fatalf("told %v while off, want nil", err)
	}
	if err := s.list.Set(events.Feature.ID, true); err != nil {
		t.Fatal(err)
	}
	s.add(t, "item-3")
	st := s.open(t, first)
	gap, _ := st.next(t)
	if gap.Type != "shop."+events.Gapped {
		t.Fatalf("event %+v, want the gap", gap)
	}
	if e, _ := st.next(t); e.Subject != "item-3" {
		t.Fatalf("event %+v, want only item-3: something was kept while off", e)
	}
}

func TestATellsDataHoldsNoSecret(t *testing.T) {
	s, told := telling(t, tellAll(events.Found{Type: "shop.item.added", Subject: "item-7", Data: map[string]any{
		"id":     "item-7",
		"note":   "pasted " + token + " by mistake",
		"apiKey": "k-invented-tell-0070",
	}}))
	live := s.open(t, "")
	if err := s.read(t, told, nil); err != nil {
		t.Fatal(err)
	}
	_, text := live.next(t)
	for _, secret := range []string{token, "k-invented-tell-0070"} {
		if strings.Contains(string(text), secret) {
			t.Errorf("%s is in the event %s", secret, text)
		}
	}
	var e struct{ Data map[string]string }
	if err := json.Unmarshal(text, &e); err != nil || e.Data["id"] != "item-7" || e.Data["apiKey"] != redact.Redacted {
		t.Errorf("the data keeps what is no secret: %s", text)
	}
}

// A told event is the request's actor, unless the Found names one.
func TestATellsActorIsTheRequestsUnlessItNamesOne(t *testing.T) {
	dave := actor.Actor{Name: "dave", Source: actor.FromHeader}
	named := step("2")
	named.Actor = dave
	s, told := telling(t, tellAll(step("1"), named), withActor)
	live := s.open(t, "")
	if err := s.read(t, told, map[string]string{actor.HeaderName: "carol"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := live.next(t); e.Actor != "carol" || e.ActorSource != actor.FromHeader {
		t.Fatalf("event %+v, want carol from the header", e)
	}
	if e, _ := live.next(t); e.Actor != dave.Name || e.ActorSource != dave.Source {
		t.Fatalf("event %+v, want dave", e)
	}
}

func TestTellWithoutEventsAttachedIsErrNotAttached(t *testing.T) {
	sw := &switches{}
	list := features.New([]features.Feature{events.Feature}, sw.store())
	r := httptest.NewRequest(http.MethodPost, "/api/steps", nil)
	for _, l := range []*features.List{list, nil} {
		if err := events.Tell(l, r, step("1")); !errors.Is(err, events.ErrNotAttached) {
			t.Fatalf("told %v, want ErrNotAttached", err)
		}
	}
}

// A Tell while the feature is broken, not switched off, forgets on its own: a stream that comes back gets the gapped event.
func TestTellWhileTheFeatureIsBrokenForgetsOnItsOwn(t *testing.T) {
	s, told := telling(t, tellAll(step("1")))
	live := s.open(t, "")
	s.add(t, "item-1")
	first := live.ids(t, 1)[0]
	live.stop()
	s.sw.failing(errors.New("config.yaml: cannot read"))
	if err := s.read(t, told, nil); err != nil {
		t.Fatalf("told %v while broken, want nil", err)
	}
	s.sw.failing(nil)
	s.add(t, "item-3")
	st := s.open(t, first)
	if gap, _ := st.next(t); gap.Type != "shop."+events.Gapped {
		t.Fatalf("event %+v, want the gap: the Tell while broken forgot nothing", gap)
	}
}

// An event Tell cannot build is a gapped event in its place, and Tell answers it as an error.
func TestATellThatCannotBeBuiltIsAGap(t *testing.T) {
	s, told := telling(t, tellAll(events.Found{Type: "shop.item.added", Subject: "item-1", Data: make(chan int)}))
	live := s.open(t, "")
	if err := s.read(t, told, nil); err == nil || !strings.Contains(err.Error(), events.Gapped) {
		t.Fatalf("told %v, want the gap answered", err)
	}
	if e, _ := live.next(t); e.Type != "shop."+events.Gapped {
		t.Fatalf("event %+v, want the gap", e)
	}
}

// Tells from many goroutines of one request without a trace are all sent, each its own id, under the one trace made for the request.
func TestConcurrentTellsInOneRequestShareOneTrace(t *testing.T) {
	const n = 8
	s, told := telling(t, func(list *features.List, r *http.Request) error {
		errs := make(chan error, n)
		for i := range n {
			go func() { errs <- events.Tell(list, r, step(strconv.Itoa(i))) }()
		}
		for range n {
			if err := <-errs; err != nil {
				return err
			}
		}
		return nil
	})
	live := s.open(t, "")
	if err := s.read(t, told, nil); err != nil {
		t.Fatal(err)
	}
	ids, subjects, traces := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for range n {
		e, _ := live.next(t)
		ids[e.ID], subjects[e.Subject], traces[e.TraceParent] = true, true, true
	}
	if len(ids) != n || len(subjects) != n || len(traces) != 1 {
		t.Fatalf("%d ids, %d subjects, traces %v; want %d, %d and one", len(ids), len(subjects), traces, n, n)
	}
}

// A request whose context carries serve.WithTrace's trace sends its told events and its change's own under it.
func TestTellsAndTheChangeShareWithTracesTrace(t *testing.T) {
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	wrap := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(serve.WithTrace(r.Context(), tp, "cli=1")))
		})
	}
	s, told := tellingVia(t, wrap, tellAll(step("1"), step("2")))
	live := s.open(t, "")
	if status := s.change(t, http.MethodPost, "/api/steps", nil); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	if err := <-told; err != nil {
		t.Fatal(err)
	}
	for range 3 { // two steps, then the change's own event
		if e, _ := live.next(t); e.TraceParent != tp || e.TraceState != "cli=1" {
			t.Fatalf("event %+v, want WithTrace's %s", e, tp)
		}
	}
}

// Header first: a request whose own traceparent is valid sends its told events and its change's own under that header, not its context's WithTrace;
// an invalid header leaves WithTrace's trace.
func TestTellsAndTheChangeTakeAValidHeaderOverWithTrace(t *testing.T) {
	ctxTP := "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	headerTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	for _, c := range []struct{ header, wantTP, wantTS string }{
		{headerTP, headerTP, "shop=1"},
		{"00-" + strings.Repeat("0", 32) + "-00f067aa0ba902b7-01", ctxTP, "cli=1"},
	} {
		wrap := func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				h.ServeHTTP(w, r.WithContext(serve.WithTrace(r.Context(), ctxTP, "cli=1")))
			})
		}
		s, told := tellingVia(t, wrap, tellAll(step("1"), step("2")))
		live := s.open(t, "")
		if status := s.change(t, http.MethodPost, "/api/steps", map[string]string{"traceparent": c.header, "tracestate": "shop=1"}); status != http.StatusOK {
			t.Fatalf("status %d", status)
		}
		if err := <-told; err != nil {
			t.Fatal(err)
		}
		for range 3 { // two steps, then the change's own event
			if e, _ := live.next(t); e.TraceParent != c.wantTP || e.TraceState != c.wantTS {
				t.Fatalf("header %q: event %+v, want %s %s", c.header, e, c.wantTP, c.wantTS)
			}
		}
	}
}

// A Tell without a request is sent with a trace of its own and Thing's source.
func TestATellWithoutARequestIsSent(t *testing.T) {
	s, _ := telling(t, tellAll())
	live := s.open(t, "")
	if err := events.Tell(s.list, nil, step("1")); err != nil {
		t.Fatal(err)
	}
	if e, _ := live.next(t); e.Subject != "step-1" || e.Source != "/shop/main" || !validTrace(e.TraceParent) {
		t.Fatalf("event %+v", e)
	}
}

// counting is a ThingFor that counts its calls.
func counting(calls *atomic.Int32) func(*events.Config) {
	return func(c *events.Config) {
		c.ThingFor = func(*http.Request) string { calls.Add(1); return "p1" }
	}
}

// ThingFor runs only for an event the checks let through: never while the feature is off, nor for a type outside the catalog.
func TestTellRunsThingForOnlyForAnEventItSends(t *testing.T) {
	var calls atomic.Int32
	s, told := telling(t, tellAll(step("1")), counting(&calls))
	if err := s.list.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.read(t, told, nil); err != nil {
		t.Fatalf("told %v while off, want nil", err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("ThingFor ran %d times while off, want 0", n)
	}
	s, told = telling(t, tellAll(events.Found{Type: "shop.item.sold", Subject: "item-1"}), counting(&calls))
	if err := s.read(t, told, nil); !errors.Is(err, events.ErrNotInCatalog) {
		t.Fatalf("told %v, want ErrNotInCatalog", err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("ThingFor ran %d times for a type outside the catalog, want 0", n)
	}
	s, told = telling(t, tellAll(step("2")), counting(&calls))
	live := s.open(t, "") // a stream reads ThingFor too, for its gapped event
	opened := calls.Load()
	if err := s.read(t, told, nil); err != nil {
		t.Fatal(err)
	}
	if e, _ := live.next(t); e.Source != "/shop/p1" || calls.Load() != opened+1 {
		t.Fatalf("event %+v after %d ThingFor calls, want /shop/p1 after 1", e, calls.Load()-opened)
	}
}

// ThingFor runs before Tell takes the broker's lock: an event a ThingFor tells, which takes that lock, is sent while ThingFor waits for it.
func TestTellRunsThingForOutsideTheLock(t *testing.T) {
	var list *features.List
	var underLock atomic.Bool
	s, told := telling(t, tellAll(step("1")), func(c *events.Config) {
		c.ThingFor = func(r *http.Request) string {
			if r.URL.Path == "/api/steps" {
				inner := make(chan struct{})
				go func() {
					_ = events.TellContext(context.Background(), list, events.Found{Type: "shop.item.added", Thing: "p0", Subject: "inner"})
					close(inner)
				}()
				select {
				case <-inner:
				case <-time.After(2 * time.Second):
					underLock.Store(true)
				}
			}
			return "p1"
		}
	})
	list = s.list
	if err := s.read(t, told, nil); err != nil {
		t.Fatal(err)
	}
	if underLock.Load() {
		t.Fatal("ThingFor ran under the broker's lock: the event it told waited for Tell")
	}
}

func TestAThingSetWinsOverTheContextsThing(t *testing.T) {
	ctx := events.WithThing(context.Background(), "garden")
	e, _, err := events.TellEvent(ctx, nil, events.Found{Type: "shop.item.added", Thing: "yard", Subject: "1"})
	if err != nil || e.Source != "/shop/yard" {
		t.Fatalf("%q %v", e.Source, err)
	}
	e, _, err = events.TellEvent(ctx, nil, events.Found{Type: "shop.item.added", Subject: "1"})
	if err != nil || e.Source != "/shop/garden" {
		t.Fatalf("%q %v", e.Source, err)
	}
}

func TestAnEmptyThingKeepsTheOuterOne(t *testing.T) {
	ctx := events.WithThing(events.WithThing(context.Background(), "garden"), "")
	e, _, err := events.TellEvent(ctx, nil, events.Found{Type: "shop.item.added", Subject: "1"})
	if err != nil || e.Source != "/shop/garden" {
		t.Fatalf("%q %v", e.Source, err)
	}
}

func TestWithThingTakesANilContext(t *testing.T) {
	//nolint:staticcheck // a nil context is what this test gives
	ctx := events.WithThing(nil, "garden")
	if ctx == nil {
		t.Fatal("a nil context")
	}
	e, _, err := events.TellEvent(ctx, nil, events.Found{Type: "shop.item.added", Subject: "1"})
	if err != nil || e.Source != "/shop/garden" {
		t.Fatalf("%q %v", e.Source, err)
	}
}
