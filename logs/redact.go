package logs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/trace"
)

// redacting hands every record to next without a secret: an attribute whose key is secret is written as redact.Redacted, and the message and every value as redact.String leaves them.
// The attributes and groups a logger is given (With, WithGroup) are kept here and handed on with each record, so a secret known only later (redact.Keep) is taken out of them too.
type redacting struct {
	next  slog.Handler
	bound []bound
}

// bound is what a logger was given, in order: attributes, or a group when group is set.
type bound struct {
	attrs []slog.Attr
	group string
}

func (h redacting) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h redacting) Handle(ctx context.Context, r slog.Record) error {
	next := h.next
	out := slog.NewRecord(r.Time, r.Level, redact.String(r.Message), r.PC)
	// group is the group the attributes are in, the parent of their keys.
	group := ""
	// Here, the outermost, so every handler gets it, the telemetry feature's too; first, so it stays at the top level under a group.
	tp := trace.Of(ctx)
	if tp != "" {
		next = next.WithAttrs([]slog.Attr{slog.String(TraceParentKey, tp)})
	}
	// reserved is a caller's own top-level traceparent on a traced record: dropped, so the key is there once and the context's value wins.
	reserved := func(a slog.Attr) bool { return tp != "" && group == "" && a.Key == TraceParentKey }
	for _, b := range h.bound {
		if b.group != "" && redact.Key(group, b.group) {
			// A group under a secret key (WithGroup("auth")) holds everything after it, the record's own attributes too, so it is written as Redacted whole.
			return next.WithAttrs([]slog.Attr{slog.String(b.group, redact.Redacted)}).Handle(ctx, out)
		}
		if b.group != "" {
			next, group = next.WithGroup(b.group), b.group
			continue
		}
		as := make([]slog.Attr, 0, len(b.attrs))
		for _, a := range b.attrs {
			if !reserved(a) {
				as = append(as, a)
			}
		}
		next = next.WithAttrs(hiddenAll(group, as))
	}
	r.Attrs(func(a slog.Attr) bool {
		if !reserved(a) {
			out.AddAttrs(hidden(group, a))
		}
		return true
	})
	return next.Handle(ctx, out)
}

func (h redacting) WithAttrs(as []slog.Attr) slog.Handler {
	if len(as) == 0 {
		return h
	}
	return redacting{h.next, append(h.bound[:len(h.bound):len(h.bound)], bound{attrs: as})}
}

func (h redacting) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return redacting{h.next, append(h.bound[:len(h.bound):len(h.bound)], bound{group: name})}
}

func hiddenAll(group string, as []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = hidden(group, a)
	}
	return out
}

// hidden is a, in group ("" at the top), without a secret: its whole value when its key is secret there (redact.Key), a group too, else what redact.String leaves of each text in it; a Problem stays a Problem, so its shape is logged.
// Any other value is handed on as its JSON, scrubbed, never as itself: a handler such as the telemetry feature's prints a value its own way, fields JSON leaves out and raw bytes too.
func hidden(group string, a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	if redact.Key(group, a.Key) {
		return slog.String(a.Key, redact.Redacted)
	}
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, redact.String(v.String()))
	case slog.KindGroup:
		// A group with no key is inlined, so its attributes stay in group.
		inner := cmp.Or(a.Key, group)
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(hiddenAll(inner, v.Group())...)}
	case slog.KindAny:
		var raw []byte
		switch x := v.Any().(type) {
		case error:
			var p *problem.Problem
			if errors.As(x, &p) {
				c := *p
				c.Title, c.Detail = redact.String(c.Title), redact.String(c.Detail)
				return slog.Any(a.Key, &c)
			}
			return slog.String(a.Key, redact.String(x.Error()))
		case json.RawMessage:
			raw = x
		case []byte:
			return slog.String(a.Key, redact.String(string(x)))
		default:
			var err error
			if raw, err = json.Marshal(x); err != nil {
				// Only its type, as its text could hold anything.
				return slog.String(a.Key, fmt.Sprintf("(a %T that is no JSON)", x))
			}
		}
		var tree any
		if json.Unmarshal(redact.JSONIn(a.Key, raw), &tree) != nil {
			return slog.String(a.Key, redact.String(string(raw)))
		}
		return slog.Any(a.Key, tree)
	}
	return slog.Attr{Key: a.Key, Value: v}
}
