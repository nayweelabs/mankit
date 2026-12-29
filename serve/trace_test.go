package serve_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/trace"
)

const validTP = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func isTrace(tp string) bool { return len(tp) == 55 && strings.HasPrefix(tp, "00-") }

// traceSite serves GET /api/trace, whose handler runs seen with its request, then answers.
func traceSite(t *testing.T, seen func(r *http.Request)) http.Handler {
	t.Helper()
	h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{{Pattern: "GET /api/trace", Handler: func(w http.ResponseWriter, r *http.Request) {
		seen(r)
		serve.Write(w, r, http.StatusOK, "Greeting", greeting{Text: "traced"})
	}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestTraceOutsideServeIsANewTraceEachCall(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	one, state := serve.Trace(r)
	two, _ := serve.Trace(r)
	if !isTrace(one) || !isTrace(two) || one == two || state != "" {
		t.Fatalf("traces %q and %q (state %q), want two new ones", one, two, state)
	}
	if _, _, ok := serve.TraceOf(r.Context()); ok {
		t.Fatal("TraceOf answered a trace for a context that never went through serve")
	}
	if tp, _ := serve.Trace(nil); !isTrace(tp) {
		t.Fatalf("Trace(nil) is %q, want a new trace", tp)
	}
}

func TestTraceKeepsAValidHeader(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("traceparent", validTP)
	r.Header.Set("tracestate", "shop=1")
	if tp, ts := serve.Trace(r); tp != validTP || ts != "shop=1" {
		t.Fatalf("trace %q %q, want the header's", tp, ts)
	}
}

// Trace prefers r's own valid header over the trace its context carries, such as an outgoing request made from a served one.
func TestTracePrefersItsOwnHeaderToItsContexts(t *testing.T) {
	ctx := serve.WithTrace(context.Background(), "", "")
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	r.Header.Set("traceparent", validTP)
	if tp, _ := serve.Trace(r); tp != validTP {
		t.Fatalf("trace %q, want r's own %s", tp, validTP)
	}
	if tp, _, _ := serve.TraceOf(ctx); tp == validTP {
		t.Fatal("the context took r's header")
	}
}

func TestTraceOfMatchesTraceInOneRequest(t *testing.T) {
	for _, header := range []string{"", validTP} {
		var tp, ts, of, ofState string
		var ok bool
		h := traceSite(t, func(r *http.Request) {
			tp, ts = serve.Trace(r)
			of, ofState, ok = serve.TraceOf(r.Context())
		})
		if w := call(t, h, http.MethodGet, "/api/trace", "", map[string]string{"traceparent": header, "tracestate": "shop=1"}); w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		if !ok || !isTrace(tp) || of != tp || ofState != ts {
			t.Fatalf("header %q: Trace %q %q, TraceOf %q %q %v; want one trace", header, tp, ts, of, ofState, ok)
		}
		if header != "" && (tp != header || ts != "shop=1") {
			t.Fatalf("trace %q %q, want the header's", tp, ts)
		}
	}
}

// A served request's trace is the one its log records carry (trace.Of, which logs writes), made by serve when the request names none.
func TestALogRecordInARequestCarriesItsTrace(t *testing.T) {
	for _, header := range []string{"", validTP} {
		var of, logged string
		h := traceSite(t, func(r *http.Request) {
			of, _, _ = serve.TraceOf(r.Context())
			logged = trace.Of(r.Context())
		})
		if w := call(t, h, http.MethodGet, "/api/trace", "", map[string]string{"traceparent": header}); w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		if !isTrace(of) || logged != of {
			t.Fatalf("header %q: TraceOf %q, logged %q; want one trace", header, of, logged)
		}
	}
}

// Many goroutines of one served request without a trace share the one serve makes for it.
func TestConcurrentTracesInOneRequestShareOne(t *testing.T) {
	var got sync.Map
	h := traceSite(t, func(r *http.Request) {
		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if i%2 == 0 {
					tp, _ := serve.Trace(r)
					got.Store(tp, true)
					return
				}
				tp, _, _ := serve.TraceOf(r.Context())
				got.Store(tp, true)
			}()
		}
		wg.Wait()
	})
	if w := call(t, h, http.MethodGet, "/api/trace", "", nil); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	n := 0
	got.Range(func(k, _ any) bool {
		n++
		if !isTrace(k.(string)) {
			t.Errorf("trace %q", k)
		}
		return true
	})
	if n != 1 {
		t.Fatalf("%d traces, want one", n)
	}
}

func TestWithTraceKeepsAValidTrace(t *testing.T) {
	ctx := serve.WithTrace(context.Background(), validTP, "cli=1")
	if tp, ts, ok := serve.TraceOf(ctx); !ok || tp != validTP || ts != "cli=1" {
		t.Fatalf("TraceOf %q %q %v, want the trace given", tp, ts, ok)
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if tp, ts := serve.Trace(r); tp != validTP || ts != "cli=1" {
		t.Fatalf("Trace %q %q, want the context's", tp, ts)
	}
}

func TestWithTraceIgnoresAnInvalidTraceparent(t *testing.T) {
	ctx := serve.WithTrace(context.Background(), "00-"+strings.Repeat("0", 32)+"-00f067aa0ba902b7-01", "cli=1")
	tp, ts, ok := serve.TraceOf(ctx)
	if !ok || !isTrace(tp) || strings.Contains(tp, strings.Repeat("0", 32)) || ts != "" {
		t.Fatalf("TraceOf %q %q %v, want a new trace without the tracestate", tp, ts, ok)
	}
	if again, _, _ := serve.TraceOf(ctx); again != tp {
		t.Fatalf("TraceOf %q then %q, want the one made", tp, again)
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if got, _ := serve.Trace(r); got != tp {
		t.Fatalf("Trace %q, want TraceOf's %q", got, tp)
	}
}

// A served request whose context a wrapper gave a trace keeps it, so all it causes shares that trace.
func TestAServedRequestKeepsItsContextsTrace(t *testing.T) {
	var tp string
	h := traceSite(t, func(r *http.Request) { tp, _ = serve.Trace(r) })
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(serve.WithTrace(r.Context(), validTP, "")))
	})
	if w := call(t, wrapped, http.MethodGet, "/api/trace", "", nil); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if tp != validTP {
		t.Fatalf("trace %q, want the context's %s", tp, validTP)
	}
}

// Header first: a served request's own valid traceparent comes before its context's WithTrace, for Trace and TraceOf alike;
// an invalid one leaves the context's trace.
func TestAServedRequestsValidHeaderComesBeforeItsContextsTrace(t *testing.T) {
	const ctxTP = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	for _, c := range []struct{ header, wantTP, wantTS string }{
		{validTP, validTP, "shop=1"},
		{"00-" + strings.Repeat("0", 32) + "-00f067aa0ba902b7-01", ctxTP, "cli=1"},
	} {
		var tp, ts, of, ofState string
		var ok bool
		h := traceSite(t, func(r *http.Request) {
			tp, ts = serve.Trace(r)
			of, ofState, ok = serve.TraceOf(r.Context())
		})
		wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h.ServeHTTP(w, r.WithContext(serve.WithTrace(r.Context(), ctxTP, "cli=1")))
		})
		if w := call(t, wrapped, http.MethodGet, "/api/trace", "", map[string]string{"traceparent": c.header, "tracestate": "shop=1"}); w.Code != http.StatusOK {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		if !ok || tp != c.wantTP || ts != c.wantTS || of != tp || ofState != ts {
			t.Fatalf("header %q: Trace %q %q, TraceOf %q %q %v; want %q %q for both", c.header, tp, ts, of, ofState, ok, c.wantTP, c.wantTS)
		}
	}
}
