package serve_test

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/historypage"
)

// The page flags: server events and server logs with --before, --until or --limit print a page of what the server keeps.

// pageOf is the page server events or server logs printed with -o json, checked against schema.
func pageOf(t *testing.T, schema string, args ...string) struct {
	Items []json.RawMessage `json:"items"`
	Next  string            `json:"next"`
} {
	t.Helper()
	out, err := run(t, append(args, "-o", "json")...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	if err := contracts.Validate(schema, []byte(out)); err != nil {
		t.Fatalf("%v: not by the contract: %v\n%s", args, err, out)
	}
	var p struct {
		Items []json.RawMessage `json:"items"`
		Next  string            `json:"next"`
	}
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestServerEventsPrintsAPageOfTheKeptEventsAndTheNextOlder(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	made := 3
	for range made {
		change(t, addr)
	}
	first := pageOf(t, "mankit/v5/event-history.schema.json", "server", "events", "--limit", strconv.Itoa(made-1))
	if len(first.Items) != made-1 || first.Next == "" {
		t.Fatalf("want %d events and a next id: %+v", made-1, first)
	}
	var oldest events.Event
	if err := json.Unmarshal(first.Items[len(first.Items)-1], &oldest); err != nil || oldest.ID != first.Next {
		t.Fatalf("next %q is not the oldest event's id %q (%v)", first.Next, oldest.ID, err)
	}
	rest := pageOf(t, "mankit/v5/event-history.schema.json", "server", "events", "--before", first.Next)
	if len(rest.Items) != 1 || rest.Next != "" {
		t.Fatalf("want the one older event and no next: %+v", rest)
	}

	out, err := run(t, "server", "events", "--limit", strconv.Itoa(made-1))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Count(out, "designer.greeting.changed") != made-1 || !strings.Contains(out, "ACTOR") || !strings.Contains(out, "--before "+first.Next) {
		t.Fatalf("want the page and how to read the older one:\n%s", out)
	}
	for _, args := range [][]string{{"--type", "greeting.removed"}, {"--actor", "someone-else"}, {"--until", "2000-01-01T00:00:00Z"}} {
		if p := pageOf(t, "mankit/v5/event-history.schema.json", append([]string{"server", "events", "--limit", "5"}, args...)...); len(p.Items) != 0 {
			t.Fatalf("%v kept %d events", args, len(p.Items))
		}
	}
}

func TestServerEventsRefusesAPageItCannotRead(t *testing.T) {
	dir := machine(t)
	answeringAt(t, dir, withEvents(t))
	for _, args := range [][]string{{"--follow", "--limit", "5"}, {"--limit", "0"}, {"--limit", strconv.Itoa(historypage.MaxLimit + 1)}, {"--until", "tomorrow"}} {
		out, err := run(t, append([]string{"server", "events"}, args...)...)
		if err == nil {
			t.Fatalf("%v printed:\n%s", args, out)
		}
	}
}

// A server whose streaming-events is off on its machine closes the page as it closes the stream, naming the feature and the variable.
func TestServerEventsSaysTheVariableThatClosedThePage(t *testing.T) {
	dir := machine(t)
	name := app.FeatureOffVariable(events.Feature.ID)
	t.Setenv(name, features.OffValue)
	all := []features.Feature{events.Feature}
	list := features.New(all, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }},
		features.EnvOff(all, app.FeatureOffVariable))
	if err := events.Attach(list, events.Config{Product: "designer", Thing: "shop", Catalog: []string{"designer.greeting.changed"}}); err != nil {
		t.Fatal(err)
	}
	answeringAt(t, dir, list)
	out, err := run(t, "server", "events", "--limit", "5")
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), events.Feature.ID) || !strings.Contains(err.Error(), name) || strings.TrimSpace(out) != "" {
		t.Fatalf("got %v\n%s", err, out)
	}
}

// loggingAt serves the test site in this process with list as its features, logging to a file holding lines, and records it as a detached server does; it gives the log's path.
func loggingAt(t *testing.T, dir string, list *features.List, lines ...string) string {
	t.Helper()
	writeToken(t, dir, token)
	path := filepath.Join(t.TempDir(), "server.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := site(nil)
	s.Features = list
	h, err := app.HandlerLogging(s, path)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	rec := map[string]any{
		"apiVersion": home.ReleasedForms + "/mankit/server/v1", "kind": "Server",
		"metadata": map[string]any{"app": "designer", "addr": addr, "pid": os.Getpid()},
		"spec":     map[string]any{"version": "5.0.0", "startedAt": "2026-11-11T13:00:00Z", "detached": true, "log": path},
	}
	raw, _ := json.Marshal(rec)
	if err := os.WriteFile(recordPath(dir, addr), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServerLogsPrintsAPageOfTheKeptLogAcrossItsFiles(t *testing.T) {
	dir := machine(t)
	now := time.Now()
	path := loggingAt(t, dir, nil, logRecord(now, "the newest", "INFO", 9))
	if err := os.WriteFile(path+".1", []byte(logRecord(now.Add(-time.Hour), "the oldest", "WARN", 13)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := pageOf(t, "mankit/v5/log-history.schema.json", "server", "logs", "--limit", "1")
	if len(first.Items) != 1 || !strings.Contains(string(first.Items[0]), "the newest") || first.Next == "" {
		t.Fatalf("want the newest record and a next place: %+v", first)
	}
	rest := pageOf(t, "mankit/v5/log-history.schema.json", "server", "logs", "--before", first.Next)
	if len(rest.Items) != 1 || !strings.Contains(string(rest.Items[0]), "the oldest") || rest.Next != "" {
		t.Fatalf("want the record of the rotated file and no next: %+v", rest)
	}
	out, err := run(t, "server", "logs", "--limit", "5")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	older, newer := strings.Index(out, "the oldest"), strings.Index(out, "the newest")
	if older < 0 || newer < older || strings.Contains(out, "--before") {
		t.Fatalf("want the whole log oldest first and no older page:\n%s", out)
	}
	if p := pageOf(t, "mankit/v5/log-history.schema.json", "server", "logs", "--limit", "5", "--level", "warn"); len(p.Items) != 1 || !strings.Contains(string(p.Items[0]), "the oldest") {
		t.Fatalf("--level warn kept %+v", p)
	}
	if p := pageOf(t, "mankit/v5/log-history.schema.json", "server", "logs", "--until", "2000-01-01T00:00:00Z"); len(p.Items) != 0 {
		t.Fatalf("--until kept %+v", p)
	}
	if out, err := run(t, "server", "logs", "--follow", "--limit", "5"); err == nil {
		t.Fatalf("--follow with a page printed:\n%s", out)
	}
}

// A server whose streaming-logs is off on its machine closes the page as it closes the log stream.
func TestServerLogsSaysTheVariableThatClosedThePage(t *testing.T) {
	dir := machine(t)
	name := app.FeatureOffVariable(features.StreamingLogs.ID)
	t.Setenv(name, features.OffValue)
	var all []features.Feature
	list := features.New(all, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }},
		features.EnvOff(all, app.FeatureOffVariable))
	loggingAt(t, dir, list, logRecord(time.Now(), "kept", "INFO", 9))
	out, err := run(t, "server", "logs", "--limit", "5")
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), features.StreamingLogs.ID) || !strings.Contains(err.Error(), name) || strings.Contains(out, "kept") {
		t.Fatalf("got %v\n%s", err, out)
	}
}

// Every filter the page takes has its flag, and the next page's command repeats the address, --limit and every filter given.
func TestServerEventsTakesEveryFilterOfThePageAndRepeatsThem(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	for range 3 {
		change(t, addr)
	}
	for _, args := range [][]string{{"--subject", "nothing"}, {"--source", "/nowhere"}, {"--text", "no such text"}, {"--since", "2999-01-01T00:00:00Z"}} {
		if p := pageOf(t, "mankit/v5/event-history.schema.json", append([]string{"server", "events", "--limit", "5"}, args...)...); len(p.Items) != 0 {
			t.Fatalf("%v kept %d events", args, len(p.Items))
		}
	}
	if p := pageOf(t, "mankit/v5/event-history.schema.json", "server", "events", "--limit", "5", "--text", "GREETING", "--since", "1h"); len(p.Items) != 3 {
		t.Fatalf("--text and --since kept %d events, want 3", len(p.Items))
	}
	out, err := run(t, "server", "events", "--limit", "2", "--text", "greeting", "--since", "1h")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	hint := out[strings.Index(out, "older: "):]
	for _, want := range []string{" " + addr + " ", "--limit 2", "--text greeting", "--since 20", "--before "} {
		if !strings.Contains(hint, want) {
			t.Fatalf("the next page's command %q lacks %q", hint, want)
		}
	}
}

func TestServerLogsTakesTextAndRepeatsItForTheNextPage(t *testing.T) {
	dir := machine(t)
	now := time.Now()
	loggingAt(t, dir, nil, logRecord(now.Add(-2*time.Second), "served one", "INFO", 9), logRecord(now.Add(-time.Second), "failed", "WARN", 13), logRecord(now, "served two", "INFO", 9))
	if p := pageOf(t, "mankit/v5/log-history.schema.json", "server", "logs", "--limit", "5", "--text", "SERVED"); len(p.Items) != 2 {
		t.Fatalf("--text kept %d records, want 2", len(p.Items))
	}
	out, err := run(t, "server", "logs", "--limit", "1", "--text", "served")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "served two") || strings.Contains(out, "failed") || !strings.Contains(out, "--limit 1 --before ") || !strings.Contains(out, "--text served") {
		t.Fatalf("want the newest served record and the next page's command:\n%s", out)
	}
}
