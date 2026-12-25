package events_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/serve"
)

// Work with no request that gives its context a trace and an actor sends every event under that trace and actor.
func TestTellContextCarriesWithTracesTraceAndTheContextsActor(t *testing.T) {
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	carol := actor.Actor{Name: "carol", Source: actor.FromEnv}
	s, _ := telling(t, tellAll(), withActor)
	live := s.open(t, "")
	ctx := actor.With(serve.WithTrace(context.Background(), tp, "cli=1"), carol)
	for _, n := range []string{"1", "2"} {
		if err := events.TellContext(ctx, s.list, step(n)); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if e, _ := live.next(t); e.TraceParent != tp || e.TraceState != "cli=1" || e.Actor != carol.Name || e.ActorSource != carol.Source {
			t.Fatalf("event %+v, want WithTrace's %s and carol", e, tp)
		}
	}
}

func TestTellContextsFoundActorOverridesTheContexts(t *testing.T) {
	dave := actor.Actor{Name: "dave", Source: actor.FromHeader}
	s, _ := telling(t, tellAll(), withActor)
	live := s.open(t, "")
	f := step("1")
	f.Actor = dave
	if err := events.TellContext(actor.With(context.Background(), actor.Actor{Name: "carol", Source: actor.FromEnv}), s.list, f); err != nil {
		t.Fatal(err)
	}
	if e, _ := live.next(t); e.Actor != dave.Name || e.ActorSource != dave.Source {
		t.Fatalf("event %+v, want dave", e)
	}
}

// A context with no trace gives each call one new trace of its own.
func TestTellContextWithoutATraceMakesOneNewTrace(t *testing.T) {
	s, _ := telling(t, tellAll())
	live := s.open(t, "")
	for _, n := range []string{"1", "2"} {
		if err := events.TellContext(context.Background(), s.list, step(n)); err != nil {
			t.Fatal(err)
		}
	}
	first, _ := live.next(t)
	second, _ := live.next(t)
	if !validTrace(first.TraceParent) || !validTrace(second.TraceParent) || first.TraceParent == second.TraceParent {
		t.Fatalf("traces %q and %q, want two new ones", first.TraceParent, second.TraceParent)
	}
}

// An empty Thing is Config.Thing's source, as ThingFor has no request to read; a Thing names its own.
func TestTellContextsEmptyThingIsConfigsThing(t *testing.T) {
	s, _ := telling(t, tellAll(), func(c *events.Config) { c.ThingFor = func(*http.Request) string { return "other" } })
	live := s.open(t, "")
	if err := events.TellContext(context.Background(), s.list, step("1")); err != nil {
		t.Fatal(err)
	}
	named := step("2")
	named.Thing = "board"
	if err := events.TellContext(context.Background(), s.list, named); err != nil {
		t.Fatal(err)
	}
	if e, _ := live.next(t); e.Source != "/shop/main" {
		t.Fatalf("event %+v, want Thing's source", e)
	}
	if e, _ := live.next(t); e.Source != "/shop/board" {
		t.Fatalf("event %+v, want board's source", e)
	}
	bad := step("3")
	bad.Thing = "a/b"
	if err := events.TellContext(context.Background(), s.list, bad); !errors.Is(err, events.ErrNotAThing) {
		t.Fatalf("told %v, want ErrNotAThing", err)
	}
}

// Off, TellContext sends nothing and answers nil, and a stream that comes back gets the gapped event.
func TestTellContextWhileTheFeatureIsOffForgets(t *testing.T) {
	s, _ := telling(t, tellAll())
	live := s.open(t, "")
	s.add(t, "item-1")
	first := live.ids(t, 1)[0]
	if err := s.list.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := events.TellContext(context.Background(), s.list, step("1")); err != nil {
		t.Fatalf("told %v while off, want nil", err)
	}
	if err := s.list.Set(events.Feature.ID, true); err != nil {
		t.Fatal(err)
	}
	s.add(t, "item-3")
	st := s.open(t, first)
	if gap, _ := st.next(t); gap.Type != "shop."+events.Gapped {
		t.Fatalf("event %+v, want the gap", gap)
	}
	if e, _ := st.next(t); e.Subject != "item-3" {
		t.Fatalf("event %+v, want only item-3: something was kept while off", e)
	}
}

func TestTellContextWithoutEventsAttachedIsErrNotAttached(t *testing.T) {
	sw := &switches{}
	list := features.New([]features.Feature{events.Feature}, sw.store())
	for _, l := range []*features.List{list, nil} {
		if err := events.TellContext(context.Background(), l, step("1")); !errors.Is(err, events.ErrNotAttached) {
			t.Fatalf("told %v, want ErrNotAttached", err)
		}
	}
}

// A nil ctx never panics: its event has a trace of its own and who runs the server.
func TestTellContextWithANilContextIsSent(t *testing.T) {
	s, _ := telling(t, tellAll(), withActor)
	live := s.open(t, "")
	//nolint:staticcheck // a nil ctx is what this test passes.
	if err := events.TellContext(nil, s.list, step("1")); err != nil {
		t.Fatal(err)
	}
	if e, _ := live.next(t); e.Subject != "step-1" || !validTrace(e.TraceParent) || e.Actor != actor.Who().Name {
		t.Fatalf("event %+v", e)
	}
}

// A nil r's Tell and a nil ctx's TellContext take Config.Actor's actor, nobody without it, as a change with no request does.
func TestTellWithNoRequestOrContextTakesConfigsActor(t *testing.T) {
	s, _ := telling(t, tellAll())
	live := s.open(t, "")
	if err := events.Tell(s.list, nil, step("1")); err != nil {
		t.Fatal(err)
	}
	//nolint:staticcheck // a nil ctx is what this test passes.
	if err := events.TellContext(nil, s.list, step("2")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if e, _ := live.next(t); e.Actor != "" {
			t.Fatalf("event %+v, want no actor without Config.Actor", e)
		}
	}
}
