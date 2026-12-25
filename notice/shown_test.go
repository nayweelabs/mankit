package notice_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/notice"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/trace"
)

const (
	sender = "rule tell-when-blocked"
	tp     = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	token  = "s3cret"
)

var app = serve.App{ID: "shop", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v2", Org: "naywee", Envelope: "v3"}}}

// record is one line of the log, as logs writes it.
type record struct {
	SeverityText string         `json:"severityText"`
	Body         string         `json:"body"`
	Attributes   map[string]any `json:"attributes"`
}

// shop is the module of a shop whose settings are set, logging to the buffer it answers.
func shop(set map[string]string) (notice.Notices, *bytes.Buffer) {
	var out bytes.Buffer
	return notice.Notices{Product: "shop", Settings: func(key string) string { return set[key] }, Log: logs.New(&out, "shop", "1.0.0")}, &out
}

// show shows note under the trace tp and answers the event's data, checked against the contract.
func show(t *testing.T, n notice.Notices, note notice.Note) notice.Shown {
	t.Helper()
	e, err := n.Show(trace.With(context.Background(), tp), sender, note)
	if err != nil {
		t.Fatal(err)
	}
	return shownOf(t, e)
}

func shownOf(t *testing.T, e events.Event) notice.Shown {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v5/notice.shown.schema.json", b); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	var s notice.Shown
	if err := json.Unmarshal(e.Data, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func lines(t *testing.T, out *bytes.Buffer) []record {
	t.Helper()
	var recs []record
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r record
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("%v: %s", err, l)
		}
		recs = append(recs, r)
	}
	return recs
}

func TestAnUnknownMeaningFallsBackToWarning(t *testing.T) {
	n, out := shop(nil)
	s := show(t, n, notice.Note{Text: "Card 12 is blocked", Meaning: "blabla"})
	if s.Meaning != "blabla" || s.Kind != notice.KindStandard || s.Place != "bottom-right" || s.Time != "" {
		t.Fatalf("shown as %+v, want the sender's meaning with warning's display", s)
	}
	r := lines(t, out)[0]
	if r.SeverityText != "WARN" || r.Body != "no mapping for 'blabla' from rule tell-when-blocked, shown as warning" {
		t.Fatalf("log line %s %q", r.SeverityText, r.Body)
	}
}

func TestAMeaningMappedToNoKindFallsBackAsAnUnknownOne(t *testing.T) {
	n, out := shop(map[string]string{notice.ShowKey(notice.Success): "popup", notice.FallbackKey: notice.Info})
	s := show(t, n, notice.Note{Text: "Card 12 moved", Meaning: notice.Success})
	if s.Kind != notice.KindToast || s.Time != "10s" {
		t.Fatalf("shown as %+v, want info's display, the fallback's", s)
	}
	if r := lines(t, out)[0]; r.Body != "no mapping for 'success' from rule tell-when-blocked, shown as info" {
		t.Fatalf("log line %q", r.Body)
	}
}

func TestAToastLeavesAfterItsTime(t *testing.T) {
	n, _ := shop(nil)
	if s := show(t, n, notice.Note{Text: "Card 12 moved", Meaning: notice.Success}); s.Kind != notice.KindToast || s.Time != "10s" {
		t.Fatalf("shown as %+v, want a toast of 10s", s)
	}
	n, _ = shop(map[string]string{notice.TimeKey: "1.5s"})
	if s := show(t, n, notice.Note{Text: "Card 12 moved", Meaning: notice.Info}); s.Time != "1.5s" {
		t.Fatalf("time %q, want notify.toast.time's 1.5s", s.Time)
	}
	if s := show(t, n, notice.Note{Text: "Card 12 is blocked", Meaning: notice.Warning}); s.Time != "" {
		t.Fatalf("a standard has time %q, want none", s.Time)
	}
}

func TestTheToastTimeTakesAQueueWaitDuration(t *testing.T) {
	k, ok := settings.Find(notice.Keys, notice.TimeKey)
	if !ok || k.Default != "10s" {
		t.Fatalf("key %+v", k)
	}
	for _, v := range []string{"10s", "1.5s", "2m", "1h30m"} {
		if err := k.Check(k, v); err != nil {
			t.Errorf("%s refused: %v", v, err)
		}
	}
	for _, v := range []string{"0s", "0.0m", "500ms", "ten", "10", "-1s"} {
		if err := k.Check(k, v); err == nil {
			t.Errorf("%s taken", v)
		}
	}
}

func TestEachKindShowsAtItsPlace(t *testing.T) {
	n, _ := shop(nil)
	q := show(t, n, notice.Note{Text: "Remove card 12?", Meaning: notice.Question, Question: json.RawMessage(`{"id":"q1a2b3c4d5e6f7g8h9","action":"delete","system":false,"style":"yes_no","detail":"Card 12 is removed."}`)})
	if q.Kind != notice.KindQuestion || q.Place != "center" {
		t.Fatalf("question shown as %+v, want at the centre", q)
	}
	if s := show(t, n, notice.Note{Text: "Card 12 moved", Meaning: notice.Success}); s.Place != "bottom-right" {
		t.Fatalf("toast at %q, want bottom right", s.Place)
	}
	n, _ = shop(map[string]string{notice.PlaceKey(notice.KindToast): "top-right"})
	if s := show(t, n, notice.Note{Text: "Card 12 moved", Meaning: notice.Success}); s.Place != "top-right" {
		t.Fatalf("toast at %q, want notify.toast.place's top-right", s.Place)
	}
}

func TestEachMessageIsOneLogLineWithItsTrace(t *testing.T) {
	n, out := shop(nil)
	e, err := n.Show(trace.With(context.Background(), tp), sender, notice.Note{Text: "Card 12 is blocked", Meaning: notice.Error, Details: &notice.Details{Reason: "blocked"}})
	if err != nil {
		t.Fatal(err)
	}
	recs := lines(t, out)
	if len(recs) != 1 {
		t.Fatalf("%d lines, want one", len(recs))
	}
	r := recs[0]
	if r.SeverityText != "ERROR" || r.Body != "Card 12 is blocked" || r.Attributes[logs.TraceParentKey] != tp || r.Attributes[notice.SenderKey] != sender || e.TraceParent != tp {
		t.Fatalf("line %+v, event trace %q", r, e.TraceParent)
	}
	// With no trace in the context the message starts one, the same in its event and its line.
	n, out = shop(nil)
	e, err = n.Show(context.Background(), sender, notice.Note{Text: "Card 12 moved", Meaning: notice.Info})
	if err != nil {
		t.Fatal(err)
	}
	if !trace.Valid(e.TraceParent) || lines(t, out)[0].Attributes[logs.TraceParentKey] != e.TraceParent {
		t.Fatalf("event trace %q, line %s", e.TraceParent, out)
	}
}

func TestANoteTheContractRefusesIsShownNowhere(t *testing.T) {
	n, out := shop(nil)
	for _, note := range []notice.Note{
		{Meaning: notice.Info},
		{Text: "Card 12", Meaning: "Not A Word"},
		{Text: "Remove card 12?", Meaning: notice.Question},
		{Text: "Card 12", Meaning: notice.Info, Question: json.RawMessage(`{}`)},
	} {
		if _, err := n.Show(context.Background(), sender, note); err == nil {
			t.Errorf("%+v taken", note)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("logged %s", out)
	}
}

// serving is a shop with live events on and its history route, behind serve's guard, logging to the file it answers.
func serving(t *testing.T) (notice.Notices, string, string) {
	t.Helper()
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	servers := filepath.Join(data, home.Org, home.Folder(app.ID), "servers")
	if err := os.MkdirAll(servers, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(servers, "token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list := features.New([]features.Feature{events.Feature}, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }, On: func() ([]string, error) { return nil, nil }})
	if err := events.Attach(list, events.Config{Product: "shop", Thing: "main", Catalog: []string{"shop." + notice.ShownType}, Heartbeat: 20 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if err := list.Set(events.Feature.ID, true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "shop.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	n := notice.Notices{Product: "shop", Log: logs.New(f, "shop", "1.0.0"), Events: list}
	h, err := app.Handler(serve.Site{Routes: []serve.Route{n.Route(path)}, Features: list}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return n, srv.URL, path
}

func get(t *testing.T, ctx context.Context, url string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %d", url, resp.StatusCode)
	}
	return resp
}

func TestEachMessageIsSentAsNoticeShown(t *testing.T) {
	n, url, _ := serving(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp := get(t, ctx, url+events.Path)
	defer resp.Body.Close()
	sent, err := n.Show(trace.With(ctx, tp), sender, notice.Note{Text: "Card 12 moved", Meaning: notice.Success})
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(resp.Body)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream ended: %v", err)
		}
		if data, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "data: "); ok {
			var e events.Event
			if err := json.Unmarshal([]byte(data), &e); err != nil {
				t.Fatal(err)
			}
			if e.Type != "shop.notice.shown" || e.ID != sent.ID || e.TraceParent != tp || e.Source != "/shop/main" {
				t.Fatalf("event %s, want the one sent, %s", data, sent.ID)
			}
			if err := contracts.Validate("mankit/v5/notice.shown.schema.json", []byte(data)); err != nil {
				t.Fatalf("%v\n%s", err, data)
			}
			return
		}
	}
}

func TestTheHistoryIsReadFromTheLog(t *testing.T) {
	n, url, path := serving(t)
	ctx := trace.With(context.Background(), tp)
	first, err := n.Show(ctx, sender, notice.Note{Text: "Card 12 moved", Meaning: notice.Success})
	if err != nil {
		t.Fatal(err)
	}
	n.Log.Info("an app's own line, no message")
	second, err := n.Show(ctx, sender, notice.Note{Text: "Card 12 is blocked", Meaning: "blabla"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := notice.History(path, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("history %+v, want the two messages newest first", list)
	}
	if s := shownOf(t, list[0]); s.Meaning != "blabla" || s.Kind != notice.KindStandard || list[0].TraceParent != tp {
		t.Fatalf("read back as %+v", s)
	}
	resp := get(t, context.Background(), url+notice.Path)
	defer resp.Body.Close()
	var body bytes.Buffer
	if _, err := body.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v5/notice-list.schema.json", body.Bytes()); err != nil {
		t.Fatalf("%v\n%s", err, body.Bytes())
	}
	var answer struct {
		Kind string
		Data []events.Event
	}
	if err := json.Unmarshal(body.Bytes(), &answer); err != nil || answer.Kind != notice.Kind || len(answer.Data) != 2 || answer.Data[0].ID != second.ID {
		t.Fatalf("answer %s (%v)", body.Bytes(), err)
	}
}

func TestNoLogYetIsAnEmptyHistory(t *testing.T) {
	list, err := notice.History(filepath.Join(t.TempDir(), "shop.log"), "shop")
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("history %v (%v), want empty", list, err)
	}
}
