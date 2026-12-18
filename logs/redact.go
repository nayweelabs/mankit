package logs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// redacting hands every record to next without a secret: an attribute whose key is secret is written as redact.Redacted, and the message and every value as redact.String leaves them.
type redacting struct{ next slog.Handler }

func (h redacting) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h redacting) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, redact.String(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(hidden(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h redacting) WithAttrs(as []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = hidden(a)
	}
	return redacting{h.next.WithAttrs(out)}
}

func (h redacting) WithGroup(name string) slog.Handler { return redacting{h.next.WithGroup(name)} }

// hidden is a without a secret: its whole value when its key is secret, else what redact.String leaves of each text in it; a Problem stays a Problem, so its shape is logged.
func hidden(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	if v.Kind() != slog.KindGroup && redact.Key(a.Key) {
		return slog.String(a.Key, redact.Redacted)
	}
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, redact.String(v.String()))
	case slog.KindGroup:
		group := v.Group()
		out := make([]slog.Attr, len(group))
		for i, g := range group {
			out[i] = hidden(g)
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(out...)}
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			var p *problem.Problem
			if errors.As(err, &p) {
				c := *p
				c.Title, c.Detail = redact.String(c.Title), redact.String(c.Detail)
				return slog.Any(a.Key, &c)
			}
			return slog.String(a.Key, redact.String(err.Error()))
		}
		raw, err := json.Marshal(v.Any())
		if err != nil {
			return slog.String(a.Key, redact.String(fmt.Sprint(v.Any())))
		}
		clean := redact.JSON(raw, true)
		if string(clean) == string(raw) {
			return slog.Attr{Key: a.Key, Value: v}
		}
		var tree any
		_ = json.Unmarshal(clean, &tree)
		return slog.Any(a.Key, tree)
	}
	return slog.Attr{Key: a.Key, Value: v}
}
