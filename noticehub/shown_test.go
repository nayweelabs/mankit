package noticehub_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/noticehub"
	"go.naywee.com/mankit/v5/problem"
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
func shop(set map[string]string) (noticehub.Notices, *bytes.Buffer) {
	var out bytes.Buffer
	return noticehub.Notices{Product: "shop", Settings: func(key string) string { return set[key] }, Log: logs.New(&out, "shop", "1.0.0")}, &out
}

// show shows note under the trace tp and answers the event's data, checked against the contract.
func show(t *testing.T, n noticehub.Notices, note noticehub.Note) noticehub.Shown {
	t.Helper()
	e, err := n.Show(trace.With(context.Background(), tp), sender, note)
	if err != nil {
		t.Fatal(err)
	}
	return shownOf(t, e)
}

func shownOf(t *testing.T, e events.Event) noticehub.Shown {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v5/notice.shown.schema.json", b); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	var s noticehub.Shown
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
	s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"})
	if s.Meaning != "blabla" || s.ShownAs != noticehub.Warning || s.Kind != noticehub.KindStandard || s.Place != "bottom-right" || s.Time != "" {
		t.Fatalf("shown as %+v, want the sender's meaning shown as warning", s)
	}
	r := lines(t, out)[0]
	if r.SeverityText != "WARN" || r.Body != "no mapping for 'blabla' from rule tell-when-blocked, shown as warning" {
		t.Fatalf("log line %s %q", r.SeverityText, r.Body)
	}
}

func TestShowGivesNoMeaningTheFallback(t *testing.T) {
	n, out := shop(map[string]string{noticehub.FallbackKey: noticehub.Warning})
	s := show(t, n, noticehub.Note{Text: "Card 12 is blocked"})
	if s.Meaning != noticehub.Warning || s.Kind != noticehub.KindStandard || s.Place != "bottom-right" {
		t.Fatalf("shown as %+v, want warning and its display", s)
	}
	recs := lines(t, out)
	if len(recs) != 1 || recs[0].SeverityText != "WARN" || recs[0].Body != "Card 12 is blocked" {
		t.Fatalf("log %+v, want one ordinary line at warning's level", recs)
	}
}

func TestShowGivesNoMeaningTheDefaultFallback(t *testing.T) {
	n, out := shop(map[string]string{noticehub.FallbackKey: "Not A Word"})
	s := show(t, n, noticehub.Note{Text: "Card 12 is blocked"})
	k, _ := settings.Find(noticehub.Keys, noticehub.FallbackKey)
	if s.Meaning != k.Default || s.Meaning == "" {
		t.Fatalf("shown as %+v, want the fallback's default %q", s, k.Default)
	}
	if recs := lines(t, out); len(recs) != 1 || recs[0].Body != "Card 12 is blocked" {
		t.Fatalf("log %+v, want one ordinary line", recs)
	}
}

func TestShowGivesNoMeaningTheDefaultWhenTheFallbackIsUnmapped(t *testing.T) {
	n, out := shop(map[string]string{noticehub.FallbackKey: "blabla"})
	s := show(t, n, noticehub.Note{Text: "Card 12 is blocked"})
	k, _ := settings.Find(noticehub.Keys, noticehub.FallbackKey)
	if s.Meaning != k.Default || s.Kind != noticehub.KindStandard {
		t.Fatalf("shown as %+v, want the fallback's default %q and its display", s, k.Default)
	}
	if recs := lines(t, out); len(recs) != 1 || recs[0].Body != "Card 12 is blocked" {
		t.Fatalf("log %+v, want one ordinary line", recs)
	}
}

func TestShowRefusesNoMeaningWithNoQuestionWhenTheFallbackIsQuestion(t *testing.T) {
	n, out := shop(map[string]string{noticehub.FallbackKey: noticehub.Question})
	_, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 is blocked"})
	if err == nil || !strings.Contains(err.Error(), noticehub.FallbackKey) {
		t.Fatalf("%v, want a refusal naming %s", err, noticehub.FallbackKey)
	}
	if out.Len() != 0 {
		t.Fatalf("logged %s", out)
	}
}

func TestShowGivesNoMeaningAndAQuestionTheQuestionFallback(t *testing.T) {
	n, _ := shop(map[string]string{noticehub.FallbackKey: noticehub.Question})
	s := show(t, n, noticehub.Note{Text: "Remove card 12?", Question: json.RawMessage(`{"id":"q1a2b3c4d5e6f7g8h9","action":"delete","system":false,"style":"yes_no","detail":"Card 12 is removed."}`)})
	if s.Meaning != noticehub.Question || s.Kind != noticehub.KindQuestion || s.Place != "center" {
		t.Fatalf("shown as %+v, want a question", s)
	}
}

func TestAMeaningMappedToNoKindFallsBackAsAnUnknownOne(t *testing.T) {
	n, out := shop(map[string]string{noticehub.ShowKey(noticehub.Success): "popup", noticehub.FallbackKey: noticehub.Info})
	s := show(t, n, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
	if s.ShownAs != noticehub.Info || s.Kind != noticehub.KindToast || s.Time != "10s" {
		t.Fatalf("shown as %+v, want info's display, the fallback's", s)
	}
	if r := lines(t, out)[0]; r.Body != "no mapping for 'success' from rule tell-when-blocked, shown as info" {
		t.Fatalf("log line %q", r.Body)
	}
	// When the fallback meaning and the default map to no kind either, the display is standard and shownAs still names the meaning, never the kind.
	n, out = shop(map[string]string{noticehub.ShowKey(noticehub.Success): "popup", noticehub.FallbackKey: noticehub.Info,
		noticehub.ShowKey(noticehub.Info): "popup", noticehub.ShowKey(noticehub.Warning): "popup"})
	s = show(t, n, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
	if s.ShownAs != noticehub.Info || s.Kind != noticehub.KindStandard {
		t.Fatalf("shown as %+v, want shownAs info with the standard display", s)
	}
	if recs := lines(t, out); len(recs) != 2 || recs[1].Body != "no mapping for 'success' from rule tell-when-blocked, shown as standard" {
		t.Fatalf("lines %+v", recs)
	}
}

func TestAToastLeavesAfterItsTime(t *testing.T) {
	n, _ := shop(nil)
	if s := show(t, n, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success}); s.Kind != noticehub.KindToast || s.Time != "10s" {
		t.Fatalf("shown as %+v, want a toast of 10s", s)
	}
	n, _ = shop(map[string]string{noticehub.TimeKey: "1.5s"})
	if s := show(t, n, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Info}); s.Time != "1.5s" {
		t.Fatalf("time %q, want notify.toast.time's 1.5s", s.Time)
	}
	if s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: noticehub.Warning}); s.Time != "" {
		t.Fatalf("a standard has time %q, want none", s.Time)
	}
}

func TestTheToastTimeTakesAQueueWaitDuration(t *testing.T) {
	k, ok := settings.Find(noticehub.Keys, noticehub.TimeKey)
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
	q := show(t, n, noticehub.Note{Text: "Remove card 12?", Meaning: noticehub.Question, Question: json.RawMessage(`{"id":"q1a2b3c4d5e6f7g8h9","action":"delete","system":false,"style":"yes_no","detail":"Card 12 is removed."}`)})
	if q.Kind != noticehub.KindQuestion || q.Place != "center" {
		t.Fatalf("question shown as %+v, want at the centre", q)
	}
	if s := show(t, n, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success}); s.Place != "bottom-right" {
		t.Fatalf("toast at %q, want bottom right", s.Place)
	}
	n, _ = shop(map[string]string{noticehub.PlaceKey(noticehub.KindToast): "top-right"})
	if s := show(t, n, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success}); s.Place != "top-right" {
		t.Fatalf("toast at %q, want notify.toast.place's top-right", s.Place)
	}
}

func TestEachMessageIsOneLogLineWithItsTrace(t *testing.T) {
	n, out := shop(nil)
	e, err := n.Show(trace.With(context.Background(), tp), sender, noticehub.Note{Text: "Card 12 is blocked", Meaning: noticehub.Error, Details: &noticehub.Details{Reason: "blocked"}})
	if err != nil {
		t.Fatal(err)
	}
	recs := lines(t, out)
	if len(recs) != 1 {
		t.Fatalf("%d lines, want one", len(recs))
	}
	r := recs[0]
	if r.SeverityText != "ERROR" || r.Body != "Card 12 is blocked" || r.Attributes[logs.TraceParentKey] != tp || r.Attributes[noticehub.SenderKey] != sender || e.TraceParent != tp {
		t.Fatalf("line %+v, event trace %q", r, e.TraceParent)
	}
	// With no trace in the context the message starts one, the same in its event and its line.
	n, out = shop(nil)
	e, err = n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Info})
	if err != nil {
		t.Fatal(err)
	}
	if !trace.Valid(e.TraceParent) || lines(t, out)[0].Attributes[logs.TraceParentKey] != e.TraceParent {
		t.Fatalf("event trace %q, line %s", e.TraceParent, out)
	}
}

func TestANoteTheContractRefusesIsShownNowhere(t *testing.T) {
	n, out := shop(nil)
	for _, note := range []noticehub.Note{
		{Meaning: noticehub.Info},
		{Text: "Card 12", Meaning: "Not A Word"},
		{Text: "Remove card 12?", Meaning: noticehub.Question},
		{Text: "Card 12", Meaning: noticehub.Info, Question: json.RawMessage(`{}`)},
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
func serving(t *testing.T) (noticehub.Notices, string, string) {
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
	if err := events.Attach(list, events.Config{Product: "shop", Thing: "main", Catalog: []string{"shop." + noticehub.ShownType}, Heartbeat: 20 * time.Millisecond}); err != nil {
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
	n := noticehub.Notices{Product: "shop", Log: logs.New(f, "shop", "1.0.0"), Events: list}
	h, err := app.Handler(serve.Site{Routes: []serve.Route{n.Route(func() string { return path })}, Features: list}, nil)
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
	sent, err := n.Show(trace.With(ctx, tp), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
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
	first, err := n.Show(ctx, sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
	if err != nil {
		t.Fatal(err)
	}
	n.Log.Info("an app's own line, no message")
	second, err := n.Show(ctx, sender, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"})
	if err != nil {
		t.Fatal(err)
	}
	list, err := noticehub.History(path, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
		t.Fatalf("history %+v, want the two messages newest first", list)
	}
	if s := shownOf(t, list[0]); s.Meaning != "blabla" || s.Kind != noticehub.KindStandard || list[0].TraceParent != tp {
		t.Fatalf("read back as %+v", s)
	}
	resp := get(t, context.Background(), url+noticehub.Path)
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
	if err := json.Unmarshal(body.Bytes(), &answer); err != nil || answer.Kind != noticehub.Kind || len(answer.Data) != 2 || answer.Data[0].ID != second.ID {
		t.Fatalf("answer %s (%v)", body.Bytes(), err)
	}
}

// The route reads its path on each request, so a path set after the route is built, as serve.Site.Logged hands it, is the file it reads.
func TestTheRouteReadsAPathSetAfterItIsBuilt(t *testing.T) {
	n, _, path := serving(t)
	sent, err := n.Show(trace.With(context.Background(), tp), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
	if err != nil {
		t.Fatal(err)
	}
	var logPath string
	h, err := app.Handler(serve.Site{Routes: []serve.Route{n.Route(func() string { return logPath })}, Features: n.Events}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	logPath = path
	resp := get(t, context.Background(), srv.URL+noticehub.Path)
	defer resp.Body.Close()
	var answer struct{ Data []events.Event }
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil || len(answer.Data) != 1 || answer.Data[0].ID != sent.ID {
		t.Fatalf("answer %+v (%v), want the one message in the log set after the route was built", answer, err)
	}
}

func TestNoLogYetIsAnEmptyHistory(t *testing.T) {
	list, err := noticehub.History(filepath.Join(t.TempDir(), "shop.log"), "shop")
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("history %v (%v), want empty", list, err)
	}
}

// A foreground server's log path is "", which is no log: the history is empty, and no file of the working folder is read as one rotated from it.
func TestNoLogPathIsAnEmptyHistory(t *testing.T) {
	dir := t.TempDir()
	f := writeLog(t, filepath.Join(dir, "..1"))
	n := noticehub.Notices{Product: "shop", Log: logs.New(f, "shop", "1.0.0")}
	if _, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Info}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	list, err := noticehub.History("", "shop")
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("history %v (%v), want empty", list, err)
	}
}

func TestAFallbackANewWordMapsIsTakenAndABadOneIsSaid(t *testing.T) {
	k, _ := settings.Find(noticehub.Keys, noticehub.FallbackKey)
	if k.Check(k, "harvest") != nil || k.Check(k, "Not A Word") == nil {
		t.Fatal("the fallback takes a lowercase word, and only one")
	}
	n, out := shop(map[string]string{noticehub.FallbackKey: "harvest", noticehub.ShowKey("harvest"): noticehub.KindToast})
	if s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"}); s.Kind != noticehub.KindToast {
		t.Fatalf("shown as %+v, want harvest's toast", s)
	}
	r := lines(t, out)[0]
	if r.Body != "no mapping for 'blabla' from rule tell-when-blocked, shown as harvest" || r.Attributes[noticehub.TextKey] != "Card 12 is blocked" {
		t.Fatalf("line %q %v, want the note's text in %s", r.Body, r.Attributes, noticehub.TextKey)
	}
	// A fallback no notify.as.<word>.show maps is said on a line of its own, and warning's display is taken.
	n, out = shop(map[string]string{noticehub.FallbackKey: "harvest"})
	if s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"}); s.Kind != noticehub.KindStandard {
		t.Fatalf("shown as %+v, want warning's standard", s)
	}
	recs := lines(t, out)
	if len(recs) != 2 || recs[0].SeverityText != "WARN" || recs[0].Body != "notify.as.fallback is 'harvest', which no notify.as.<word>.show maps; shown as warning" ||
		recs[1].Body != "no mapping for 'blabla' from rule tell-when-blocked, shown as warning" {
		t.Fatalf("lines %+v", recs)
	}
	// With the fallback unset and warning's own mapping to no kind, the line names notify.as.warning.show and says standard, what it is shown as.
	n, out = shop(map[string]string{noticehub.ShowKey(noticehub.Warning): "popup"})
	if s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"}); s.Kind != noticehub.KindStandard {
		t.Fatalf("shown as %+v, want standard", s)
	}
	recs = lines(t, out)
	if len(recs) != 2 || recs[0].Body != "notify.as.warning.show is 'popup', which is no display kind; shown as standard" ||
		recs[1].Body != "no mapping for 'blabla' from rule tell-when-blocked, shown as standard" {
		t.Fatalf("lines %+v", recs)
	}
}

func TestAFallbackNoShowKeyMapsIsRefusedAndTheLastGoodKept(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop", "config.yaml")
	for text, want := range map[string]string{
		"notify.as.fallback: info\n":                                   "",
		"notify.as.fallback: harvest\nnotify.as.harvest.show: toast\n": "",
		"notify.as.fallback: harvest\n":                                "line 1: notify.as.fallback is \"harvest\", which is not one of question, success, info, warning, error",
		"notify.as.fallback: harvest\nnotify.as.harvest.show: popup\n": "line 1: notify.as.fallback",
		"notify.as.info.show: popup\n":                                 "line 1: notify.as.info.show: \"popup\" is not one of",
	} {
		err := noticehub.Check(path, []byte(text))
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
	door := settings.Door{Path: func() string { return path }, Check: noticehub.Check}
	if err := door.Set(noticehub.Keys, noticehub.FallbackKey, noticehub.Info); err != nil {
		t.Fatal(err)
	}
	if err := door.Set(noticehub.Keys, noticehub.FallbackKey, "harvest"); err == nil {
		t.Fatal("a fallback no notify.as.<word>.show maps was taken")
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "notify.as.fallback: info") {
		t.Fatalf("config %q (%v), want the last good fallback, info", b, err)
	}
}

// Check refuses a fallback no notify.as.<word>.show maps as a Problem at its line, refused out_of_range, so a caller reads its reason and place; its text is the same.
func TestCheckRefusesAnUnmappedFallbackAsAProblemAtItsLine(t *testing.T) {
	err := noticehub.Check("config.yaml", []byte("notify.as.info.show: toast\nnotify.as.fallback: harvest\n"))
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != "out_of_range" || len(p.At) != 1 || p.At[0].Line != 2 {
		t.Fatalf("want refused out_of_range at line 2, got %#v (%v)", p, err)
	}
	if want := `config.yaml: line 2: notify.as.fallback is "harvest", which is not one of question, success, info, warning, error and which no notify.as.harvest.show maps to one of question, toast, standard`; err.Error() != want {
		t.Fatalf("text %q, want %q", err, want)
	}
}

func TestCheckAndTheFallbackAgreeOnWhichWordMapsToAKind(t *testing.T) {
	fallback, _ := settings.Find(noticehub.Keys, noticehub.FallbackKey)
	// Each config: Check's verdict on the file, and the fallback Show takes from the same settings; a word Check takes is the fallback, read as takes, with no line saying it maps to no kind.
	for _, c := range []struct {
		set   map[string]string
		takes string
		ok    bool
	}{
		{map[string]string{noticehub.FallbackKey: noticehub.Question}, noticehub.Question, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Success}, noticehub.Success, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Info}, noticehub.Info, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Warning}, noticehub.Warning, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Error}, noticehub.Error, true},
		{map[string]string{noticehub.FallbackKey: "harvest", noticehub.ShowKey("harvest"): noticehub.KindToast}, "harvest", true},
		{map[string]string{noticehub.FallbackKey: "harvest"}, "harvest", false},
		{map[string]string{noticehub.FallbackKey: noticehub.MeaningUndo}, noticehub.Warning, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Question, noticehub.ShowKey(noticehub.Question): "~"}, noticehub.Question, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Question, noticehub.ShowKey(noticehub.Question): `""`}, noticehub.Question, true},
		{map[string]string{noticehub.FallbackKey: noticehub.Question, noticehub.ShowKey(noticehub.Question): "null"}, noticehub.Question, true},
		{map[string]string{noticehub.FallbackKey: "harvest", noticehub.ShowKey("harvest"): "~"}, "harvest", false},
		{map[string]string{noticehub.FallbackKey: "harvest", noticehub.ShowKey("harvest"): `""`}, "harvest", false},
		{map[string]string{noticehub.FallbackKey: "~"}, fallback.Default, true},
	} {
		// The file as written, and the settings an app reads from it, where a null or empty value is unset.
		var text strings.Builder
		loaded := map[string]string{}
		for _, k := range []string{noticehub.FallbackKey, noticehub.ShowKey(noticehub.Question), noticehub.ShowKey("harvest")} {
			if v, ok := c.set[k]; ok {
				fmt.Fprintf(&text, "%s: %s\n", k, v)
				if v != "~" && v != "null" && v != `""` {
					loaded[k] = v
				}
			}
		}
		err := noticehub.Check("config.yaml", []byte(text.String()))
		n, out := shop(loaded)
		s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"})
		taken := s.ShownAs == c.takes && len(lines(t, out)) == 1
		if (err == nil) != c.ok || taken != c.ok {
			t.Errorf("%q: Check %v, fallback shown as %+v, want both to say %v", text.String(), err, s, c.ok)
		}
	}
}

func TestTheUndoAfterArrangeTakesItsKindsPlaceAndTheToastTime(t *testing.T) {
	for _, name := range []string{noticehub.UndoKindKey, noticehub.UndoPlaceKey, noticehub.UndoTimeKey} {
		if _, ok := settings.Find(noticehub.Keys, name); !ok {
			t.Fatalf("no key %s", name)
		}
	}
	for _, c := range []struct {
		set               map[string]string
		kind, place, time string
	}{
		{nil, noticehub.KindToast, "bottom-right", "10s"},
		{map[string]string{noticehub.PlaceKey(noticehub.KindToast): "top-right", noticehub.TimeKey: "5s"}, noticehub.KindToast, "top-right", "5s"},
		{map[string]string{noticehub.UndoPlaceKey: "top-center", noticehub.UndoTimeKey: "15s"}, noticehub.KindToast, "top-center", "15s"},
		{map[string]string{noticehub.UndoKindKey: noticehub.KindStandard}, noticehub.KindStandard, "bottom-right", ""},
		{map[string]string{noticehub.UndoKindKey: noticehub.KindQuestion, noticehub.UndoTimeKey: "15s"}, noticehub.KindQuestion, "center", ""},
		{map[string]string{noticehub.UndoPlaceKey: "nowhere", noticehub.UndoTimeKey: "500ms"}, noticehub.KindToast, "bottom-right", "10s"},
	} {
		n, _ := shop(c.set)
		if kind, place, time := n.Undo(); kind != c.kind || place != c.place || time != c.time {
			t.Errorf("%v: %s %s %s, want %s %s %s", c.set, kind, place, time, c.kind, c.place, c.time)
		}
	}
}

// eventShape is an event without what differs from one message to the next, its id and time.
func eventShape(e events.Event) events.Event {
	e.ID, e.Time = "", time.Time{}
	return e
}

// With live events off, or no feature list, a message's event is built as the live one is, so the history keeps one shape.
func TestAMessageWithLiveEventsOffIsTheEventALiveOneIs(t *testing.T) {
	n, _, _ := serving(t)
	ctx := trace.With(context.Background(), tp)
	note := noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success}
	live, err := n.Show(ctx, sender, note)
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Events.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	off, err := n.Show(ctx, sender, note)
	if err != nil {
		t.Fatal(err)
	}
	shownOf(t, off)
	if !reflect.DeepEqual(eventShape(off), eventShape(live)) || off.ID == live.ID {
		t.Fatalf("off %+v\nlive %+v", off, live)
	}
	n.Events = nil
	none, err := n.Show(ctx, sender, note)
	if err != nil {
		t.Fatal(err)
	}
	shownOf(t, none)
	want := eventShape(live)
	want.Source = "/shop/shop"
	if !reflect.DeepEqual(eventShape(none), want) {
		t.Fatalf("no list %+v\nlive %+v", none, live)
	}
}

// writeLog is a logger of the shop writing to the file at path.
func writeLog(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// The history reads the files rotated from the log, oldest first, and keeps a message read twice once, as a rotation while it reads can give.
func TestTheHistoryReadsTheRotatedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.log")
	n := noticehub.Notices{Product: "shop"}
	var shown []events.Event
	for i, p := range []string{path + ".2", path + ".1", path} {
		f := writeLog(t, p)
		n.Log = logs.New(f, "shop", "1.0.0")
		e, err := n.Show(context.Background(), sender, noticehub.Note{Text: fmt.Sprintf("Card %d moved", i), Meaning: noticehub.Info})
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, e)
	}
	// The newest file holds the message of .1 again, as a rename between listing and reading gives.
	again, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(again); err != nil {
		t.Fatal(err)
	}
	f.Close()
	list, err := noticehub.History(path, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].ID != shown[2].ID || list[1].ID != shown[1].ID || list[2].ID != shown[0].ID {
		t.Fatalf("history %+v, want the three messages newest first, once each", list)
	}
}

// A message whose text quotes a secret is kept without it, and History still reads it back as the event answered.
func TestTheHistoryReadsAMessageAfterRedaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.log")
	n := noticehub.Notices{Product: "shop", Log: logs.New(writeLog(t, path), "shop", "1.0.0")}
	e, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 failed: Authorization: Bearer tok-invented-notice-0070", Meaning: noticehub.Error,
		Details: &noticehub.Details{Detail: "https://ann:pw-invented-0071@shop.example/cards/12"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"tok-invented-notice-0070", "pw-invented-0071"} {
		if bytes.Contains(b, []byte(secret)) || bytes.Contains(e.Data, []byte(secret)) {
			t.Fatalf("%s kept: %s", secret, b)
		}
	}
	list, err := noticehub.History(path, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != e.ID || string(list[0].Data) != string(e.Data) {
		t.Fatalf("history %+v, want %+v", list, e)
	}
	if s := shownOf(t, list[0]); s.Details == nil || s.Details.Detail != "https://shop.example/cards/12" {
		t.Fatalf("read back as %+v", s)
	}
}

// A log line over the most History holds is skipped, said in one warning, and the messages before and after it are still answered:
// through Route, warned on n.Log, and through RouteLogged, warned on the logger its log func hands over, with no n.Log, as a documented app wires it (serve.Site.Logged).
func TestTheHistorySkipsALineOverTheCap(t *testing.T) {
	for name, route := range map[string]func(n noticehub.Notices, path string, log *slog.Logger) serve.Route{
		"Route on n.Log": func(n noticehub.Notices, path string, log *slog.Logger) serve.Route {
			n.Log = log
			return n.Route(func() string { return path })
		},
		"RouteLogged with no n.Log": func(n noticehub.Notices, path string, log *slog.Logger) serve.Route {
			n.Log = nil
			return n.RouteLogged(func() string { return path }, func() *slog.Logger { return log })
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "shop.log")
			f := writeLog(t, path)
			log := logs.New(f, "shop", "1.0.0")
			n := noticehub.Notices{Product: "shop", Log: log}
			first, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Info})
			if err != nil {
				t.Fatal(err)
			}
			long := `{"attributes":{"notice":{"text":"` + strings.Repeat("<", 5*1024*1024) + `"}}}` + "\n"
			if _, err := f.WriteString(long); err != nil {
				t.Fatal(err)
			}
			second, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 is blocked", Meaning: noticehub.Info})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			route(n, path, log).Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, noticehub.Path, nil))
			var answer struct{ Data []events.Event }
			if err := json.Unmarshal(w.Body.Bytes(), &answer); err != nil || w.Code != http.StatusOK {
				t.Fatalf("answer %d (%v)", w.Code, err)
			}
			if list := answer.Data; len(list) != 2 || list[0].ID != second.ID || list[1].ID != first.ID {
				t.Fatalf("history %+v, want the two messages newest first", list)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var warned []string
			for _, line := range strings.Split(string(b), "\n") {
				if strings.Contains(line, "skipped 1 log lines over") && strings.Contains(line, `"severityText":"WARN"`) {
					warned = append(warned, line)
				}
			}
			if len(warned) != 1 {
				t.Fatalf("warned %q, want one warning", warned)
			}
		})
	}
}

// A long line that ends the log with no newline after it is skipped too, and the messages before it are kept.
func TestTheHistorySkipsALongLastLineWithNoNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shop.log")
	f := writeLog(t, path)
	n := noticehub.Notices{Product: "shop", Log: logs.New(f, "shop", "1.0.0")}
	var shown []events.Event
	for _, text := range []string{"Card 12 moved", "Card 12 is blocked"} {
		e, err := n.Show(context.Background(), sender, noticehub.Note{Text: text, Meaning: noticehub.Info})
		if err != nil {
			t.Fatal(err)
		}
		shown = append(shown, e)
	}
	if _, err := f.WriteString(`{"attributes":{"notice":{"text":"` + strings.Repeat("<", 5*1024*1024) + `"}}}`); err != nil {
		t.Fatal(err)
	}
	list, err := noticehub.History(path, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != shown[1].ID || list[1].ID != shown[0].ID {
		t.Fatalf("history %+v, want the two messages before the long line, newest first", list)
	}
}

// A message's line of exactly the most History holds, 4 MiB without its newline, is read back; one byte more and it is skipped.
func TestTheHistoryKeepsALineOfExactlyTheCap(t *testing.T) {
	const most = 4 * 1024 * 1024
	for _, extra := range []int{0, 1} {
		t.Run(fmt.Sprintf("cap+%d", extra), func(t *testing.T) {
			var out bytes.Buffer
			e, err := noticehub.Notices{Product: "shop", Log: logs.New(&out, "shop", "1.0.0")}.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Info})
			if err != nil {
				t.Fatal(err)
			}
			line := bytes.TrimSuffix(out.Bytes(), []byte("\n"))
			if bytes.Count(line, []byte("\n")) != 0 || line[0] != '{' {
				t.Fatalf("logged %q, want one JSON line", line)
			}
			// A padding attribute History does not read, put before the line's own fields (line[1:] drops its opening brace), makes the line the size wanted.
			head := `{"pad":"`
			pad := most + extra - (len(line) - 1) - len(head) - len(`",`)
			padded := head + strings.Repeat("a", pad) + `",` + string(line[1:]) + "\n"
			if len(padded) != most+extra+1 {
				t.Fatalf("line is %d bytes, want %d", len(padded)-1, most+extra)
			}
			path := filepath.Join(t.TempDir(), "shop.log")
			if err := os.WriteFile(path, []byte(padded), 0o600); err != nil {
				t.Fatal(err)
			}
			list, err := noticehub.History(path, "shop")
			if err != nil {
				t.Fatal(err)
			}
			if extra == 0 && (len(list) != 1 || list[0].ID != e.ID) {
				t.Fatalf("history %+v, want the message on a line of exactly the cap", list)
			}
			if extra == 1 && len(list) != 0 {
				t.Fatalf("history %+v, want the line over the cap skipped", list)
			}
		})
	}
}

// A log the route cannot read is answered without the log's absolute path.
func TestTheRoutesFailureNamesNoAbsolutePath(t *testing.T) {
	n, _, _ := serving(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "shop.log")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	h, err := app.Handler(serve.Site{Routes: []serve.Route{n.Route(func() string { return path })}, Features: n.Events}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+noticehub.Path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body bytes.Buffer
	if _, err := body.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusInternalServerError || bytes.Contains(body.Bytes(), []byte(dir)) || !bytes.Contains(body.Bytes(), []byte("shop.log")) {
		t.Fatalf("answer %d %s, want 500 naming shop.log and not %s", resp.StatusCode, body.Bytes(), dir)
	}
}

func TestAnUndoTakesTheUndoDisplayAndNeverFallsBack(t *testing.T) {
	for _, c := range []struct {
		set               map[string]string
		kind, place, time string
	}{
		{nil, noticehub.KindToast, "bottom-right", "10s"},
		{map[string]string{noticehub.PlaceKey(noticehub.KindToast): "top-right", noticehub.TimeKey: "5s"}, noticehub.KindToast, "top-right", "5s"},
		{map[string]string{noticehub.UndoKindKey: noticehub.KindStandard}, noticehub.KindStandard, "bottom-right", ""},
		// notify.as.undo.show is not read for an undo
		{map[string]string{noticehub.ShowKey(noticehub.MeaningUndo): noticehub.KindQuestion, noticehub.UndoPlaceKey: "top-center"}, noticehub.KindToast, "top-center", "10s"},
	} {
		n, out := shop(c.set)
		e, err := n.ShowUndo(trace.With(context.Background(), tp), sender, "Tidied 4 boxes")
		if err != nil {
			t.Fatal(err)
		}
		s := shownOf(t, e)
		if s.Text != "Tidied 4 boxes" || s.Meaning != noticehub.MeaningUndo || s.Kind != c.kind || s.Place != c.place || s.Time != c.time {
			t.Errorf("%v: shown as %+v, want %s %s %s", c.set, s, c.kind, c.place, c.time)
		}
		recs := lines(t, out)
		if len(recs) != 1 || recs[0].SeverityText != "INFO" || recs[0].Body != "Tidied 4 boxes" || recs[0].Attributes[logs.TraceParentKey] != tp {
			t.Errorf("%v: log %+v, want one info line, no fallback", c.set, recs)
		}
	}
}

func TestAnUndoIsTheContractsUndoSample(t *testing.T) {
	// The data of contracts testdata/good/mankit/v5/notice.shown/an-undo-toast.json, which contracts does not embed.
	want := `{"text":"Arranged 6 boxes","meaning":"undo","kind":"toast","place":"top-center","time":"15s"}`
	n, _ := shop(map[string]string{noticehub.UndoPlaceKey: "top-center", noticehub.UndoTimeKey: "15s"})
	e, err := n.ShowUndo(context.Background(), sender, "Arranged 6 boxes")
	if err != nil {
		t.Fatal(err)
	}
	shownOf(t, e)
	if string(e.Data) != want {
		t.Fatalf("data %s, want %s", e.Data, want)
	}
}

func TestAnUndoWithNoTextIsShownNowhere(t *testing.T) {
	n, out := shop(nil)
	if _, err := n.ShowUndo(context.Background(), sender, ""); err == nil {
		t.Fatal("an undo with no text taken")
	}
	if out.Len() != 0 {
		t.Fatalf("logged %s", out)
	}
}

// A message the server shows itself whose log line, '<' escaped as six bytes, would be over the bell's line cap is refused as a page's is, so it is never logged unread (ADR-N3).
func TestAShowOrUndoWhoseLogLineWouldBeTooLongIsRefusedTooLarge(t *testing.T) {
	text := strings.Repeat("<", 700_000)
	for name, send := range map[string]func(n noticehub.Notices) error{
		"Show": func(n noticehub.Notices) error {
			_, err := n.Show(context.Background(), sender, noticehub.Note{Text: text, Meaning: noticehub.Info})
			return err
		},
		"ShowUndo": func(n noticehub.Notices) error {
			_, err := n.ShowUndo(context.Background(), sender, text)
			return err
		},
	} {
		n, out := shop(nil)
		var p *problem.Problem
		if err := send(n); !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != serve.ReasonTooLarge {
			t.Fatalf("%s: %v, want refused too_large", name, err)
		}
		if out.Len() != 0 {
			t.Fatalf("%s: a refused message was logged: %d bytes", name, out.Len())
		}
	}
}

func TestAnUndoFallbackIsReadAsWarning(t *testing.T) {
	const why = "; notify.as.fallback is 'undo', which is the offer to undo and never a fallback"
	k, _ := settings.Find(noticehub.Keys, noticehub.FallbackKey)
	if err := k.Check(k, noticehub.MeaningUndo); err != nil {
		t.Fatalf("notify.as.fallback: undo refused: %v", err)
	}
	if err := noticehub.Check("config.yaml", []byte("notify.as.fallback: undo\nnotify.as.undo.show: toast\n")); err != nil {
		t.Fatalf("a config.yaml with notify.as.fallback: undo refused: %v", err)
	}
	// warning's display, never the Undo's: notify.as.undo.show and notify.arrange.undo.* do not reach an unmapped note.
	set := map[string]string{noticehub.FallbackKey: noticehub.MeaningUndo, noticehub.ShowKey(noticehub.Warning): noticehub.KindStandard,
		noticehub.ShowKey(noticehub.MeaningUndo): noticehub.KindToast, noticehub.UndoPlaceKey: "top-center"}
	n, out := shop(set)
	for _, text := range []string{"Card 12 is blocked", "Card 14 is blocked"} {
		s := show(t, n, noticehub.Note{Text: text, Meaning: "blabla"})
		if s.Meaning != "blabla" || s.ShownAs != noticehub.Warning || s.Kind != noticehub.KindStandard || s.Place != "bottom-right" {
			t.Errorf("%s: shown as %+v, want blabla shown as warning", text, s)
		}
	}
	// A note with no meaning takes warning as its own, with no shownAs.
	if s := show(t, n, noticehub.Note{Text: "Card 16 is blocked"}); s.Meaning != noticehub.Warning || s.ShownAs != "" {
		t.Fatalf("no meaning: shown as %+v, want warning as its own", s)
	}
	// Each note is one line under its trace, at warn, that carries the why, with no state between notes.
	recs := lines(t, out)
	unmapped := "no mapping for 'blabla' from rule tell-when-blocked, shown as warning" + why
	want := []string{unmapped, unmapped, "Card 16 is blocked" + why}
	if len(recs) != len(want) {
		t.Fatalf("log %+v, want %d lines", recs, len(want))
	}
	for i, r := range recs {
		if r.Body != want[i] || r.SeverityText != "WARN" || r.Attributes[logs.TraceParentKey] != tp {
			t.Errorf("line %d %s %q (trace %v), want WARN %q under %s", i, r.SeverityText, r.Body, r.Attributes[logs.TraceParentKey], want[i], tp)
		}
	}
	// With warning mapped to no kind as well, the one line says both whys.
	set[noticehub.ShowKey(noticehub.Warning)] = "popup"
	n, out = shop(set)
	if s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "blabla"}); s.ShownAs != noticehub.Warning || s.Kind != noticehub.KindStandard {
		t.Fatalf("shown as %+v, want shownAs warning with the standard display", s)
	}
	both := "no mapping for 'blabla' from rule tell-when-blocked, shown as standard" + why + "; notify.as.warning.show is 'popup', which is no display kind"
	if recs := lines(t, out); len(recs) != 1 || recs[0].Body != both || recs[0].SeverityText != "WARN" {
		t.Fatalf("log %+v, want one WARN line %q", recs, both)
	}
}

func TestAnUnmappedWordNamesTheMeaningShown(t *testing.T) {
	n, out := shop(map[string]string{noticehub.FallbackKey: noticehub.Info})
	details := &noticehub.Details{Type: "blocked", Detail: "Card 12 waits on card 9"}
	s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: "reminder", Details: details})
	if s.ShownAs != noticehub.Info || s.Meaning != "reminder" || s.Kind != noticehub.KindToast || !reflect.DeepEqual(s.Details, details) {
		t.Fatalf("shown as %+v, want reminder kept with its details, shown as info", s)
	}
	if r := lines(t, out)[0]; r.Body != "no mapping for 'reminder' from rule tell-when-blocked, shown as info" {
		t.Fatalf("log line %q", r.Body)
	}
	// A mapped meaning and a note with no meaning do not fall back, so they carry no shownAs.
	for _, meaning := range []string{noticehub.Warning, ""} {
		if s := show(t, n, noticehub.Note{Text: "Card 12 is blocked", Meaning: meaning}); s.ShownAs != "" {
			t.Errorf("%q: shown as %+v, want no shownAs", meaning, s)
		}
	}
}

func TestAnUnmappedWordIsTheContractsShownAsSample(t *testing.T) {
	// The data of contracts testdata/good/mankit/v5/notice.shown/an-unmapped-word-names-the-meaning-shown.json, which contracts does not embed.
	want := `{"text":"Card Login page is blocked","meaning":"reminder","shownAs":"warning","kind":"standard","place":"bottom-right"}`
	n, _ := shop(nil)
	e, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card Login page is blocked", Meaning: "reminder"})
	if err != nil {
		t.Fatal(err)
	}
	shownOf(t, e)
	if string(e.Data) != want {
		t.Fatalf("data %s, want %s", e.Data, want)
	}
}

func TestAMeaningInTheTextIsRefused(t *testing.T) {
	set := map[string]string{noticehub.ShowKey("blocked"): noticehub.KindToast}
	for _, c := range []struct {
		name, text, meaning, refused string // refused is the bracket the refusal names, "" when the note passes
		where                        string // what the refusal says starts with it, when the row checks it
		undo                         bool
		set                          map[string]string // the settings, set when nil
	}{
		{name: "a meaning", text: "[warning] Card is blocked", meaning: noticehub.Warning, refused: "[warning]"},
		{name: "another meaning, after a space, in capitals", text: " [Error] Card is blocked", meaning: noticehub.Info, refused: "[Error]"},
		{name: "undo", text: "[undo] Tidied 4 boxes", undo: true, refused: "[undo]"},
		{name: "question", text: "[question] Card is blocked", meaning: noticehub.Info, refused: "[question]"},
		{name: "a word the settings map", text: "[blocked] Card 12", meaning: "blocked", refused: "[blocked]"},
		{name: "brackets later in the text", text: "Card [x] moved", meaning: noticehub.Info},
		{name: "a bracket that is no known meaning", text: "[draft-7] Card moved", meaning: noticehub.Info},
		{name: "a word no setting maps", text: "[later] Card moved", meaning: noticehub.Info},
		{name: "the note's own meaning, unmapped", text: "[deploy] x", meaning: "deploy", refused: "[deploy]"},
		{name: "only the bracket", text: "[warning]", meaning: noticehub.Info, refused: "[warning]"},
		{name: "spaces in the bracket", text: "[ warning ] x", meaning: noticehub.Info, refused: "[ warning ]"},
		{name: "after a zero width space", text: "\u200b[warning] x", meaning: noticehub.Info, refused: "[warning]"},
		{name: "the fallback in effect, the setting's word when nothing maps it", text: "[deploy] x", meaning: noticehub.Info, set: map[string]string{noticehub.ShowKey(noticehub.Warning): "nowhere", noticehub.FallbackKey: "deploy"}, refused: "[deploy]"},
		{name: "a display kind is no meaning", text: "[standard] x", meaning: noticehub.Info},
		{name: "an empty bracket", text: "[]", meaning: noticehub.Info},
		{name: "an unclosed bracket", text: "[warning x", meaning: noticehub.Info},
		{name: "full-width brackets", text: "［warning］ Card is blocked", meaning: noticehub.Info, refused: "［warning］"},
		{name: "a full-width bracket closed by an ASCII one", text: "［warning] x", meaning: noticehub.Info, refused: "［warning]"},
		{name: "a format character in the word", text: "[war\u200bning] x", meaning: noticehub.Info, refused: `[war\u200bning]`}, // %q writes a format character escaped
		{name: "a bidi mark before the word", text: "[\u200ewarning] x", meaning: noticehub.Info, refused: `[\u200ewarning]`},
		{name: "a later line", text: "Card 12 moved\n[warning] it is blocked", meaning: noticehub.Info, refused: "[warning]", where: "a line of a notice's text"},
		{name: "the first line after a line break", text: "\n[warning] Card 12 is blocked", meaning: noticehub.Info, refused: "[warning]", where: "a notice's text"},
		{name: "a later line after CRLF and a space", text: "Card 12 moved\r\n [error] x", meaning: noticehub.Info, refused: "[error]"},
		{name: "a line after a line separator", text: "Card 12 moved\u2028[warning] x", meaning: noticehub.Info, refused: "[warning]"},
		{name: "brackets later in a later line", text: "Card 12 moved\nit is [warning] x", meaning: noticehub.Info},
	} {
		if c.set == nil {
			c.set = set
		}
		n, out := shop(c.set)
		var err error
		if c.undo {
			_, err = n.ShowUndo(context.Background(), sender, c.text)
		} else {
			_, err = n.Show(context.Background(), sender, noticehub.Note{Text: c.text, Meaning: c.meaning})
		}
		if c.refused == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
			continue
		}
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != "out_of_range" || !strings.Contains(p.Detail, `starts with "`+c.refused+`"`) {
			t.Errorf("%s: %v, want refused out_of_range naming %s", c.name, err, c.refused)
		}
		if c.where != "" && p != nil && !strings.HasPrefix(p.Detail, c.where+" starts with") {
			t.Errorf("%s: %q, want it to name %s", c.name, p.Detail, c.where)
		}
		if out.Len() != 0 {
			t.Errorf("%s: logged %s", c.name, out)
		}
	}
}

func TestAQuestionWithNoQuestionShowsStandard(t *testing.T) {
	const why = "; shown as standard: the question kind needs a question"
	const undoWhy = "; notify.as.fallback is 'undo', which is the offer to undo and never a fallback"
	for _, c := range []struct {
		name, given, meaning, shownAs, body string
		set                                 map[string]string
	}{
		{"fallback", "reminder", "reminder", noticehub.Question, "no mapping for 'reminder' from rule tell-when-blocked, shown as question" + why,
			map[string]string{noticehub.FallbackKey: noticehub.Question}},
		{"per word", "deploy", "deploy", "", "Version 2 is out" + why,
			map[string]string{noticehub.ShowKey("deploy"): noticehub.KindQuestion}},
		{"undo", noticehub.MeaningUndo, noticehub.MeaningUndo, "", "Version 2 is out" + why,
			map[string]string{noticehub.UndoKindKey: noticehub.KindQuestion}},
		// No meaning under fallback undo takes warning, read from undo, which shows as question: the one line carries both whys.
		{"undo fallback", "", noticehub.Warning, "", "Version 2 is out" + undoWhy + why,
			map[string]string{noticehub.FallbackKey: noticehub.MeaningUndo, noticehub.ShowKey(noticehub.Warning): noticehub.KindQuestion}},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, out := shop(c.set)
			e, err := n.Show(trace.With(context.Background(), tp), sender, noticehub.Note{Text: "Version 2 is out", Meaning: c.given})
			if err != nil {
				t.Fatal(err)
			}
			s := shownOf(t, e)
			if s.Meaning != c.meaning || s.ShownAs != c.shownAs || s.Kind != noticehub.KindStandard || s.Place != "bottom-right" {
				t.Fatalf("shown as %+v, want %s standard with shownAs %q", s, c.meaning, c.shownAs)
			}
			var data map[string]any
			if err := json.Unmarshal(e.Data, &data); err != nil {
				t.Fatal(err)
			}
			if _, ok := data["question"]; ok {
				t.Fatalf("data %s carries a question", e.Data)
			}
			if _, ok := data["shownAs"]; ok != (c.shownAs != "") {
				t.Fatalf("data %s, want shownAs %q", e.Data, c.shownAs)
			}
			if recs := lines(t, out); len(recs) != 1 || recs[0].Body != c.body || recs[0].SeverityText != "WARN" {
				t.Fatalf("log %+v, want one WARN line %q", recs, c.body)
			}
		})
	}
}
