package logs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/trace"
)

func records(t *testing.T, b *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("%q is no JSON record: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func TestARecordIsInOpenTelemetrysLogShape(t *testing.T) {
	var b bytes.Buffer
	l := logs.New(&b, "designer", "9.0.0")
	l.With("addr", "127.0.0.1:7480").WithGroup("http").Warn("slow answer", "ms", 1200)
	r := records(t, &b)[0]
	if r["severityText"] != "WARN" || r["severityNumber"] != float64(13) || r["body"] != "slow answer" {
		t.Errorf("severity and body: %v", r)
	}
	if _, ok := r["timestamp"].(string); !ok {
		t.Errorf("no timestamp: %v", r)
	}
	attrs := r["attributes"].(map[string]any)
	if attrs["addr"] != "127.0.0.1:7480" || attrs["http.ms"] != float64(1200) {
		t.Errorf("attributes, flat and dotted: %v", attrs)
	}
	res := r["resource"].(map[string]any)
	if res["service.name"] != "designer" || res["service.version"] != "9.0.0" {
		t.Errorf("resource: %v", res)
	}
}

// Every record names who runs the process (G-STACK-20), so a reader of the log sees who did what.
func TestEveryRecordNamesTheActor(t *testing.T) {
	var b bytes.Buffer
	logs.New(&b, "shop", "1.0.0").With("addr", "127.0.0.1:7480").Info("serving")
	attrs := records(t, &b)[0]["attributes"].(map[string]any)
	if want := actor.Who().Name; want == "" || attrs[logs.ActorKey] != want {
		t.Errorf("actor: %v, want %q", attrs[logs.ActorKey], want)
	}
}

// A record written under a traced context carries its traceparent, so the Console finds it by the trace its events carry (ADR-E6).
// Every handler gets it, the telemetry feature's too, and at the top level under a group.
func TestARecordCarriesTheTraceOfItsContextAndNoneIsMadeUp(t *testing.T) {
	var b, sent bytes.Buffer
	l := logs.New(&b, "shop", "1.0.0", slog.NewJSONHandler(&sent, nil))
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	l.WithGroup("order").InfoContext(trace.With(context.Background(), tp), "order packed", "id", "o-1")
	var other map[string]any
	if err := json.Unmarshal(sent.Bytes(), &other); err != nil {
		t.Fatal(err)
	}
	if other[logs.TraceParentKey] != tp {
		t.Errorf("other handler: %v, want traceparent %q at the top level", other, tp)
	}
	if got := records(t, &b)[0]["attributes"].(map[string]any)[logs.TraceParentKey]; got != tp {
		t.Errorf("grouped record: traceparent %v, want %q", got, tp)
	}
	b.Reset()
	l.InfoContext(trace.With(context.Background(), tp), "order placed")
	l.InfoContext(context.Background(), "order shipped")
	l.Info("order paid")
	r := records(t, &b)
	if got := r[0]["attributes"].(map[string]any)[logs.TraceParentKey]; got != tp {
		t.Errorf("traced record: traceparent %v, want %q", got, tp)
	}
	for _, rec := range r[1:] {
		if got, ok := rec["attributes"].(map[string]any)[logs.TraceParentKey]; ok {
			t.Errorf("%v: traceparent %v made up", rec["body"], got)
		}
	}
}

// The traceparent key is reserved: on a traced record a caller's own top-level one is dropped, so every handler gets the key once, the context's.
func TestACallersTraceparentGivesWayToTheContexts(t *testing.T) {
	var b, sent bytes.Buffer
	l := logs.New(&b, "shop", "1.0.0", slog.NewJSONHandler(&sent, nil))
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	l.With(logs.TraceParentKey, "junk-1").InfoContext(trace.With(context.Background(), tp), "order placed", logs.TraceParentKey, "junk-2")
	if got := records(t, &b)[0]["attributes"].(map[string]any)[logs.TraceParentKey]; got != tp {
		t.Errorf("record: traceparent %v, want %q", got, tp)
	}
	if n := strings.Count(sent.String(), `"`+logs.TraceParentKey+`"`); n != 1 || !strings.Contains(sent.String(), tp) {
		t.Errorf("other handler: %d traceparent keys, want 1 with %q: %s", n, tp, sent.String())
	}
}

func TestEachLevelHasItsSeverityAndDebugIsLeftOut(t *testing.T) {
	var b bytes.Buffer
	l := logs.New(&b, "designer", "9.0.0")
	l.Debug("not kept")
	l.Info("i")
	l.Error("e")
	l.Log(context.Background(), slog.LevelError+2, "e2")
	got := records(t, &b)
	var words []string
	for _, r := range got {
		words = append(words, fmt.Sprint(r["severityText"], r["severityNumber"]))
	}
	if strings.Join(words, " ") != "INFO9 ERROR17 ERROR19" {
		t.Errorf("severities %v", words)
	}
}

// A Problem in a record is in its own shape (problem/v1), so a reader decides by its type and reason; another error is its text.
func TestAProblemIsAnAttributeInItsOwnShape(t *testing.T) {
	var b bytes.Buffer
	l := logs.New(&b, "designer", "9.0.0")
	p := problem.FailAt(problem.TypeFailed, "feature_needs_values", "telemetry", "the feature telemetry needs values that are not set")
	l.Error("a feature cannot run", "problem", fmt.Errorf("start: %w", p), "cause", errors.New("plain"))
	attrs := records(t, &b)[0]["attributes"].(map[string]any)
	got, ok := attrs["problem"].(map[string]any)
	if !ok || got["type"] != "failed" || got["reason"] != "feature_needs_values" || got["detail"] == "" {
		t.Errorf("problem: %v", attrs["problem"])
	}
	if attrs["cause"] != "plain" {
		t.Errorf("cause: %v", attrs["cause"])
	}
}

func TestAWriterLogsEachLine(t *testing.T) {
	var b bytes.Buffer
	w := logs.Writer(logs.New(&b, "designer", "9.0.0"), slog.LevelWarn)
	fmt.Fprint(w, "store: one\nstore: tw")
	fmt.Fprint(w, "o\n\n")
	got := records(t, &b)
	if len(got) != 2 || got[0]["body"] != "store: one" || got[1]["body"] != "store: two" || got[1]["severityText"] != "WARN" {
		t.Errorf("records %v", got)
	}
}

// A log file is rotated by size to a file named by the UTC time it was closed (G-STACK-8), a second later when that name is taken, and Files lists them oldest first, each this user's alone.
func TestALogFileRotatesToFilesNamedByTime(t *testing.T) {
	defer logs.Rotation(100)()
	logs.Clock(t, func() time.Time { return time.Date(2026, 12, 30, 11, 15, 0, 0, time.FixedZone("CET", 3600)) })
	path := filepath.Join(t.TempDir(), "logs", "127.0.0.1-7480.log")
	f, err := logs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for i := 0; i < 20; i++ {
		if _, err := fmt.Fprintf(f, "%02d %s\n", i, strings.Repeat("x", 40)); err != nil {
			t.Fatal(err)
		}
	}
	files := logs.Files(path)
	if len(files) != 10 || files[0] != path+".20261230T101500Z" || files[1] != path+".20261230T101501Z" || files[9] != path {
		t.Fatalf("files %v, want nine named by time from 20261230T101500Z, oldest first, then the log", files)
	}
	var all string
	for _, p := range files {
		b, _ := os.ReadFile(p)
		all += string(b)
		if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", p, info.Mode().Perm())
		}
	}
	for i := 0; i < 20; i++ {
		if !strings.Contains(all, fmt.Sprintf("%02d x", i)) {
			t.Errorf("record %02d is lost", i)
		}
	}
	if !strings.HasPrefix(all, "00 ") {
		t.Errorf("the oldest file does not come first: %q", all[:10])
	}
	if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v", info.Mode().Perm())
	}
}

// The files rotated before mankit named them by time, <name>.1 (the newest) to <name>.<n>, are still listed, before the ones named by time; another log's files and other names are not.
func TestFilesListsTheOldNumberedFilesFirst(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "127.0.0.1-7480.log")
	for _, name := range []string{"127.0.0.1-7480.log.1", "127.0.0.1-7480.log.5", "127.0.0.1-7480.log.12", "127.0.0.1-7480.log.20261230T101500Z", "127.0.0.1-7480.log.20261229T090000Z",
		"127.0.0.1-74801.log.1", "127.0.0.1-7480.log.0", "127.0.0.1-7480.log.01", "127.0.0.1-7480.log.tmp", "127.0.0.1-7480.log.20261299T000000Z"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := logs.Files(path)
	var want []string
	for _, s := range []string{".12", ".5", ".1", ".20261229T090000Z", ".20261230T101500Z", ""} {
		want = append(want, path+s)
	}
	if !slices.Equal(got, want) {
		t.Errorf("files\n%v\nwant\n%v", got, want)
	}
}

// A person at a terminal reads one plain line a record, never JSON.
func TestAtATerminalARecordIsOnePlainLine(t *testing.T) {
	logs.AsTerminal(t)
	var b bytes.Buffer
	l := logs.New(&b, "designer", "9.0.0")
	l.Info("serving on 127.0.0.1:5174", "url", "http://127.0.0.1:5174")
	l.Warn("a feature is on but cannot run; the rest serves", "problem", problem.Fail(problem.TypeFailed, "feature_needs_values", "the feature hear needs HEAR_URL"))
	want := "designer: serving on 127.0.0.1:5174\ndesigner: warning: a feature is on but cannot run; the rest serves; the feature hear needs HEAR_URL\n"
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}
}

// A rotation that cannot move the files opens the file again as it is, so the log goes on.
func TestALogFileGoesOnWhenItCannotRotate(t *testing.T) {
	defer logs.Rotation(50)()
	path := filepath.Join(t.TempDir(), "x.log")
	logs.FailRename(t, 1)
	f, err := logs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := strings.Repeat("x", 40) + "\n"
	if _, err := f.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(line)); err == nil {
		t.Fatal("a rotation that could not move the files said nothing")
	}
	if b, _ := os.ReadFile(path); string(b) != line+line {
		t.Fatalf("the file holds %q, want both records: none is lost", b)
	}
}

// A clock set back does not name a later file before an earlier one: a new name is a second after the newest there, so name order stays the order the files were closed in.
func TestARotationAfterTheClockWentBackSortsLast(t *testing.T) {
	defer logs.Rotation(50)()
	at := time.Date(2026, 12, 30, 10, 15, 0, 0, time.UTC)
	logs.Clock(t, func() time.Time { return at })
	path := filepath.Join(t.TempDir(), "x.log")
	f, err := logs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := strings.Repeat("x", 40) + "\n"
	for i := 0; i < 3; i++ {
		if i == 2 {
			at = at.Add(-time.Hour)
		}
		fmt.Fprintf(f, "%d%s", i, line[1:])
	}
	want := []string{path + ".20261230T101500Z", path + ".20261230T101501Z", path}
	if got := logs.Files(path); !slices.Equal(got, want) {
		t.Fatalf("files\n%v\nwant\n%v", got, want)
	}
	if b, _ := os.ReadFile(want[1]); !strings.HasPrefix(string(b), "1") {
		t.Errorf("%s holds %q, want the file closed after the clock went back", want[1], b)
	}
}

// A rotated name that cannot be checked, here one too long for the file system, fails the rotation at once, and the log goes on as it is.
func TestARotationFailsWhenItsNameCannotBeChecked(t *testing.T) {
	defer logs.Rotation(50)()
	path := filepath.Join(t.TempDir(), strings.Repeat("a", 240)+".log")
	f, err := logs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	line := strings.Repeat("x", 40) + "\n"
	if _, err := f.Write([]byte(line)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.Write([]byte(line)); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "cannot be rotated") {
			t.Fatalf("a rotation whose name is too long: %v, want it to fail", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the rotation hangs on a name it cannot check")
	}
	if b, _ := os.ReadFile(path); string(b) != line+line {
		t.Errorf("the file holds %q, want both records", b)
	}
}
