package events

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/internal/historypage"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// HistoryPath is where the kept events are read a page at a time (contracts mankit/v5 event-history); serve holds it, as server events reads it.
const HistoryPath = serve.EventsHistoryPath

// historyRoute is GET HistoryPath; serve puts its guard in front, as the stream's, so there is no page without the token, and none while the feature is off.
func (b *broker) historyRoute() serve.Route {
	return serve.Route{Pattern: http.MethodGet + " " + HistoryPath, Handler: b.historyPage}
}

// pageFilter is what a history page keeps of an event: ?type given whole or without the product (board.changed), ?subject, ?actor and ?source as they are, ?text in the event's JSON, any case, from ?since on and before ?until.
type pageFilter struct {
	typ, subject, actor, source string
	text                        []byte
	since, until                time.Time
}

func (f pageFilter) keeps(e Event, line []byte) bool {
	return (f.typ == "" || e.Type == f.typ || strings.HasSuffix(e.Type, "."+f.typ)) &&
		(f.subject == "" || e.Subject == f.subject) &&
		(f.actor == "" || e.Actor == f.actor) &&
		(f.source == "" || e.Source == f.source) &&
		(len(f.text) == 0 || bytes.Contains(bytes.ToLower(line), f.text)) &&
		historypage.InTime(e.Time, f.since, f.until)
}

// historyPage sends the app's events older than ?before that the filters keep, newest first, at most ?limit (historypage.Query), as contracts mankit/v5 event-history:
// while the server records (Record), every server's segments of the app on disk, those of an earlier run on another address too, and what this server holds and has not written yet;
// without a history, the events it keeps (Config.Keep). At most historypage.Reads pages are read at once.
// next is the id of the page's oldest event while older ones match; a ?before no longer kept gives an empty page. A gapped event the history wrote where events were missed is an event of the page;
// a run's open and closed marks are not events, and are never sent.
func (b *broker) historyPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	refuse := func(detail string) {
		serve.WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, serve.ReasonBadHistoryQuery, detail))
	}
	limit, since, until, err := historypage.Query(q, time.Now())
	if err != nil {
		refuse(err.Error())
		return
	}
	before := q.Get("before")
	if _, _, ok := place(before); before != "" && !ok {
		refuse(fmt.Sprintf("?before=%q is not an event id of this server", before))
		return
	}
	f := pageFilter{typ: q.Get("type"), subject: q.Get("subject"), actor: q.Get("actor"), source: q.Get("source"), text: bytes.ToLower([]byte(q.Get("text"))), since: since, until: until}
	if !b.pages.Enter() {
		serve.WriteError(w, r, http.StatusServiceUnavailable, problem.Fail(problem.TypeRefused, serve.ReasonTooManyPages, fmt.Sprintf("%d pages of the events are being read, the most this server reads at once; try again later", historypage.Reads)))
		return
	}
	defer b.pages.Leave()
	items, next, oldest, err := b.page(r, before, limit, f)
	if err != nil {
		serve.WriteError(w, r, http.StatusInternalServerError, fmt.Errorf("the event history cannot be read: %w", err))
		return
	}
	historypage.Write(w, items, next, oldest)
}

// page is the events of a history page, the next page's cursor, and the time of the oldest event the disk keeps, every server's segments of the app weighed together:
// by the time in their header, then by key. A segment is read only when it can hold the page: those newer than the one ?before is in are skipped by their header, and the read stops at a segment written before ?since.
func (b *broker) page(r *http.Request, before string, limit int, f pageFilter) ([][]byte, string, time.Time, error) {
	// What the broker holds is taken first: an event written after it is on the disk listed after it, so none is missed.
	b.mu.Lock()
	h := b.hist
	held := b.kept
	if h != nil && len(h.pending) > len(held) {
		// Both end with the newest event; the longer holds the other.
		held = h.pending
	}
	held = slices.Clone(held)
	b.mu.Unlock()

	var segs []segment
	if h != nil {
		all, err := h.segments()
		if err != nil {
			return nil, "", time.Time{}, err
		}
		for _, s := range all {
			if !s.broken && s.Mark == "" {
				segs = append(segs, s)
			}
		}
		slices.SortFunc(segs, func(a, b segment) int { return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.key, b.key)) })
	}
	// The newest seq of each run on disk: an event held after it is not written yet. A run is one server's, so the held events are weighed against this server's segments only.
	written := map[string]uint64{}
	for _, s := range segs {
		written[s.run] = max(written[s.run], s.last)
	}
	held = slices.DeleteFunc(held, func(fr frame) bool {
		run, seq, ok := place(fr.id)
		return ok && seq <= written[run]
	})

	found := before == ""
	// from is the newest segment read: all of them, or, while ?before is not held, the one whose ids hold it; none holds it, and the page is empty.
	from := len(segs) - 1
	if !found && !slices.ContainsFunc(held, func(fr frame) bool { return fr.id == before }) {
		run, seq, _ := place(before)
		from = -1
		for i := len(segs) - 1; i >= 0; i-- {
			// A gapped event is <run>-<seq>-gap-<mark>, seq the one before the event it stands in front of, in the same segment.
			if s := segs[i]; s.run == run && seq+1 >= s.first && seq <= s.last {
				from = i
				break
			}
		}
		if from < 0 {
			return nil, "", oldestOf(h, segs), nil
		}
		held = nil
	}

	var items [][]byte
	next := ""
	// take weighs the next older event, and says whether the page wants more.
	take := func(line []byte) bool {
		var e Event
		if json.Unmarshal(line, &e) != nil {
			return true
		}
		if !found {
			found = e.ID == before
			return true
		}
		if !f.keeps(e, line) {
			return true
		}
		if len(items) == limit {
			next = idOf(items[len(items)-1])
			return false
		}
		items = append(items, line)
		return true
	}
	for i := len(held) - 1; i >= 0; i-- {
		if !take(lineOf(held[i].text)) {
			return items, next, oldestOf(h, segs), nil
		}
	}
	for i := from; i >= 0; i-- {
		// A segment is written just after its newest event, and the older ones before it: none holds an event from ?since on.
		// A gapped event is made just after the header's time, so the cut leaves sinceSkew.
		if !f.since.IsZero() && segs[i].Time.Before(f.since.Add(-sinceSkew)) {
			break
		}
		if err := r.Context().Err(); err != nil {
			return nil, "", time.Time{}, err
		}
		item, there, err := h.rec.Data.Get(segs[i].key)
		if err != nil {
			return nil, "", time.Time{}, err
		}
		if !there {
			// The cleaner deleted it since it was listed.
			continue
		}
		lines := bytes.Split(bytes.TrimSuffix(item.Body, []byte("\n")), []byte("\n"))[1:]
		for j := len(lines) - 1; j >= 0; j-- {
			if !take(lines[j]) {
				return items, next, oldestOf(h, segs), nil
			}
		}
	}
	return items, "", oldestOf(h, segs), nil
}

// sinceSkew is how much later than its segment's header time an event of it may be: a gapped event is made just after the header.
const sinceSkew = time.Second

// idOf is the id of an event's JSON.
func idOf(line []byte) string {
	var e struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(line, &e)
	return e.ID
}

// oldestOf is the time of the first event of the oldest segment of segs still there, zero when none is.
func oldestOf(h *history, segs []segment) time.Time {
	for _, s := range segs {
		item, there, err := h.rec.Data.Get(s.key)
		if err != nil || !there {
			continue
		}
		lines := bytes.SplitN(item.Body, []byte("\n"), 3)
		var e Event
		if len(lines) > 1 && json.Unmarshal(lines[1], &e) == nil && !e.Time.IsZero() {
			return e.Time
		}
	}
	return time.Time{}
}
