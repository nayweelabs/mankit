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

// traced is the trace a request served has: made on the first Trace, then the same on every call.
type traced struct {
	once          sync.Once
	parent, state string
}

// withTrace gives the request a trace of its own, made on the first Trace.
func withTrace(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), traceKey{}, &traced{}))
}

// Trace is the W3C trace context of r: its traceparent and tracestate headers when the traceparent is valid, else a new trace with no tracestate.
// serve makes a request's trace once and answers it on every call, so all a request causes, every event a handler tells and its change's own, shares one trace,
// a new one too when the request names none; for a request serve does not serve, each call without a valid traceparent makes a new one.
func Trace(r *http.Request) (traceparent, tracestate string) {
	t, ok := r.Context().Value(traceKey{}).(*traced)
	if !ok {
		return newTrace(r)
	}
	t.once.Do(func() { t.parent, t.state = newTrace(r) })
	return t.parent, t.state
}

var traceParentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

func validTraceParent(tp string) bool {
	return traceParentPattern.MatchString(tp) && tp[:2] != "ff" && tp[3:35] != "00000000000000000000000000000000" && tp[36:52] != "0000000000000000"
}

// newTrace is r's trace context when its traceparent is valid, else a new trace.
func newTrace(r *http.Request) (string, string) {
	if tp := r.Header.Get("traceparent"); validTraceParent(tp) {
		return tp, r.Header.Get("tracestate")
	}
	for {
		id := make([]byte, 24)
		_, _ = rand.Read(id)
		tp := "00-" + hex.EncodeToString(id[:16]) + "-" + hex.EncodeToString(id[16:]) + "-00"
		if validTraceParent(tp) {
			return tp, ""
		}
	}
}
