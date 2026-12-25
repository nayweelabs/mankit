// Package trace is the W3C trace context a thing is done under (ADR-E6), the one home of a traceparent's check:
// events checks a request's by it, and logs writes the one a context carries on every record written in it (WithTraceParent, TraceParentFrom).
package trace

import (
	"context"
	"regexp"
)

var traceParentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

// Valid says whether tp is a W3C traceparent a trace may carry: the version is not ff, and neither the trace id nor the parent id is all zeros.
func Valid(tp string) bool {
	return traceParentPattern.MatchString(tp) && tp[:2] != "ff" && tp[3:35] != "00000000000000000000000000000000" && tp[36:52] != "0000000000000000"
}

type ctxKey struct{}

// WithTraceParent is ctx carrying tp, so what is done and logged in it is part of that trace; a tp that is not Valid leaves ctx as it is.
func WithTraceParent(ctx context.Context, tp string) context.Context {
	if !Valid(tp) {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, tp)
}

// TraceParentFrom is the traceparent ctx carries, empty when it carries none: none is ever made up here.
func TraceParentFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	tp, _ := ctx.Value(ctxKey{}).(string)
	return tp
}
