package notice_test

import (
	"bytes"
	"encoding/json"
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
	"go.naywee.com/mankit/v5/notice"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// answer is POST Path's answer, as the page reads it.
type answer struct {
	Kind   string
	Data   json.RawMessage
	Errors []struct{ Type, Reason string }
}

// sending is a shop whose settings in effect are read from config, its file, and the environment, serving Send behind serve's guard and logging to the buffer it answers.
func sending(t *testing.T, config string) (string, *bytes.Buffer) {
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
	rows, err := settings.LoadFor("shop", path, notice.Keys)
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]string{}
	for _, r := range rows {
		set[r.Key] = r.Value
	}
	list := features.New([]features.Feature{events.Feature}, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }, On: func() ([]string, error) { return nil, nil }})
	if err := events.Attach(list, events.Config{Product: "shop", Thing: "main", Catalog: []string{"shop." + notice.ShownType, "shop." + notice.AskedType}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	n := notice.Notices{Product: "shop", Settings: func(key string) string { return set[key] }, Log: logs.New(&out, "shop", "1.0.0"), Events: list}
	h, err := app.Handler(serve.Site{Routes: []serve.Route{n.Send()}, Features: list}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL + notice.Path, &out
}

// post sends body as the page does, under the trace tp, and answers the status and the answer.
func post(t *testing.T, url, body string) (int, answer) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("traceparent", tp)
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
	t.Setenv(settings.Variable("shop", notice.ShowKey(notice.Info)), notice.KindToast)
	url, out := sending(t, "notify.as.success.show: standard\nnotify.as.info.show: standard\n")
	for i, c := range []struct{ meaning, kind string }{
		{notice.Success, notice.KindStandard}, // the file
		{notice.Info, notice.KindToast},       // the environment, over the file
		{notice.Error, notice.KindStandard},   // the default
	} {
		status, a := post(t, url, `{"text": "Card 12 moved", "meaning": "`+c.meaning+`", "details": {"type": "refused"}}`)
		if status != http.StatusOK || a.Kind != notice.ShownKind {
			t.Fatalf("%s: %d %+v", c.meaning, status, a)
		}
		e, s := told[notice.Shown](t, a, "mankit/v5/notice.shown.schema.json")
		if e.Type != "shop."+notice.ShownType || e.TraceParent != tp || s.Kind != c.kind || s.Meaning != c.meaning || s.Details == nil {
			t.Fatalf("%s: told %+v %+v, want %s", c.meaning, e, s, c.kind)
		}
		recs := lines(t, out)
		if len(recs) != i+1 {
			t.Fatalf("%d lines, want one per message", len(recs))
		}
		if r := recs[i]; r.Body != "Card 12 moved" || r.Attributes[notice.SenderKey] != notice.SenderPage || r.Attributes[logs.TraceParentKey] != tp || r.Attributes[notice.NoticeKey] == nil {
			t.Fatalf("line %+v", r)
		}
	}
}

func TestAPageQuestionIsToldAsNoticeAsked(t *testing.T) {
	url, out := sending(t, "notify.question.place: top-center\n")
	status, a := post(t, url, `{"text": "Leave with unsaved changes?", "meaning": "question", "choices": [{"value": "save", "label": "Save"}, {"value": "discard", "label": "Discard"}]}`)
	if status != http.StatusOK || a.Kind != notice.AskedKind {
		t.Fatalf("%d %+v", status, a)
	}
	e, q := told[notice.Asked](t, a, "mankit/v5/notice.asked.schema.json")
	if e.Type != "shop."+notice.AskedType || e.TraceParent != tp || q.Kind != notice.KindQuestion || q.Place != "top-center" || len(q.Choices) != 2 || q.Choices[1].Value != "discard" {
		t.Fatalf("told %+v %+v", e, q)
	}
	recs := lines(t, out)
	if len(recs) != 1 || recs[0].Body != "Leave with unsaved changes?" || recs[0].Attributes[notice.SenderKey] != notice.SenderPage || recs[0].Attributes[logs.TraceParentKey] != tp {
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
