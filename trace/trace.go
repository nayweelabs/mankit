// Package trace is the W3C trace context a thing is done under (ADR-E6), the one home of a traceparent's check, of a new one and of the trace a context carries:
// serve gives each request it serves one through it (serve.WithTrace, serve.TraceOf, serve.Trace), events traces each event by it, and logs writes the one a context carries on every record written in it (With, Of).
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"sync"
)

var traceParentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

// Valid says whether tp is a W3C traceparent a trace may carry: the version is not ff, and neither the trace id nor the parent id is all zeros.
func Valid(tp string) bool {
	return traceParentPattern.MatchString(tp) && tp[:2] != "ff" && tp[3:35] != "00000000000000000000000000000000" && tp[36:52] != "0000000000000000"
}

type ctxKey struct{}

// traced is the trace a piece of work has: the traceparent and tracestate it was given while valid, else one new trace made on first use, then the same on every call.
type traced struct {
	once          sync.Once
	parent, state string
}

// With is ctx carrying tp, so what is done and logged in it is part of that trace; a tp that is not Valid leaves ctx as it is.
// Its traceparent is the one a log record written in it carries: logs reserves the key, so a caller's own top-level traceparent is dropped.
func With(ctx context.Context, tp string) context.Context {
	if !Valid(tp) {
		return ctx
	}
	return Carry(ctx, tp, "")
}

// Carry is ctx carrying the trace traceparent and tracestate, for a piece of work that has one trace, such as a request serve serves (serve.WithTrace).
// An invalid traceparent is ignored, and its tracestate with it: a new trace is made on first use instead, once for ctx, so the work still has one trace. A nil ctx is context.Background().
func Carry(ctx context.Context, traceparent, tracestate string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxKey{}, &traced{parent: traceparent, state: tracestate})
}

// Get is the trace ctx carries (With, Carry): its traceparent and tracestate, the one made on first use when Carry was given none valid, then the same on every call, from any goroutine.
// A ctx that carries none answers ok false, never a new trace, and so does a nil ctx.
func Get(ctx context.Context) (traceparent, tracestate string, ok bool) {
	if ctx == nil {
		return "", "", false
	}
	t, ok := ctx.Value(ctxKey{}).(*traced)
	if !ok {
		return "", "", false
	}
	t.once.Do(func() {
		if !Valid(t.parent) {
			t.parent, t.state = New(), ""
		}
	})
	return t.parent, t.state, true
}

// Of is the traceparent ctx carries (Get), empty when it carries none: Of never makes one up for a ctx without a trace; a caller that needs one takes New.
func Of(ctx context.Context) string {
	tp, _, _ := Get(ctx)
	return tp
}

// New is a new Valid traceparent, not sampled, for a thing that starts a trace of its own, such as an event no request caused.
func New() string {
	for {
		id := make([]byte, 24)
		_, _ = rand.Read(id)
		if tp := "00-" + hex.EncodeToString(id[:16]) + "-" + hex.EncodeToString(id[16:]) + "-00"; Valid(tp) {
			return tp
		}
	}
}
