package trace_test

import (
	"context"
	"testing"

	"go.naywee.com/mankit/v5/trace"
)

func TestAContextCarriesOnlyAValidTraceParent(t *testing.T) {
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if got := trace.TraceParentFrom(trace.WithTraceParent(context.Background(), tp)); got != tp {
		t.Errorf("carried: %q, want %q", got, tp)
	}
	for _, bad := range []string{"", "not-a-trace", "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"00-00000000000000000000000000000000-00f067aa0ba902b7-01", "00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01"} {
		if got := trace.TraceParentFrom(trace.WithTraceParent(context.Background(), bad)); got != "" {
			t.Errorf("%q carried as %q", bad, got)
		}
	}
	if got := trace.TraceParentFrom(context.Background()); got != "" {
		t.Errorf("untraced context: %q", got)
	}
}
