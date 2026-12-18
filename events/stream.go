package events

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// Path is where the stream is served, one per server (ADR-E3); serve holds it, as its server events command reads it.
const Path = serve.EventsPath

// Replay is the query parameter that asks a stream opened without Last-Event-ID for the newest kept events first, at most Keep: ?replay=20.
const Replay = "replay"

// Replayed is the comment a stream sends once what it replays is sent, so a reader that wants only what is kept knows where it ends.
const Replayed = serve.EventsReplayed

// ReasonBadReplay is the reason a stream is refused with when ?replay is not a whole number of 0 or more.
const ReasonBadReplay = serve.ReasonBadReplay

// route is GET /api/events; serve puts its guard in front, so there is no stream without the token, and none while the feature is off.
func (b *broker) route() serve.Route {
	return serve.Route{Pattern: http.MethodGet + " " + Path, Handler: b.stream}
}

// stream sends the kept events after Last-Event-ID, or the newest ?replay ones without it, then the Replayed comment, then each new one, with a comment on an idle line; it ends when the client leaves, the server stops or the feature is closed.
func (b *broker) stream(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	recent := 0
	if v := r.URL.Query().Get(Replay); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			serve.WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, ReasonBadReplay, fmt.Sprintf("?%s=%q is not a whole number of 0 or more", Replay, v)))
			return
		}
		recent = n
	}
	replay, ch, err := b.subscribe(r, r.Header.Get("Last-Event-ID"), recent)
	if errors.Is(err, errTooManyStreams) {
		serve.WriteError(w, r, http.StatusServiceUnavailable, problem.Fail(problem.TypeRefused, ReasonTooManyStreams, fmt.Sprintf("%d streams are open, the most this server keeps; try again later", b.cfg.Streams)))
		return
	}
	if err != nil {
		serve.WriteError(w, r, http.StatusInternalServerError, err)
		return
	}
	defer b.unsubscribe(ch)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	for _, text := range replay {
		if _, err := w.Write(text); err != nil {
			return
		}
	}
	if _, err := w.Write([]byte(": " + Replayed + "\n\n")); err != nil {
		return
	}
	if rc.Flush() != nil {
		return
	}
	beat := time.NewTicker(b.cfg.Heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-serve.Stopping(r):
			return
		case text, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write(text); err != nil || rc.Flush() != nil {
				return
			}
		case <-beat.C:
			if on, err := b.list.On(Feature.ID); err != nil || !on {
				b.forget()
				return
			}
			if _, err := w.Write([]byte(": heartbeat\n\n")); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}
