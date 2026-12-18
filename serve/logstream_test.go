package serve_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/serve"
)

// The page's log stream: GET /api/logs, the feature console.

// consoleApp answers mankit/v5 in its newest contract, as an app with the pro feature console must (CheckFeatures).
var consoleApp = serve.App{ID: "shop", Command: "shop", Version: "6.0.0", Addr: "127.0.0.1:0", Contracts: []serve.Contract{
	{Version: "v1", Org: "elderlygate"}, {Version: "v2", Org: "elderlygate", Envelope: "v1"}, {Version: "v3", Org: "elderlygate", Envelope: "v2"},
	{Version: "v4", Org: "elderlygate", Envelope: "v2"}, {Version: "v5", Org: "naywee", Envelope: "v3", Mankit: "v4"}, {Version: "v6", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}

// consoleList is a feature list holding the console, switched off when off.
func consoleList(off bool) *features.List {
	return features.New([]features.Feature{serve.Console}, features.Store{
		Off:  func() ([]string, error) { return map[bool][]string{true: {serve.Console.ID}}[off], nil },
		Keep: func(string, bool) error { return nil },
	})
}

// logRecord is a record as a server writes it, at the time given.
func logRecord(at time.Time, body, level string, number int) string {
	raw, _ := json.Marshal(logs.Record{Timestamp: at.UTC().Format(time.RFC3339Nano), SeverityText: level, SeverityNumber: number, Body: body,
		Attributes: map[string]any{logs.ActorKey: "builder-ada", logs.ActorSourceKey: "env"}, Resource: map[string]string{"service.name": "shop", "service.version": "6.0.0"}})
	return string(raw)
}

// logServer serves the test site with list as its features, logging to a file of its own holding lines; it gives the address and the log's path.
func logServer(t *testing.T, list *features.List, logged bool, lines ...string) (string, string) {
	t.Helper()
	writeToken(t, machine(t), token)
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := site(nil)
	s.Features = list
	given := path
	if !logged {
		given = ""
	}
	h, err := consoleApp.HandlerLogging(s, given)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String(), path
}

// logStream opens GET /api/logs with query and the token, and header besides.
func logStream(t *testing.T, ctx context.Context, addr, query string, header map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+serve.LogsPath+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// frames reads the stream up to the replayed comment and gives each frame's id and data.
func frames(t *testing.T, r *bufio.Reader) (ids, data []string) {
	t.Helper()
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream ended before the replayed comment: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == ": "+serve.EventsReplayed:
			return ids, data
		case strings.HasPrefix(line, "id: "):
			ids = append(ids, strings.TrimPrefix(line, "id: "))
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: "))
		}
	}
}

// replayed is what GET /api/logs with query sends up to the replayed comment.
func replayed(t *testing.T, addr, query string, header map[string]string) (ids, data []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp := logStream(t, ctx, addr, query, header)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	return frames(t, bufio.NewReader(resp.Body))
}

func TestTheLogStreamSendsEachRecordByTheContractRotatedFilesFirst(t *testing.T) {
	at := time.Now().Add(-time.Minute)
	addr, path := logServer(t, consoleList(false), true, logRecord(at.Add(time.Second), "serving", "INFO", 9))
	if err := os.WriteFile(path+".1", []byte(logRecord(at, "an older line", "INFO", 9)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ids, data := replayed(t, addr, "", nil)
	if len(data) != 2 || !strings.Contains(data[0], "an older line") || !strings.Contains(data[1], "serving") {
		t.Fatalf("want the rotated file first, then the log: %q", data)
	}
	for i, d := range data {
		if err := contracts.Validate("mankit/v5/log-record.schema.json", []byte(d)); err != nil {
			t.Fatalf("not a contracts log record: %v\n%s", err, d)
		}
		if !regexp.MustCompile(`^[0-9a-f]{12}:[0-9]+$`).MatchString(ids[i]) {
			t.Fatalf("id %q, want <generation>:<offset>", ids[i])
		}
	}
	// Each file is its own generation, so two places never collide.
	if strings.Split(ids[0], ":")[0] == strings.Split(ids[1], ":")[0] {
		t.Fatalf("ids %q name one generation for two files", ids)
	}
}

func TestTheLogStreamResumesExactlyAfterARotation(t *testing.T) {
	at := time.Now().Add(-time.Minute)
	addr, path := logServer(t, consoleList(false), true, logRecord(at, "first", "INFO", 9), logRecord(at.Add(time.Second), "second", "INFO", 9))
	ids, _ := replayed(t, addr, "", nil)
	// The server rotates: the file moves to .1, keeping its first line and so its generation, and a new file starts.
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(logRecord(at.Add(2*time.Second), "third", "INFO", 9)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, data := replayed(t, addr, "", map[string]string{"Last-Event-ID": ids[1]}); len(data) != 1 || !strings.Contains(data[0], `"third"`) {
		t.Fatalf("after %s sends %q, want only the third", ids[1], data)
	}
	if _, data := replayed(t, addr, "", map[string]string{"Last-Event-ID": "000000000000:7"}); len(data) != 3 {
		t.Fatalf("after a place no file holds sends %q, want every record", data)
	}
}

func TestTheLogStreamSendsNoSecretAndNoLineThatIsNoRecord(t *testing.T) {
	addr, _ := logServer(t, consoleList(false), true,
		"panic: the request had Authorization: Bearer tok-invented-crash-0060",
		logRecord(time.Now(), "opened https://ann:pw-invented-0061@shop.example with Authorization: Bearer tok-invented-0062 and "+token, "INFO", 9))
	_, data := replayed(t, addr, "", nil)
	all := strings.Join(data, "\n")
	if len(data) != 1 || strings.Contains(all, "panic") {
		t.Fatalf("want the one record and no crash line: %q", data)
	}
	for _, s := range []string{"tok-invented-crash-0060", "pw-invented-0061", "tok-invented-0062", token} {
		if strings.Contains(all, s) {
			t.Errorf("the stream sends %s:\n%s", s, all)
		}
	}
	if !strings.Contains(all, "shop.example") {
		t.Errorf("want the record without its secrets:\n%s", all)
	}
}

func TestTheLogStreamKeepsTheNewestALevelATimeAndWhatCameAfterTheLastID(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	addr, _ := logServer(t, consoleList(false), true,
		logRecord(at, "first", "INFO", 9), logRecord(at.Add(time.Minute), "second", "WARN", 13), logRecord(at.Add(50*time.Minute), "third", "INFO", 9))
	for query, want := range map[string]string{"?replay=1": "third", "?level=warn": "second", "?since=30m": "third", "?replay=0": ""} {
		_, data := replayed(t, addr, query, nil)
		if got := strings.Join(data, ""); want == "" && got != "" || want != "" && (len(data) != 1 || !strings.Contains(got, `"`+want+`"`)) {
			t.Errorf("%s sends %q, want only %q", query, data, want)
		}
	}
	ids, _ := replayed(t, addr, "", nil)
	if _, data := replayed(t, addr, "", map[string]string{"Last-Event-ID": ids[1]}); len(data) != 1 || !strings.Contains(data[0], `"third"`) {
		t.Fatalf("after %s sends %q, want only the third", ids[1], data)
	}
}

func TestTheLogStreamFollowsNewRecords(t *testing.T) {
	addr, path := logServer(t, consoleList(false), true, logRecord(time.Now(), "serving", "INFO", 9))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := bufio.NewReader(logStream(t, ctx, addr, "", nil).Body)
	frames(t, r)
	appendLine(t, path, logRecord(time.Now(), "a new line", "ERROR", 17))
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("no new record: %v", err)
		}
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "a new line") {
			return
		}
	}
}

func TestTheLogStreamRefusesAFilterItDoesNotTake(t *testing.T) {
	addr, _ := logServer(t, consoleList(false), true, logRecord(time.Now(), "serving", "INFO", 9))
	for query, reason := range map[string]string{"?replay=some": serve.ReasonBadReplay, "?level=loud": serve.ReasonBadLogFilter, "?since=yesterday": serve.ReasonBadLogFilter} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		resp := logStream(t, ctx, addr, query, nil)
		var env serve.Envelope
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil || resp.StatusCode != http.StatusBadRequest || !strings.Contains(envJSON(env), reason) {
			t.Errorf("%s: status %d, errors %+v, %v", query, resp.StatusCode, env.Errors, err)
		}
		cancel()
	}
}

func TestThereIsNoLogStreamWithoutAFileTheConsoleOnOrTheConsoleInTheList(t *testing.T) {
	foreground, _ := logServer(t, consoleList(false), false)
	off, _ := logServer(t, consoleList(true), true, logRecord(time.Now(), "serving", "INFO", 9))
	none, _ := logServer(t, features.New(nil, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}), true)
	for name, addr := range map[string]string{"foreground": foreground, "console off": off, "no console": none} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if resp := logStream(t, ctx, addr, "", nil); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", name, resp.StatusCode)
		}
		cancel()
	}
}

// envJSON is the envelope's errors as JSON, where a reason is named whatever the envelope's form.
func envJSON(e serve.Envelope) string {
	raw, _ := json.Marshal(e.Errors)
	return string(raw)
}

// The console's Events tab reads GET /api/events while the console is on, though the feature events, events going out, is off.
func TestTheEventsStreamRunsForTheConsoleWithEventsOff(t *testing.T) {
	for name, off := range map[string][]string{"console on": {events.Feature.ID}, "both off": {events.Feature.ID, serve.Console.ID}} {
		t.Run(name, func(t *testing.T) {
			list := features.New([]features.Feature{events.Feature, serve.Console}, features.Store{
				Off:  func() ([]string, error) { return off, nil },
				Keep: func(string, bool) error { return nil },
				On:   func() ([]string, error) { return nil, nil },
			})
			if err := events.Attach(list, events.Config{Product: "designer", Thing: "shop", Catalog: []string{"designer.greeting.changed"},
				Causes: map[string]events.Cause{"POST /api/greeting": {Type: "designer.greeting.changed"}}, Actor: true, Heartbeat: 50 * time.Millisecond}); err != nil {
				t.Fatal(err)
			}
			writeToken(t, machine(t), token)
			s := site(nil)
			s.Features = list
			for i := range s.Routes {
				if s.Routes[i].Pattern == "POST /api/greeting" {
					s.Routes[i].Changes = serve.Change{Thing: "greeting", ID: func(any) string { return "hello" }}
				}
			}
			h, err := consoleApp.Handler(s, nil)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(h)
			t.Cleanup(srv.Close)
			addr := srv.Listener.Addr().String()
			if len(off) == 2 {
				req, _ := http.NewRequest(http.MethodGet, "http://"+addr+events.Path, nil)
				req.Header.Set("Authorization", "Bearer "+token)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusNotFound {
					t.Fatalf("with both off the stream answers %d, want 404", resp.StatusCode)
				}
				return
			}
			change(t, addr)
			if body := streamed(t, addr, "?replay=5"); !strings.Contains(body, "designer.greeting.changed") {
				t.Fatalf("want the change in the console's stream:\n%s", body)
			}
		})
	}
}
