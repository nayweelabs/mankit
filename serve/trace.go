package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"sync"
)

type traceKey struct{}

// traced is the trace a piece of work has: the traceparent and tracestate it was given while valid, else one new trace made on first use, then the same on every call.
type traced struct {
	once          sync.Once
	parent, state string
}

// withTrace gives a request serve serves one trace, header first: its own valid traceparent and tracestate, even over a trace its context
// already carries (WithTrace, such as a wrapper's); else that context's trace; else one made on first use. So Trace(r) and TraceOf(r.Context())
// always agree, and all the request causes shares that one trace.
func withTrace(r *http.Request) *http.Request {
	tp := r.Header.Get("traceparent")
	if _, ok := r.Context().Value(traceKey{}).(*traced); ok && !validTraceParent(tp) {
		return r
	}
	return r.WithContext(WithTrace(r.Context(), tp, r.Header.Get("tracestate")))
}

// WithTrace is ctx carrying the W3C trace traceparent and tracestate, for work that has no request of its own, such as a start that carries a CLI run's trace.
// TraceOf, and Trace for a request whose context it is, then answer that trace, so every event the work causes shares it (events.Tell and a change's own event).
// An invalid traceparent is ignored, and its tracestate with it: a new trace is made on first use instead, once for ctx. A nil ctx is context.Background().
func WithTrace(ctx context.Context, traceparent, tracestate string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, traceKey{}, &traced{parent: traceparent, state: tracestate})
}

// TraceOf is the trace of the work ctx belongs to: the one a request serve serves has (Trace), or the one WithTrace gave.
// It is made on first use when it names none valid, then the same on every call, from any goroutine.
// A ctx that never went through serve and has no WithTrace has no trace to share: TraceOf answers ok false, never a new trace each call,
// so a caller that needs one starts it with WithTrace and keeps one trace per piece of work. A nil ctx answers ok false too.
func TraceOf(ctx context.Context) (traceparent, tracestate string, ok bool) {
	if ctx == nil {
		return "", "", false
	}
	t, ok := ctx.Value(traceKey{}).(*traced)
	if !ok {
		return "", "", false
	}
	t.once.Do(func() {
		if !validTraceParent(t.parent) {
			t.parent, t.state = newTraceParent(), ""
		}
	})
	return t.parent, t.state, true
}

// Trace is the W3C trace context of r, header first: its own traceparent and tracestate headers when the traceparent is valid, else the trace of
// r's context (TraceOf), else a new trace with no tracestate. For a request serve serves it is always TraceOf(r.Context()). serve gives each request it serves one trace, made once and answered on every call, so all a request causes,
// every event a handler tells and its change's own, shares one trace, a new one too when the request names none. For a request serve does not serve
// and whose context has no WithTrace, each call without a valid traceparent makes a new one, and so does a nil r.
func Trace(r *http.Request) (traceparent, tracestate string) {
	if r == nil {
		return newTraceParent(), ""
	}
	if tp := r.Header.Get("traceparent"); validTraceParent(tp) {
		return tp, r.Header.Get("tracestate")
	}
	if tp, ts, ok := TraceOf(r.Context()); ok {
		return tp, ts
	}
	return newTraceParent(), ""
}

var traceParentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

func validTraceParent(tp string) bool {
	return traceParentPattern.MatchString(tp) && tp[:2] != "ff" && tp[3:35] != "00000000000000000000000000000000" && tp[36:52] != "0000000000000000"
}

// newTraceParent is a new trace's traceparent.
func newTraceParent() string {
	for {
		id := make([]byte, 24)
		_, _ = rand.Read(id)
		tp := "00-" + hex.EncodeToString(id[:16]) + "-" + hex.EncodeToString(id[16:]) + "-00"
		if validTraceParent(tp) {
			return tp
		}
	}
}
