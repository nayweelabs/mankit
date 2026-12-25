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
	"strings"
	"testing"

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

// A log file is rotated by size and keeps its five newest before it (G-STACK-8), each this user's alone.
func TestALogFileRotatesAndKeepsFive(t *testing.T) {
	defer logs.Rotation(100, 5)()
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
	for i := 1; i <= 5; i++ {
		if _, err := os.Stat(fmt.Sprintf("%s.%d", path, i)); err != nil {
			t.Errorf("no %s.%d: %v", path, i, err)
		}
	}
	if _, err := os.Stat(path + ".6"); !os.IsNotExist(err) {
		t.Errorf("a sixth old file is kept")
	}
	now, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(now), "18 ") || len(now) > 100 {
		t.Errorf("the file now holds %q", now)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode().Perm())
	}
	if info, _ := os.Stat(filepath.Dir(path)); info.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v", info.Mode().Perm())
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
	defer logs.Rotation(50, 1)()
	path := filepath.Join(t.TempDir(), "x.log")
	if err := os.MkdirAll(filepath.Join(path+".1", "full"), 0o700); err != nil {
		t.Fatal(err)
	}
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
