package serve_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/serve"
)

// The watching commands: server logs and server events, read from another terminal while the server runs.

// following runs a command until the test cancels it, as a person's Ctrl+C does, and gives its output as it grows and its end.
func following(t *testing.T, args ...string) (*syncBuffer, context.CancelFunc, chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	var out syncBuffer
	r := root(nil)
	r.SetOut(&out)
	r.SetErr(&out)
	r.SetIn(strings.NewReader(""))
	r.SetArgs(args)
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	return &out, cancel, done
}

// shows waits until out holds text.
func shows(t *testing.T, out *syncBuffer, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), text); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %q in:\n%s", text, out.String())
		}
	}
}

// ended is the command's end once interrupted, which must come at once and without an error.
func ended(t *testing.T, cancel context.CancelFunc, done chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("interrupted, it failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still running after the interrupt")
	}
}

func logPath(rec map[string]any) string { return rec["spec"].(map[string]any)["log"].(string) }

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

// A record as a server writes it, for a test that needs a line of its own in the log.
func record(body, level string, number int) string {
	raw, _ := json.Marshal(logs.Record{Timestamp: time.Now().UTC().Format(time.RFC3339Nano), SeverityText: level, SeverityNumber: number, Body: body,
		Attributes: map[string]any{logs.ActorKey: "builder-ada"}, Resource: map[string]string{"service.name": "designer"}})
	return string(raw)
}

// Logs

func TestServerLogsPrintsTheDetachedServersLogRotatedFilesFirst(t *testing.T) {
	machine(t)
	rec := detached(t)
	if err := os.WriteFile(logPath(rec)+".1", []byte(record("an older line", "INFO", 9)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitLogged(t, logPath(rec), "serving on")
	out, err := run(t, "server", "logs")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	older, serving := strings.Index(out, "an older line"), strings.Index(out, "serving on")
	if older < 0 || serving < older || !strings.Contains(out, "actor=builder-ada") {
		t.Fatalf("want the rotated file first, then the log:\n%s", out)
	}
}

func TestServerLogsAsJSONIsEachRecordWithItsActor(t *testing.T) {
	machine(t)
	rec := detached(t)
	waitLogged(t, logPath(rec), "serving on")
	out, err := run(t, "server", "logs", addrOf(rec), "-o", "json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var r logs.Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%q is no record: %v", line, err)
		}
		if r.Attributes[logs.ActorKey] != actor.Who().Name {
			t.Fatalf("actor %v, want %q", r.Attributes[logs.ActorKey], actor.Who().Name)
		}
	}
}

func TestServerLogsKeepsALevelAndATime(t *testing.T) {
	machine(t)
	rec := detached(t)
	waitLogged(t, logPath(rec), "serving on")
	appendLine(t, logPath(rec), record("a warning of the test", "WARN", 13))
	out, err := run(t, "server", "logs", "--level", "warn")
	if err != nil || strings.Contains(out, "serving on") || !strings.Contains(out, "a warning of the test") {
		t.Fatalf("--level warn: %v\n%s", err, out)
	}
	out, err = run(t, "server", "logs", "--since", "2999-01-01T00:00:00Z")
	if err != nil || strings.Contains(out, "serving on") || strings.Contains(out, "a warning of the test") {
		t.Fatalf("--since in the future: %v\n%s", err, out)
	}
}

func TestServerLogsFollowsUntilInterruptedAndTheServerRunsOn(t *testing.T) {
	machine(t)
	rec := detached(t)
	waitLogged(t, logPath(rec), "serving on")
	out, cancel, done := following(t, "server", "logs", "--follow")
	shows(t, out, "serving on")
	appendLine(t, logPath(rec), record("a line written later", "INFO", 9))
	shows(t, out, "a line written later")
	ended(t, cancel, done)
	e := answer(t, listSchema, "server", "list")
	if list, _ := e.Data.([]any); len(list) != 1 || list[0].(map[string]any)["answering"] != true {
		t.Fatalf("after the interrupt the server is %v", e.Data)
	}
}

// A rotation in the middle of a follow loses no line: what went to the old file before it moved is read from it, then the new file.
func TestServerLogsFollowsAcrossARotationWithoutLosingALine(t *testing.T) {
	machine(t)
	rec := detached(t)
	path := logPath(rec)
	waitLogged(t, path, "serving on")
	out, cancel, done := following(t, "server", "logs", "--follow")
	shows(t, out, "serving on")
	// Written, moved and started anew at once, as the server rotates, inside one look of the follow.
	appendLine(t, path, record("the last line before the rotation", "INFO", 9))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(record("the first line after the rotation", "INFO", 9)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shows(t, out, "the first line after the rotation")
	before, after := strings.Index(out.String(), "the last line before the rotation"), strings.Index(out.String(), "the first line after the rotation")
	if before < 0 || after < before {
		t.Fatalf("want the old file's last line, then the new file's:\n%s", out.String())
	}
	ended(t, cancel, done)
}

// server logs prints no secret, whatever the file holds: a crash's line goes to the file as it was said, so the token it quotes is taken out as the log is read.
func TestServerLogsPrintsNoSecret(t *testing.T) {
	dir := machine(t)
	rec := detached(t)
	raw, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	tok := strings.TrimSpace(string(raw))
	waitLogged(t, logPath(rec), "serving on")
	appendLine(t, logPath(rec), "panic: the request had Authorization: Bearer tok-invented-crash-0050 and the token "+tok)
	appendLine(t, logPath(rec), record("opened https://ann:pw-invented-0051@shop.example with "+tok, "INFO", 9))
	for _, args := range [][]string{{"server", "logs"}, {"server", "logs", "-o", "json"}} {
		out, err := run(t, args...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, s := range []string{tok, "tok-invented-crash-0050", "pw-invented-0051"} {
			if strings.Contains(out, s) {
				t.Errorf("%v prints %s:\n%s", args, s, out)
			}
		}
		if !strings.Contains(out, "panic: the request had Authorization: [redacted] and the token [redacted]") || !strings.Contains(out, "https://shop.example") {
			t.Errorf("%v: want each line without its secrets:\n%s", args, out)
		}
	}
}

// A record's text reaches the terminal with every control and format character escaped, so a log line cannot drive the terminal or forge a line.
func TestServerLogsEscapesControlCharacters(t *testing.T) {
	machine(t)
	rec := detached(t)
	waitLogged(t, logPath(rec), "serving on")
	raw, _ := json.Marshal(logs.Record{Timestamp: time.Now().UTC().Format(time.RFC3339Nano), SeverityText: "INFO", SeverityNumber: 9, Body: "lamp\x1b]52;c;aGk=\x07 lit",
		Attributes: map[string]any{logs.ActorKey: "ada\nfake 2026-01-01 line", "board": "a\u202eb"}, Resource: map[string]string{"service.name": "designer"}})
	appendLine(t, logPath(rec), string(raw))
	// A line that is no record, such as what a crash wrote, too.
	appendLine(t, logPath(rec), "panic: lamp\x1b[2J\u2028gone")
	out, err := run(t, "server", "logs")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, `panic: lamp\x1b[2J\u2028gone`) {
		t.Fatalf("want the crash line escaped:\n%q", out)
	}
	if strings.ContainsAny(out, "\x1b\x07\u202e\u2028") || strings.Contains(out, "\nfake") {
		t.Fatalf("a control character reaches the terminal:\n%q", out)
	}
	if !strings.Contains(out, `lamp\x1b]52;c;aGk=\a lit`) || !strings.Contains(out, `actor=ada\nfake`) || !strings.Contains(out, `board=a\u202eb`) {
		t.Fatalf("want each escaped:\n%s", out)
	}
}

// fakeEvents records a server at a test address whose event stream sends frames, then the replayed comment; it gives the address.
func fakeEvents(t *testing.T, dir string, frames ...string) string {
	t.Helper()
	writeToken(t, dir, token)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range frames {
			io.WriteString(w, f)
		}
		io.WriteString(w, ": "+serve.EventsReplayed+"\n\n")
	}))
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	writeRecord(t, dir, addr, os.Getpid())
	return addr
}

func TestServerEventsEscapesControlCharacters(t *testing.T) {
	dir := machine(t)
	ev, _ := json.Marshal(map[string]any{"specversion": "1.0", "id": "1", "time": time.Now().UTC(), "type": "designer.board\x1b[2J.changed",
		"subject": "plan\n2026-01-01 00:00:00  mallory  designer.board.deleted  plan", "actor": "ada\u200b\x1b]0;owned\x07"})
	fakeEvents(t, dir, "data: "+string(ev)+"\n\n")
	out, err := run(t, "server", "events")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.ContainsAny(out, "\x1b\x07\u200b") || strings.Count(out, "\n") != 2 {
		t.Fatalf("a control character reaches the terminal:\n%q", out)
	}
	if !strings.Contains(out, `plan\n2026-01-01`) || !strings.Contains(out, `ada\u200b\x1b]0;owned\a`) || !strings.Contains(out, `designer.board\x1b[2J.changed`) {
		t.Fatalf("want each escaped:\n%s", out)
	}
}

// server events reads the stream through a limit, so a server cannot make it hold an endless line.
func TestServerEventsRefusesAnEndlessLine(t *testing.T) {
	dir := machine(t)
	fakeEvents(t, dir, "data: "+strings.Repeat("x", 5<<20)+"\n\n")
	out, err := run(t, "server", "events")
	if err == nil || !strings.Contains(err.Error(), "more than an event holds") {
		t.Fatalf("got %v\n%.200s", err, out)
	}
}

// Errors

func TestServerLogsRefusesAForegroundServerWhichHasNoFile(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, nil)
	out, err := run(t, "server", "logs", addr)
	if err == nil || !strings.Contains(err.Error(), "foreground") {
		t.Fatalf("got %v\n%s", err, out)
	}
}

func TestWatchingWithoutAnAddressRefusesSeveralServersNamingEach(t *testing.T) {
	dir := machine(t)
	first, second := answeringAt(t, dir, nil), answeringAt(t, dir, nil)
	for _, cmd := range []string{"logs", "events"} {
		out, err := run(t, "server", cmd)
		if err == nil || !strings.Contains(err.Error(), first) || !strings.Contains(err.Error(), second) {
			t.Fatalf("server %s: %v\n%s", cmd, err, out)
		}
	}
}

func TestWatchingWithNoServerRunningSaysHowToStartOne(t *testing.T) {
	machine(t)
	out, err := run(t, "server", "events")
	if err == nil || !strings.Contains(err.Error(), "serve --detach") {
		t.Fatalf("got %v\n%s", err, out)
	}
}

// Events

func TestServerEventsPrintsTheKeptEventsWithWhoCausedThem(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	change(t, addr)
	change(t, addr)
	out, err := run(t, "server", "events")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Count(out, "designer.greeting.changed") != 2 || !strings.Contains(out, actor.Who().Name) || !strings.Contains(out, "ACTOR") {
		t.Fatalf("want both events with their actor:\n%s", out)
	}
}

func TestServerEventsAsJSONIsEachEventByTheContract(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	change(t, addr)
	out, err := run(t, "server", "events", addr, "-o", "json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one event:\n%s", out)
	}
	if err := contracts.Validate("event/v2/event.schema.json", []byte(lines[0])); err != nil {
		t.Fatalf("%s: %v", lines[0], err)
	}
	var e events.Event
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil || e.Actor != actor.Who().Name || e.ActorSource != actor.Who().Source {
		t.Fatalf("event %+v, %v", e, err)
	}
}

func TestServerEventsKeepsOneActorAndOneType(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	change(t, addr)
	for _, args := range [][]string{{"--type", "greeting.changed"}, {"--type", "designer.greeting.changed"}, {"--actor", actor.Who().Name}} {
		out, err := run(t, append([]string{"server", "events", "-o", "json"}, args...)...)
		if err != nil || strings.Count(out, "designer.greeting.changed") != 1 {
			t.Fatalf("%v kept: %v\n%s", args, err, out)
		}
	}
	for _, args := range [][]string{{"--type", "greeting.removed"}, {"--actor", "someone-else"}} {
		out, err := run(t, append([]string{"server", "events", "-o", "json"}, args...)...)
		if err != nil || strings.TrimSpace(out) != "" {
			t.Fatalf("%v left out nothing: %v\n%s", args, err, out)
		}
	}
}

func TestServerEventsFollowsUntilInterruptedAndTheServerRunsOn(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	out, cancel, done := following(t, "server", "events", "--follow")
	shows(t, out, "ACTOR")
	change(t, addr)
	shows(t, out, "designer.greeting.changed")
	ended(t, cancel, done)
	change(t, addr)
}

func TestServerEventsSaysWhenTheAppSendsNoEvents(t *testing.T) {
	dir := machine(t)
	answeringAt(t, dir, nil)
	out, err := run(t, "server", "events")
	if err == nil || !strings.Contains(err.Error(), "sends no live events") {
		t.Fatalf("got %v\n%s", err, out)
	}
}

// The streams are free features (ADR-E9): a free server whose license would close them answers server events and the log stream (server logs reads the file).
func TestAFreeServerAnswersServerEventsAndTheLogStream(t *testing.T) {
	dir := machine(t)
	list := features.New([]features.Feature{events.Feature}, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }},
		features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{events.Feature.ID, features.StreamingLogs.ID}, nil }})
	if err := events.Attach(list, events.Config{Product: "designer", Thing: "shop", Catalog: []string{"designer.greeting.changed"},
		Causes: map[string]events.Cause{"POST /api/greeting": {Type: "designer.greeting.changed"}}, Actor: true, Heartbeat: 50 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if on, _ := list.On(events.Feature.ID); !on {
		t.Fatal("a license closed the free feature streaming-events")
	}
	addr := answeringAt(t, dir, list)
	change(t, addr)
	out, err := run(t, "server", "events")
	if err != nil || !strings.Contains(out, "designer.greeting.changed") {
		t.Fatalf("%v\n%s", err, out)
	}
	// A foreground server has no file, so the log stream says so rather than that a feature is off.
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+serve.LogsPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "only a detached server") {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
}

// A server whose streaming-events is off on its machine: server events says so in one line naming the feature and the variable.
func TestServerEventsSaysTheVariableThatClosedTheStream(t *testing.T) {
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
	out, err := run(t, "server", "events")
	if err == nil || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), events.Feature.ID) || !strings.Contains(err.Error(), name) || strings.TrimSpace(out) != "" {
		t.Fatalf("got %v\n%s", err, out)
	}
}

// A server that sends no replayed comment, as one on an older mankit, still lets server events without --follow end, once its stream is idle.
func TestServerEventsEndsOnAnIdleStreamWithoutTheReplayedComment(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	h, err := app.Handler(site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mux.HandleFunc("GET "+events.Path, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "id: 1\ndata: {\"type\":\"designer.greeting.changed\",\"subject\":\"hello\",\"time\":\"2026-12-18T12:00:00Z\"}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	writeRecord(t, dir, srv.Listener.Addr().String(), os.Getpid())
	start := time.Now()
	out, err := run(t, "server", "events")
	if err != nil || !strings.Contains(out, "designer.greeting.changed") || time.Since(start) > 10*time.Second {
		t.Fatalf("%v after %s\n%s", err, time.Since(start), out)
	}
}

// The stream

func TestAStreamReplaysTheNewestKeptEventsWhenAsked(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	for range 3 {
		change(t, addr)
	}
	body := streamed(t, addr, "?replay=2")
	if n := strings.Count(body, "data: "); n != 2 || !strings.Contains(body, ": "+events.Replayed+"\n") {
		t.Fatalf("want two events, then the replayed comment:\n%s", body)
	}
	if strings.Contains(streamed(t, addr, ""), "data: ") {
		t.Fatal("a stream that asks for no replay gets only new events")
	}
}

func TestAStreamRefusesAReplayThatIsNoCount(t *testing.T) {
	dir := machine(t)
	addr := answeringAt(t, dir, withEvents(t))
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+events.Path+"?replay=some", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var env serve.Envelope
	// The test app's contract v1 answers on envelope/v1, where a reason is the error's type.
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil || resp.StatusCode != http.StatusBadRequest || len(env.Errors) != 1 || env.Errors[0].Type != events.ReasonBadReplay {
		t.Fatalf("status %d, errors %+v, %v", resp.StatusCode, env.Errors, err)
	}
}

// List

func TestServerListShowsWhereADetachedServerLogs(t *testing.T) {
	machine(t)
	rec := detached(t)
	out, err := run(t, "server", "list")
	if err != nil || !strings.Contains(out, "LOG") || !strings.Contains(out, logPath(rec)) {
		t.Fatalf("%v\n%s", err, out)
	}
}

// helpers

// withEvents is the test site with live events on, every change of the greeting an event stamped with the actor.
func withEvents(t *testing.T) *features.List {
	t.Helper()
	list := features.New([]features.Feature{events.Feature}, features.Store{
		Off:  func() ([]string, error) { return nil, nil },
		Keep: func(string, bool) error { return nil },
		On:   func() ([]string, error) { return []string{events.Feature.ID}, nil },
	})
	if err := events.Attach(list, events.Config{Product: "designer", Thing: "shop", Catalog: []string{"designer.greeting.changed"},
		Causes: map[string]events.Cause{"POST /api/greeting": {Type: "designer.greeting.changed"}}, Actor: true, Heartbeat: 50 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	return list
}

// answeringAt serves the test site in this process, with list as its features (nil: none), and records it as a foreground server does; it gives the address.
func answeringAt(t *testing.T, dir string, list *features.List) string {
	t.Helper()
	writeToken(t, dir, token)
	s := site(nil)
	s.Features = list
	for i := range s.Routes {
		if s.Routes[i].Pattern == "POST /api/greeting" {
			s.Routes[i].Changes = serve.Change{Thing: "greeting", ID: func(any) string { return "hello" }}
		}
	}
	h, err := app.Handler(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().String()
	writeRecord(t, dir, addr, os.Getpid())
	return addr
}

// change changes the greeting with the token and a yes in one call, as a program does.
func change(t *testing.T, addr string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/api/greeting?confirm=yes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the change answered %d", resp.StatusCode)
	}
}

// streamed is what GET /api/events sends up to the replayed comment.
func streamed(t *testing.T, addr, query string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+events.Path+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(got.String(), ": "+events.Replayed+"\n") {
		n, err := resp.Body.Read(buf)
		got.Write(buf[:n])
		if err != nil {
			t.Fatalf("the stream ended before the replayed comment: %v\n%s", err, got.String())
		}
	}
	return got.String()
}

// waitLogged waits until the server's log file holds text, as a detached server writes it after it answers.
func waitLogged(t *testing.T, path, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, _ := os.ReadFile(filepath.Clean(path)); strings.Contains(string(b), text) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never held %q", path, text)
		}
	}
}
