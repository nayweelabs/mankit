// Package trace is the W3C trace context a thing is done under (ADR-E6), the one home of a traceparent's check and of a new one:
// events checks a request's by it, and logs writes the one a context carries on every record written in it (With, Of).
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

var traceParentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

// Valid says whether tp is a W3C traceparent a trace may carry: the version is not ff, and neither the trace id nor the parent id is all zeros.
func Valid(tp string) bool {
	return traceParentPattern.MatchString(tp) && tp[:2] != "ff" && tp[3:35] != "00000000000000000000000000000000" && tp[36:52] != "0000000000000000"
}

type ctxKey struct{}

// With is ctx carrying tp, so what is done and logged in it is part of that trace; a tp that is not Valid leaves ctx as it is.
// Its traceparent is the one a log record written in it carries: logs reserves the key, so a caller's own top-level traceparent is dropped.
func With(ctx context.Context, tp string) context.Context {
	if !Valid(tp) {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, tp)
}

// Of is the traceparent ctx carries, empty when it carries none: Of never makes one up; a caller that needs one takes New.
func Of(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	tp, _ := ctx.Value(ctxKey{}).(string)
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
