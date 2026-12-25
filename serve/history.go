package serve

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// EventsHistoryPath is where an app's kept events are read a page at a time (contracts mankit/v5 event-history), gated as EventsPath is; events serves it, server events reads it.
const EventsHistoryPath = EventsPath + "/history"

// LogsHistoryPath is where a detached server's kept log is read a page at a time (contracts mankit/v5 log-history), gated as LogsPath is.
const LogsHistoryPath = LogsPath + "/history"

// HistoryLimit is how many records a history page holds when ?limit is not given; MaxHistoryLimit is the most it holds (contracts mankit/v5 history-page).
const (
	HistoryLimit    = 200
	MaxHistoryLimit = 1000
)

// ReasonBadHistoryQuery is the reason a history page is refused with when ?before, ?limit, ?since, ?until or ?level is not one it takes.
const ReasonBadHistoryQuery = "bad_history_query"

// HistoryQuery is a history page's ?limit, HistoryLimit without it, and its ?since and ?until, each a duration back from now, such as 10m, or an RFC 3339 time; zero when not given.
// A page keeps a record from since on and before until.
func HistoryQuery(q url.Values, now time.Time) (limit int, since, until time.Time, err error) {
	limit = HistoryLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxHistoryLimit {
			return 0, since, until, fmt.Errorf("?limit=%q is not a whole number from 1 to %d", v, MaxHistoryLimit)
		}
		limit = n
	}
	if since, err = timeOf("since", q.Get("since"), now); err != nil {
		return 0, since, until, err
	}
	if until, err = timeOf("until", q.Get("until"), now); err != nil {
		return 0, since, until, err
	}
	return limit, since, until, nil
}

// timeOf is v, a duration back from now or an RFC 3339 time; zero when empty.
func timeOf(name, v string, now time.Time) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if d, err := time.ParseDuration(v); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("?%s=%q is neither a duration, such as 10m, nor an RFC 3339 time, such as 2026-12-18T09:00:00Z", name, v)
}

// InHistoryTime is whether at is from since on and before until, each zero for no bound.
func InHistoryTime(at, since, until time.Time) bool {
	return (since.IsZero() || !at.Before(since)) && (until.IsZero() || at.Before(until))
}

// historyPage is a history page as it is sent (contracts mankit/v5 history-page): no envelope, each item as it is.
type historyPage struct {
	Items        []json.RawMessage `json:"items"`
	Next         string            `json:"next,omitempty"`
	OldestKeptAt string            `json:"oldestKeptAt,omitempty"`
}

// WriteHistoryPage answers a history page: items newest first, next the cursor of the next older page, empty at the end, and oldest the time of the oldest record kept, zero while none is.
func WriteHistoryPage(w http.ResponseWriter, items [][]byte, next string, oldest time.Time) {
	p := historyPage{Items: make([]json.RawMessage, 0, len(items)), Next: next}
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

// logHistory is GET LogsHistoryPath, served while the feature streaming-logs is on, as the log stream is: the kept log at path, every file rotated from it and the file itself, a page at a time, newest first (contracts mankit/v5 log-history).
// It sends at most ?limit records before ?before, a place a page gave as next (logPos), of ?level and above, holding ?text in their JSON, any case, from ?since on and before ?until, each scrubbed of secrets as the stream sends it;
// next is the place of the page's oldest record while older ones match, and a ?before no kept file holds gives an empty page. A line that is no record is never sent.
func (a App) logHistory(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if path == "" {
			WriteError(w, r, http.StatusNotFound, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s logs to its own terminal: only a detached server (serve --detach) has a log the page can read", a.command())))
			return
		}
		q := r.URL.Query()
		refuse := func(detail string) {
			WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, ReasonBadHistoryQuery, detail))
		}
		limit, since, until, err := HistoryQuery(q, time.Now())
		if err != nil {
			refuse(err.Error())
			return
		}
		least := 0
		if v := q.Get("level"); v != "" {
			n, ok := levels[strings.ToLower(v)]
			if !ok {
				refuse(fmt.Sprintf("?level=%q is not one of debug, info, warn or error", v))
				return
			}
			least = n
		}
		before := q.Get("before")
		if before != "" && !logPlace.MatchString(before) {
			refuse(fmt.Sprintf("?before=%q is not a place in the log, <generation>:<offset>", before))
			return
		}
		text := bytes.ToLower([]byte(q.Get("text")))

		type kept struct {
			line []byte
			at   string
		}
		// The newest limit+1 records that match before the place, oldest first: one more than the page says older ones match.
		var page []kept
		var oldest time.Time
		reached := before == ""
		stopped := false
		err = readLog(r.Context(), path, false, func(line []byte, at logPos) {
			if stopped {
				return
			}
			if before != "" && at.String() == before {
				reached, stopped = true, true
				return
			}
			line = redact.JSON(line, true)
			var rec logs.Record
			if json.Unmarshal(line, &rec) != nil || rec.Timestamp == "" {
				return
			}
			stamp, err := time.Parse(time.RFC3339Nano, rec.Timestamp)
			if oldest.IsZero() && err == nil {
				oldest = stamp
			}
			if rec.SeverityNumber < least || len(text) > 0 && !bytes.Contains(bytes.ToLower(line), text) || err == nil && !InHistoryTime(stamp, since, until) {
				return
			}
			page = append(page, kept{line: bytes.Clone(line), at: at.String()})
			if len(page) > limit+1 {
				page = page[1:]
			}
		}, nil)
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, fmt.Errorf("the log cannot be read: %w", err))
			return
		}
		if !reached {
			page = nil
		}
		next := ""
		if len(page) > limit {
			page = page[1:]
			next = page[0].at
		}
		items := make([][]byte, 0, len(page))
		for i := len(page) - 1; i >= 0; i-- {
			items = append(items, page[i].line)
		}
		WriteHistoryPage(w, items, next, oldest)
	}
}
