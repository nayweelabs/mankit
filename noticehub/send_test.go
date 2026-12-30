package noticehub_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/noticehub"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/trace"
)

// answer is POST Path's answer, as the page reads it.
type answer struct {
	Kind   string
	Data   json.RawMessage
	Errors []struct{ Type, Reason, Detail string }
}

// sending is a shop whose settings in effect are read from config, its file, and the environment, serving Send behind serve's guard and logging to the buffer it answers.
func sending(t *testing.T, config string) (string, *bytes.Buffer) {
	t.Helper()
	return sendingThrough(t, config, func(n noticehub.Notices, out *bytes.Buffer) serve.Route {
		n.Log = logs.New(out, "shop", "1.0.0")
		return n.Send(nil)
	})
}

// sendingThrough is sending with the route route builds from the shop's module, whose Log is unset, and the buffer its log should write to.
func sendingThrough(t *testing.T, config string, route func(n noticehub.Notices, out *bytes.Buffer) serve.Route) (string, *bytes.Buffer) {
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
	path := filepath.Join(t.TempDir(), "shop", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err := settings.LoadFor("shop", path, noticehub.Keys)
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]string{}
	for _, r := range rows {
		set[r.Key] = r.Value
	}
	list := features.New([]features.Feature{events.Feature}, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }, On: func() ([]string, error) { return nil, nil }})
	if err := events.Attach(list, events.Config{Product: "shop", Thing: "main", Catalog: []string{"shop." + noticehub.ShownType, "shop." + noticehub.AskedType}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	n := noticehub.Notices{Product: "shop", Settings: func(key string) string { return set[key] }, Events: list}
	h, err := app.Handler(serve.Site{Routes: []serve.Route{route(n, &out)}, Features: list}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + noticehub.Path, &out
}

// post sends body as the page does, under the trace tp, and answers the status and the answer.
func post(t *testing.T, url, body string) (int, answer) {
	t.Helper()
	return postUnder(t, url, body, tp)
}

// postUnder is post with the traceparent header traceparent, none when it is empty.
func postUnder(t *testing.T, url, body, traceparent string) (int, answer) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if traceparent != "" {
		req.Header.Set("traceparent", traceparent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var a answer
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, a
}

// told is the event an answer carries, checked against schema, and its data.
func told[T any](t *testing.T, a answer, schema string) (events.Event, T) {
	t.Helper()
	if err := contracts.Validate(schema, a.Data); err != nil {
		t.Fatalf("%v\n%s", err, a.Data)
	}
	var e events.Event
	var data T
	if err := json.Unmarshal(a.Data, &e); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(e.Data, &data); err != nil {
		t.Fatal(err)
	}
	return e, data
}

func TestAPagesNoticeIsMappedLoggedAndToldAsNoticeShown(t *testing.T) {
	t.Setenv(settings.Variable("shop", noticehub.ShowKey(noticehub.Info)), noticehub.KindToast)
	url, out := sending(t, "notify.as.success.show: standard\nnotify.as.info.show: standard\n")
	for i, c := range []struct{ meaning, kind string }{
		{noticehub.Success, noticehub.KindStandard}, // the file
		{noticehub.Info, noticehub.KindToast},       // the environment, over the file
		{noticehub.Error, noticehub.KindStandard},   // the default
	} {
		status, a := post(t, url, `{"text": "Card 12 moved", "meaning": "`+c.meaning+`", "details": {"type": "refused"}}`)
		if status != http.StatusOK || a.Kind != noticehub.ShownKind {
			t.Fatalf("%s: %d %+v", c.meaning, status, a)
		}
		e, s := told[noticehub.Shown](t, a, "mankit/v5/notice.shown.schema.json")
		if e.Type != "shop."+noticehub.ShownType || e.TraceParent != tp || s.Kind != c.kind || s.Meaning != c.meaning || s.Details == nil {
			t.Fatalf("%s: told %+v %+v, want %s", c.meaning, e, s, c.kind)
		}
		recs := lines(t, out)
		if len(recs) != i+1 {
			t.Fatalf("%d lines, want one per message", len(recs))
		}
		if r := recs[i]; r.Body != "Card 12 moved" || r.Attributes[noticehub.SenderKey] != noticehub.SenderPage || r.Attributes[logs.TraceParentKey] != tp || r.Attributes[noticehub.NoticeKey] == nil {
			t.Fatalf("line %+v", r)
		}
	}
}

func TestAPageQuestionIsToldAsNoticeAsked(t *testing.T) {
	url, out := sending(t, "notify.question.place: top-center\n")
	status, a := post(t, url, `{"text": "Leave with unsaved changes?", "meaning": "question", "choices": [{"value": "save", "label": "Save"}, {"value": "discard", "label": "Discard"}]}`)
	if status != http.StatusOK || a.Kind != noticehub.AskedKind {
		t.Fatalf("%d %+v", status, a)
	}
	e, q := told[noticehub.Asked](t, a, "mankit/v5/notice.asked.schema.json")
	if e.Type != "shop."+noticehub.AskedType || e.TraceParent != tp || q.Kind != noticehub.KindQuestion || q.Place != "top-center" || len(q.Choices) != 2 || q.Choices[1].Value != "discard" {
		t.Fatalf("told %+v %+v", e, q)
	}
	recs := lines(t, out)
	if len(recs) != 1 || recs[0].Body != "Leave with unsaved changes?" || recs[0].Attributes[noticehub.SenderKey] != noticehub.SenderPage || recs[0].Attributes[logs.TraceParentKey] != tp {
		t.Fatalf("lines %+v", recs)
	}
}

func TestABadBodyIsRefusedWithItsCode(t *testing.T) {
	url, out := sending(t, "")
	for body, reason := range map[string]string{
		`{"text": "Leave?", "meaning": "question"}`:                     "out_of_range",
		`{"text": "Leave?", "meaning": "question", "choices": []}`:      "out_of_range",
		`{"text": "", "meaning": "info"}`:                               "out_of_range",
		`{"text": "Card 12 moved", "meaning": "info", "kind": "toast"}`: "out_of_range",
		`not json`: serve.ReasonNotJSON,
		`{"text": "Leave?", "meaning": "question", "choices": [{"value": "stay", "label": "Stay"}, {"value": "stay", "label": "Keep"}]}`: "duplicate",
	} {
		status, a := post(t, url, body)
		if status != http.StatusBadRequest || len(a.Errors) != 1 || a.Errors[0].Type != "refused" || a.Errors[0].Reason != reason {
			t.Errorf("%s: %d %+v, want refused %s", body, status, a, reason)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("a refused body was logged: %s", out)
	}
}

func TestAMessageWithoutAGoodTraceparentStartsATraceOfItsOwn(t *testing.T) {
	for _, header := range []string{"", "not-a-traceparent"} {
		url, out := sending(t, "")
		status, a := postUnder(t, url, `{"text": "Card 12 moved", "meaning": "info"}`, header)
		if status != http.StatusOK {
			t.Fatalf("%q: %d %+v", header, status, a)
		}
		e, _ := told[noticehub.Shown](t, a, "mankit/v5/notice.shown.schema.json")
		recs := lines(t, out)
		if !trace.Valid(e.TraceParent) || e.TraceParent == tp || len(recs) != 1 || recs[0].Attributes[logs.TraceParentKey] != e.TraceParent {
			t.Fatalf("%q: event under %q, lines %+v, want one new trace in both", header, e.TraceParent, recs)
		}
	}
}

func TestAMessageKeepsTheTracestateItCameWith(t *testing.T) {
	url, _ := sending(t, "")
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"text": "Card 12 moved", "meaning": "info"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("traceparent", tp)
	req.Header.Set("tracestate", "shop=invented")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var a answer
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %+v (%v)", resp.StatusCode, a, err)
	}
	if e, _ := told[noticehub.Shown](t, a, "mankit/v5/notice.shown.schema.json"); e.TraceParent != tp || e.TraceState != "shop=invented" {
		t.Fatalf("event under %q %q, want the request's traceparent and tracestate", e.TraceParent, e.TraceState)
	}
}

func TestAPageQuestionWithNoPlaceSetTakesTheModulesDefault(t *testing.T) {
	url, _ := sending(t, "")
	_, a := post(t, url, `{"text": "Leave with unsaved changes?", "meaning": "question", "choices": [{"value": "stay", "label": "Stay"}]}`)
	k, _ := settings.Find(noticehub.Keys, noticehub.PlaceKey(noticehub.KindQuestion))
	if _, q := told[noticehub.Asked](t, a, "mankit/v5/notice.asked.schema.json"); q.Place != k.Default {
		t.Fatalf("asked at %q, want the default %q", q.Place, k.Default)
	}
}

func TestABodyOverServesCapIsRefusedTooLarge(t *testing.T) {
	url, out := sending(t, "")
	status, a := post(t, url, `{"text": "`+strings.Repeat("a", 1<<20)+`", "meaning": "info"}`)
	if status != http.StatusRequestEntityTooLarge || len(a.Errors) != 1 || a.Errors[0].Type != "refused" || a.Errors[0].Reason != serve.ReasonTooLarge {
		t.Fatalf("%d %+v, want 413 refused too_large", status, a)
	}
	if out.Len() != 0 {
		t.Fatalf("a refused body was logged: %s", out)
	}
}

// A text under serve's body cap whose log line, '<' escaped as six bytes, would be over the bell's line cap is refused before anything is logged.
func TestANoticeWhoseLogLineWouldBeTooLongIsRefusedTooLarge(t *testing.T) {
	url, out := sending(t, "")
	status, a := post(t, url, `{"text": "`+strings.Repeat("<", 700_000)+`", "meaning": "info"}`)
	if status != http.StatusRequestEntityTooLarge || len(a.Errors) != 1 || a.Errors[0].Type != "refused" || a.Errors[0].Reason != serve.ReasonTooLarge || !strings.Contains(a.Errors[0].Detail, "4194304 bytes") {
		t.Fatalf("%d %+v, want 413 refused too_large naming the cap", status, a)
	}
	if out.Len() != 0 {
		t.Fatalf("a refused message was logged: %s", out)
	}
}

// A text that fits before redaction but not after it is refused: logs writes "key:a" (5 bytes) as "key:[redacted]" (14), so a body of "key:a;" under serve's cap would log a line over the bell's.
func TestANoticeWhoseRedactedLogLineWouldBeTooLongIsRefusedTooLarge(t *testing.T) {
	url, out := sending(t, "")
	body := `{"text": "` + strings.Repeat("key:a;", 174_729) + `", "meaning": "info"}`
	if len(body) != 1_048_405 {
		t.Fatalf("body is %d bytes, want 1048405", len(body))
	}
	status, a := post(t, url, body)
	if status != http.StatusRequestEntityTooLarge || len(a.Errors) != 1 || a.Errors[0].Type != "refused" || a.Errors[0].Reason != serve.ReasonTooLarge {
		t.Fatalf("%d %+v, want 413 refused too_large", status, a)
	}
	if out.Len() != 0 {
		t.Fatalf("a refused message was logged: %d bytes", out.Len())
	}
}

// A text whose redaction a second pass would make longer is measured as logged: the event's data is redacted, then the log record again,
// and "bearer x =token=a;" (18 bytes) is written "bearer [redacted] =token=[redacted];" (36), so an Undo notice of it under serve's cap would log a line over the bell's.
func TestANoticeWhoseTwiceRedactedLogLineWouldBeTooLongIsRefusedTooLarge(t *testing.T) {
	url, out := sending(t, "notify.arrange.undo.kind: question\n")
	status, a := post(t, url, `{"text": "`+strings.Repeat("bearer x =token=a;", 51_000)+`", "meaning": "undo"}`)
	if status != http.StatusRequestEntityTooLarge || len(a.Errors) != 1 || a.Errors[0].Type != "refused" || a.Errors[0].Reason != serve.ReasonTooLarge {
		t.Fatalf("%d %+v, want 413 refused too_large", status, a)
	}
	if out.Len() != 0 {
		t.Fatalf("a refused message was logged: %d bytes", out.Len())
	}
}

func TestAPagesUndoNoticeTakesTheUndoDisplay(t *testing.T) {
	url, out := sending(t, "notify.arrange.undo.place: top-center\nnotify.arrange.undo.time: 15s\nnotify.as.undo.show: standard\n")
	status, a := post(t, url, `{"text": "Arranged 6 boxes", "meaning": "undo"}`)
	if status != http.StatusOK || a.Kind != noticehub.ShownKind {
		t.Fatalf("%d %+v", status, a)
	}
	e, s := told[noticehub.Shown](t, a, "mankit/v5/notice.shown.schema.json")
	if e.Type != "shop."+noticehub.ShownType || e.TraceParent != tp || s.Meaning != noticehub.MeaningUndo || s.Kind != noticehub.KindToast || s.Place != "top-center" || s.Time != "15s" {
		t.Fatalf("told %+v %+v, want the Undo's toast under the page's trace", e, s)
	}
	if recs := lines(t, out); len(recs) != 1 || recs[0].SeverityText != "INFO" || recs[0].Attributes[noticehub.SenderKey] != noticehub.SenderPage {
		t.Fatalf("log %+v, want one info line from the page", recs)
	}
}

func TestAPagesNoticeReachesTheLogMadeAfterItsRouteWasBuilt(t *testing.T) {
	var log *slog.Logger
	url, out := sendingThrough(t, "", func(n noticehub.Notices, out *bytes.Buffer) serve.Route {
		route := n.Send(func() *slog.Logger { return log })
		log = logs.New(out, "shop", "1.0.0") // as serve.Site.Logged hands it over, once the routes are built
		return route
	})
	if status, a := post(t, url, `{"text": "Card 12 moved", "meaning": "info"}`); status != http.StatusOK || a.Kind != noticehub.ShownKind {
		t.Fatalf("%d %+v", status, a)
	}
	if recs := lines(t, out); len(recs) != 1 || recs[0].Body != "Card 12 moved" || recs[0].Attributes[noticehub.SenderKey] != noticehub.SenderPage {
		t.Fatalf("lines %+v", recs)
	}
}

func TestSendWithNoLoggerToReadLogsToTheModulesOwn(t *testing.T) {
	for name, log := range map[string]func() *slog.Logger{
		"no func":        nil,
		"func of no log": func() *slog.Logger { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			url, out := sendingThrough(t, "", func(n noticehub.Notices, out *bytes.Buffer) serve.Route {
				n.Log = logs.New(out, "shop", "1.0.0")
				return n.Send(log)
			})
			if status, a := post(t, url, `{"text": "Card 12 moved", "meaning": "info"}`); status != http.StatusOK || a.Kind != noticehub.ShownKind {
				t.Fatalf("%d %+v", status, a)
			}
			if recs := lines(t, out); len(recs) != 1 || recs[0].Body != "Card 12 moved" {
				t.Fatalf("lines %+v", recs)
			}
		})
	}
}

func TestAPagesMeaningInTheTextIsRefused(t *testing.T) {
	url, out := sending(t, "")
	for _, body := range []string{
		`{"text": "[warning] Card 12 is blocked", "meaning": "warning"}`,
		`{"text": "[undo] Tidied 4 boxes", "meaning": "undo"}`,
		`{"text": "[question] Leave?", "meaning": "question", "choices": [{"value": "stay", "label": "Stay"}]}`,
	} {
		status, a := post(t, url, body)
		if status != http.StatusBadRequest || len(a.Errors) != 1 || a.Errors[0].Type != "refused" || a.Errors[0].Reason != "out_of_range" {
			t.Errorf("%s: %d %+v, want refused out_of_range", body, status, a)
		}
	}
	if out.Len() != 0 {
		t.Fatalf("a refused body was logged: %s", out)
	}
}
