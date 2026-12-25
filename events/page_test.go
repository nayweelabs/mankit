package events_test

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/historypage"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/serve"
)

// The kept events a page at a time: GET /api/events/history (contracts mankit/v5 event-history), gated as the stream is.

type eventPage struct {
	Items        []events.Event `json:"items"`
	Next         string         `json:"next"`
	OldestKeptAt string         `json:"oldestKeptAt"`
}

// history asks for a page with query and the token, checks it is one by the contract, each gapped event mankit/v5's, and gives it with its top-level keys.
func (s *shop) history(t *testing.T, query string) (eventPage, []string) {
	t.Helper()
	resp, cancel := s.do(t, http.MethodGet, events.HistoryPath+query, map[string]string{"Authorization": "Bearer " + token})
	defer cancel()
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("%s: status %d, %s", query, resp.StatusCode, body)
	}
	if err := contracts.Validate("mankit/v5/event-history.schema.json", body); err != nil {
		t.Fatalf("%s: not a contracts event history: %v\n%s", query, err, body)
	}
	var raw struct {
		Items []json.RawMessage `json:"items"`
	}
	_ = json.Unmarshal(body, &raw)
	for _, it := range raw.Items {
		if strings.Contains(string(it), "."+events.Gapped+`"`) {
			if err := contracts.Validate("mankit/v5/stream.gapped.schema.json", it); err != nil {
				t.Fatalf("%s: %v", it, err)
			}
		}
	}
	var p eventPage
	keys := map[string]any{}
	if err := json.Unmarshal(body, &p); err != nil || json.Unmarshal(body, &keys) != nil {
		t.Fatal(err)
	}
	return p, slices.Sorted(maps.Keys(keys))
}

// pages reads every page of query, limit a page, and gives every id, newest first.
func (s *shop) pages(t *testing.T, query string, limit int) []string {
	t.Helper()
	var ids []string
	before := ""
	for range 1000 {
		p, _ := s.history(t, fmt.Sprintf("?limit=%d%s%s", limit, query, before))
		for _, e := range p.Items {
			ids = append(ids, e.ID)
		}
		if p.Next == "" {
			return ids
		}
		if len(p.Items) != limit || p.Next != p.Items[len(p.Items)-1].ID {
			t.Fatalf("next %q after %d items, want a full page and its oldest event's id", p.Next, len(p.Items))
		}
		before = "&before=" + url.QueryEscape(p.Next)
	}
	t.Fatal("the pages never end")
	return nil
}

// newestFirst is ids the other way round.
func newestFirst(ids []string) []string {
	out := slices.Clone(ids)
	slices.Reverse(out)
	return out
}

func TestTheHistoryPagesBackThroughEveryRunKeptByTheContract(t *testing.T) {
	t.Cleanup(events.Segments(2, 10*time.Millisecond))
	dir := t.TempDir()
	before := serving(t, true, keep(2), withActor)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := before.open(t, "")
	var sent []string
	var first time.Time
	for i := 1; i <= 5; i++ {
		before.add(t, fmt.Sprintf("item-%d", i))
		e, _ := live.next(t)
		if i == 1 {
			first = e.Time
		}
		sent = append(sent, e.ID)
	}
	stop()

	after := serving(t, true, keep(2), withActor)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	live = after.open(t, "")
	for i := 6; i <= 8; i++ {
		after.add(t, fmt.Sprintf("item-%d", i))
		sent = append(sent, live.ids(t, 1)...)
	}
	// What is written and what is not yet, the ring holding fewer than either: each event once, newest first, across the restart.
	if got := after.pages(t, "", 2); !slices.Equal(got, newestFirst(sent)) {
		t.Fatalf("pages gave %v, want %v", got, newestFirst(sent))
	}
	eventually(t, "the events are not all written", func() bool { return len(recordedIDs(t, dir)) == len(sent) })
	if got := after.pages(t, "", 3); !slices.Equal(got, newestFirst(sent)) {
		t.Fatalf("once written, pages gave %v, want %v", got, newestFirst(sent))
	}
	p, keys := after.history(t, "?limit=1")
	at, err := time.Parse(time.RFC3339Nano, p.OldestKeptAt)
	if err != nil || !at.Equal(first) {
		t.Fatalf("oldestKeptAt %q, want the first event's time %s", p.OldestKeptAt, first)
	}
	if want := sampleKeys(t, "event-history.json"); !slices.Equal(keys, want) {
		t.Fatalf("keys %q, want the sample's %q", keys, want)
	}
	// A place no longer kept gives an empty page.
	if p, _ := after.history(t, "?before=0123456789abcdef-1"); len(p.Items) != 0 || p.Next != "" {
		t.Fatalf("a place not kept gave %+v", p)
	}
}

// A gapped event the history wrote where events went by is an event of the page; a run's marks are none.
func TestTheHistoryShowsWhereEventsWereMissedAndNoMarks(t *testing.T) {
	dir := t.TempDir()
	before := serving(t, true, withActor)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	before.add(t, "item-1")
	if err := before.list.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	before.add(t, "item-2")
	if err := before.list.Set(events.Feature.ID, true); err != nil {
		t.Fatal(err)
	}
	before.add(t, "item-3")
	stop()
	recorded := recordedIDs(t, dir)
	if !slices.ContainsFunc(recorded, func(id string) bool { return strings.Contains(id, "-gap-") }) {
		t.Fatalf("history %v, want a gapped event", recorded)
	}

	after := serving(t, true, withActor)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	if got := after.pages(t, "", 1); !slices.Equal(got, newestFirst(recorded)) {
		t.Fatalf("pages gave %v, want the history %v newest first", got, newestFirst(recorded))
	}
}

func TestTheHistoryFiltersOnTheServer(t *testing.T) {
	s := serving(t, true, withActor)
	s.record(t, t.TempDir(), "127.0.0.1:7001", lots, nil)
	live := s.open(t, "")
	for i := 1; i <= 3; i++ {
		s.add(t, "item-"+strconv.Itoa(i))
	}
	s.change(t, http.MethodDelete, "/api/items/item-1", nil)
	all := live.ids(t, 4)
	e, _ := s.history(t, "?limit=1")
	actor := e.Items[0].Actor
	now := time.Now().UTC()
	for query, want := range map[string][]string{
		"&type=item.added":        newestFirst(all[:3]),
		"&type=shop.item.removed": {all[3]},
		"&subject=item-1":         {all[3], all[0]},
		"&source=/shop/main":      newestFirst(all),
		"&source=/shop/other":     nil,
		"&actor=" + actor:         newestFirst(all),
		"&actor=nobody":           nil,
		"&text=ITEM-2":            {all[1]},
		"&since=1h":               newestFirst(all),
		"&since=" + url.QueryEscape(now.Add(time.Hour).Format(time.RFC3339)):  nil,
		"&until=" + url.QueryEscape(now.Add(-time.Hour).Format(time.RFC3339)): nil,
	} {
		if got := s.pages(t, query, 2); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
}

// Without a history on disk, the page holds what the broker keeps, and says nothing is kept.
func TestWithoutARecordingTheHistoryIsWhatTheBrokerKeeps(t *testing.T) {
	s := serving(t, true, keep(2))
	live := s.open(t, "")
	for i := 1; i <= 3; i++ {
		s.add(t, "item-"+strconv.Itoa(i))
	}
	sent := live.ids(t, 3)
	p, _ := s.history(t, "")
	if got := []string{p.Items[0].ID, p.Items[1].ID}; len(p.Items) != 2 || !slices.Equal(got, newestFirst(sent[1:])) || p.Next != "" || p.OldestKeptAt != "" {
		t.Fatalf("page %+v, want the 2 kept, newest first, and no next or oldestKeptAt", p)
	}
}

// The shop answers envelope/v1, which carries the reason as its code, read as the type.
func TestTheHistoryRefusesAQueryItDoesNotTake(t *testing.T) {
	s := serving(t, true)
	for _, query := range []string{"?limit=0", "?limit=" + strconv.Itoa(historypage.MaxLimit+1), "?limit=some", "?before=nowhere", "?since=yesterday", "?until=tomorrow"} {
		resp, cancel := s.do(t, http.MethodGet, events.HistoryPath+query, map[string]string{"Authorization": "Bearer " + token})
		refusal(t, resp, http.StatusBadRequest, serve.ReasonBadHistoryQuery, "")
		resp.Body.Close()
		cancel()
	}
}

// Like the stream: the token's, and closed with streaming-events, by the owner or on the machine.
func TestTheHistoryIsGatedAsTheStream(t *testing.T) {
	s := serving(t, true)
	resp, cancel := s.do(t, http.MethodGet, events.HistoryPath, nil)
	refusal(t, resp, http.StatusUnauthorized, problem.TypeRefused, serve.ReasonToken)
	resp.Body.Close()
	cancel()
	if err := s.list.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	resp, cancel = s.do(t, http.MethodGet, events.HistoryPath, map[string]string{"Authorization": "Bearer " + token})
	refusal(t, resp, http.StatusNotFound, problem.TypeNotFound, "")
	resp.Body.Close()
	cancel()

	name := app.FeatureOffVariable(events.Feature.ID)
	t.Setenv(name, features.OffValue)
	off := serving(t, true)
	resp, cancel = off.do(t, http.MethodGet, events.HistoryPath, map[string]string{"Authorization": "Bearer " + token})
	defer cancel()
	defer resp.Body.Close()
	var env serve.Envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound || len(env.Errors) != 1 || !(env.Errors[0].Type == problem.TypeNotFound && env.Errors[0].Reason == features.ReasonEnvOff || env.Errors[0].Type == features.ReasonEnvOff) ||
		!strings.Contains(env.Errors[0].Detail, name) {
		t.Fatalf("the variable set: status %d, errors %+v", resp.StatusCode, env.Errors)
	}
}

// sampleKeys is the top-level keys of a contracts sample.
func sampleKeys(t *testing.T, name string) []string {
	t.Helper()
	raw, err := contracts.FS.ReadFile("mankit/v5/samples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(doc))
}

// fetchPage asks for a page as history does, without a test to fail, so a goroutine may ask: its status and page.
func (s *shop) fetchPage(query string) (int, eventPage, error) {
	req, _ := http.NewRequest(http.MethodGet, s.url+events.HistoryPath+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, eventPage{}, err
	}
	defer resp.Body.Close()
	var p eventPage
	if resp.StatusCode == http.StatusOK {
		err = json.NewDecoder(resp.Body).Decode(&p)
	}
	return resp.StatusCode, p, err
}

// A server started again on another address still pages the run before it, which the app still keeps, and oldestKeptAt is that run's first event.
func TestTheHistoryPagesARunOnAnotherAddress(t *testing.T) {
	t.Cleanup(events.Segments(2, 10*time.Millisecond))
	dir := t.TempDir()
	before := serving(t, true, withActor)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := before.open(t, "")
	var sent []string
	var first time.Time
	for i := 1; i <= 3; i++ {
		before.add(t, fmt.Sprintf("item-%d", i))
		e, _ := live.next(t)
		if i == 1 {
			first = e.Time
		}
		sent = append(sent, e.ID)
	}
	stop()

	after := serving(t, true, withActor)
	after.record(t, dir, "127.0.0.1:7002", lots, nil)
	live = after.open(t, "")
	for i := 4; i <= 5; i++ {
		after.add(t, fmt.Sprintf("item-%d", i))
		sent = append(sent, live.ids(t, 1)...)
	}
	if got := after.pages(t, "", 2); !slices.Equal(got, newestFirst(sent)) {
		t.Fatalf("pages gave %v, want both addresses' %v", got, newestFirst(sent))
	}
	p, _ := after.history(t, "?limit=1")
	if at, err := time.Parse(time.RFC3339Nano, p.OldestKeptAt); err != nil || !at.Equal(first) {
		t.Fatalf("oldestKeptAt %q, want the first run's first event %s", p.OldestKeptAt, first)
	}
}

// Two servers of one app recording at once: each pages both servers' events, each once.
func TestTheHistoryPagesTwoServersTogether(t *testing.T) {
	t.Cleanup(events.Segments(2, 5*time.Millisecond))
	dir := t.TempDir()
	var shops []*shop
	var lives []*stream
	for _, server := range []string{"127.0.0.1:7001", "127.0.0.1:7002"} {
		s := serving(t, true)
		s.record(t, dir, server, lots, nil)
		shops, lives = append(shops, s), append(lives, s.open(t, ""))
	}
	for n := range 5 {
		for _, s := range shops {
			s.add(t, fmt.Sprintf("item-%d", n))
		}
	}
	var all []string
	for _, live := range lives {
		all = append(all, live.ids(t, 5)...)
	}
	eventually(t, "the events are not all written", func() bool { return len(recordedIDs(t, dir)) == len(all) })
	for i, s := range shops {
		got := s.pages(t, "", 3)
		if len(got) != len(all) || !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(all))) {
			t.Fatalf("server %d paged %v, want every server's %v once", i, got, all)
		}
	}
}

// Pages read while events are written each answer, and a walk through them gives each event once.
func TestTheHistoryPagesWhileEventsAreWritten(t *testing.T) {
	t.Cleanup(events.Segments(2, 5*time.Millisecond))
	s := serving(t, true)
	s.record(t, t.TempDir(), "127.0.0.1:7001", lots, nil)
	done := make(chan struct{})
	failed := make(chan string, 1)
	go func() {
		defer close(failed)
		for {
			select {
			case <-done:
				return
			default:
			}
			seen := map[string]bool{}
			before := ""
			for {
				status, p, err := s.fetchPage("?limit=3" + before)
				if err != nil || status != http.StatusOK && status != http.StatusServiceUnavailable {
					failed <- fmt.Sprintf("status %d: %v", status, err)
					return
				}
				for _, e := range p.Items {
					if seen[e.ID] {
						failed <- e.ID + " twice in one walk"
						return
					}
					seen[e.ID] = true
				}
				if p.Next == "" {
					break
				}
				before = "&before=" + url.QueryEscape(p.Next)
			}
		}
	}()
	for i := range 30 {
		s.add(t, fmt.Sprintf("item-%d", i))
	}
	close(done)
	if why, ok := <-failed; ok {
		t.Fatal(why)
	}
}

// Pages read while the cleaner deletes old segments each answer: a segment gone since it was listed is passed over.
func TestTheHistoryPagesWhileTheCleanerDeletes(t *testing.T) {
	dir := t.TempDir()
	var planted []string
	for i := range 40 {
		planted = append(planted, plant(t, dir, fmt.Sprintf("%016x", i+1), time.Now().Add(-72*time.Hour+time.Duration(i)*time.Second), 200))
	}
	s := serving(t, true)
	done := make(chan struct{})
	failed := make(chan string, 1)
	go func() {
		defer close(failed)
		for {
			select {
			case <-done:
				return
			default:
			}
			if status, _, err := s.fetchPage("?limit=1000"); err != nil || status != http.StatusOK && status != http.StatusServiceUnavailable {
				failed <- fmt.Sprintf("status %d: %v", status, err)
				return
			}
		}
	}()
	s.record(t, dir, "127.0.0.1:7001", retention.Limits{Age: 24 * time.Hour, Size: 1 << 30}, nil)
	eventually(t, "the old segments are not cleaned", func() bool {
		return !slices.ContainsFunc(segments(t, dir), func(name string) bool { return slices.Contains(planted, name) })
	})
	close(done)
	if why, ok := <-failed; ok {
		t.Fatal(why)
	}
}

// A gapped event is made just after its segment's header time: ?since between the two still finds it.
func TestTheHistorySinceKeepsAnEventJustPastItsSegmentsHeader(t *testing.T) {
	dir := t.TempDir()
	since := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	run := "00000000000000aa"
	name := filepath.Join(dir, "events", since.Format("2006-01-02"), run+"-1.jsonl")
	head := fmt.Sprintf(`{"first":"%s-1","last":"%s-1","count":1,"time":%q,"server":"elsewhere:1"}`, run, run, since.Add(-500*time.Millisecond).Format(time.RFC3339Nano))
	line := fmt.Sprintf(`{"specversion":"1.0","id":"%s-1","type":"shop.stream.gapped","source":"/shop/main","time":%q}`, run, since.Add(100*time.Millisecond).Format(time.RFC3339Nano))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(head+"\n"+line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := serving(t, true)
	s.record(t, dir, "127.0.0.1:7001", lots, nil)
	status, p, err := s.fetchPage("?since=" + url.QueryEscape(since.Format(time.RFC3339)))
	if err != nil || status != http.StatusOK || !slices.ContainsFunc(p.Items, func(e events.Event) bool { return e.ID == run+"-1" }) {
		t.Fatalf("status %d, %v: page %+v, want %s-1", status, err, p, run)
	}
}
