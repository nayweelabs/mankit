package trace_test

import (
	"context"
	"testing"

	"go.naywee.com/mankit/v5/trace"
)

func TestAContextCarriesOnlyAValidTraceParent(t *testing.T) {
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if got := trace.Of(trace.With(context.Background(), tp)); got != tp {
		t.Errorf("carried: %q, want %q", got, tp)
	}
	for _, bad := range []string{"", "not-a-trace", "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01", "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01"} {
		if got := trace.Of(trace.With(context.Background(), bad)); got != "" {
			t.Errorf("%q carried as %q", bad, got)
		}
	}
	if got := trace.Of(context.Background()); got != "" {
		t.Errorf("untraced context: %q", got)
	}
}

func TestANewTraceParentIsValidAndItsOwn(t *testing.T) {
	a, b := trace.New(), trace.New()
	if !trace.Valid(a) || !trace.Valid(b) || a == b {
		t.Fatalf("%q and %q", a, b)
	}
}

func TestACarriedTraceWithoutAValidOneIsMadeOnceOnFirstUse(t *testing.T) {
	ctx := trace.Carry(context.Background(), "junk", "shop=1")
	tp, ts, ok := trace.Get(ctx)
	if !ok || !trace.Valid(tp) || ts != "" || trace.Of(ctx) != tp {
		t.Fatalf("Get %q %q %v, Of %q", tp, ts, ok, trace.Of(ctx))
	}
	if _, _, ok := trace.Get(context.Background()); ok {
		t.Fatal("an untraced context answered a trace")
	}
}
