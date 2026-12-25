// Package historypage is what the event and log history pages share (contracts mankit/v5 history-page): the query they take, the page they send and how many are read at once.
// It is internal so mankit v5 keeps no API for it; serve and events serve the pages, and serve's server events and server logs read them.
package historypage

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"
)

// Limit is how many records a page holds when ?limit is not given; MaxLimit is the most it holds.
const (
	Limit    = 200
	MaxLimit = 1000
)

// Reads is how many pages of one stream a server reads at once; one more is refused, as a stream past serve.LogStreams is, as every page may read the whole kept history.
const Reads = 4

// Gate counts the pages of one stream being read, at most Reads.
type Gate struct{ open atomic.Int32 }

// Enter is whether one more page may be read now; each true is followed by Leave once the page is sent.
func (g *Gate) Enter() bool {
	if g.open.Add(1) > Reads {
		g.open.Add(-1)
		return false
	}
	return true
}

// Leave ends a page Enter let in.
func (g *Gate) Leave() { g.open.Add(-1) }

// Query is a page's ?limit, Limit without it, and its ?since and ?until (Time); zero when not given. A page keeps a record from since on and before until.
func Query(q url.Values, now time.Time) (limit int, since, until time.Time, err error) {
	limit = Limit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxLimit {
			return 0, since, until, fmt.Errorf("?limit=%q is not a whole number from 1 to %d", v, MaxLimit)
		}
		limit = n
	}
	if since, err = Time("?since", q.Get("since"), now); err != nil {
		return 0, since, until, err
	}
	if until, err = Time("?until", q.Get("until"), now); err != nil {
		return 0, since, until, err
	}
	return limit, since, until, nil
}

// Time is v, a duration back from now, such as 10m, or an RFC 3339 time; zero when empty. name is how the refusal names it, such as ?since or --since.
func Time(name, v string, now time.Time) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if d, err := time.ParseDuration(v); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%s %q is neither a duration, such as 10m, nor an RFC 3339 time, such as 2026-12-18T09:00:00Z", name, v)
}

// InTime is whether at is from since on and before until, each zero for no bound.
func InTime(at, since, until time.Time) bool {
	return (since.IsZero() || !at.Before(since)) && (until.IsZero() || at.Before(until))
}

// Page is a page as it is sent: no envelope, each item as it is.
type Page struct {
	Items        []json.RawMessage `json:"items"`
	Next         string            `json:"next,omitempty"`
	OldestKeptAt string            `json:"oldestKeptAt,omitempty"`
}

// Write answers a page: items newest first, next the cursor of the next older page, empty at the end, and oldest the time of the oldest record kept, zero while none is.
func Write(w http.ResponseWriter, items [][]byte, next string, oldest time.Time) {
	p := Page{Items: make([]json.RawMessage, 0, len(items)), Next: next}
	for _, it := range items {
		p.Items = append(p.Items, it)
	}
	if !oldest.IsZero() {
		p.OldestKeptAt = oldest.UTC().Format(time.RFC3339Nano)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(p)
}
