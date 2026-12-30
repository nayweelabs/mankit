package serve_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"
	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// The serve command: in the foreground, or detached with --detach.

// Success

func TestServeDetachesAndLeavesARecord(t *testing.T) {
	dir := machine(t)
	rec := detached(t)
	spec := rec["spec"].(map[string]any)
	if spec["detached"] != true || spec["name"] != "shop" {
		t.Fatalf("spec %v", spec)
	}
	log, _ := spec["log"].(string)
	if filepath.Base(log) != strings.NewReplacer(":", "-").Replace(addrOf(rec))+".log" {
		t.Fatalf("the log %q is not named for the address bound", log)
	}
	if _, err := os.Stat(log); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("records folder %v, %v; want 0700", info.Mode(), err)
	}
}

// The child marker has no fallback: the old names of the handshake do not make a run a detached child.
func TestServeTakesNoOldNameForTheDetachedChildMarker(t *testing.T) {
	machine(t)
	t.Setenv("MANKIT_SERVE_DETACHED", "1")
	t.Setenv("MANKIT_SERVE_LOG", filepath.Join(t.TempDir(), "old.log"))
	rec := detached(t)
	if rec["spec"].(map[string]any)["detached"] != true {
		t.Fatalf("spec %v: the old marker was honoured", rec["spec"])
	}
}

func TestServeInTheForegroundLeavesARecordUntilItStops(t *testing.T) {
	dir := machine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out := &syncBuffer{}
	r := root(nil)
	r.SetOut(out)
	r.SetArgs([]string{"serve"})
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()

	var addr string
	for addr == "" && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
		addr = servingAt(out.String())
	}
	if strings.Contains(out.String(), token) || strings.Contains(out.String(), "?token=") {
		t.Fatalf("the link went to a stream that is not a terminal: %q", out.String())
	}
	if !strings.Contains(out.String(), "e-designer server link "+addr) {
		t.Fatalf("it does not say where the link is: %q", out.String())
	}
	list, _ := answer(t, "mankit/v1/server-list.schema.json", "server", "list").Data.([]any)
	if len(list) != 1 || list[0].(map[string]any)["record"].(map[string]any)["spec"].(map[string]any)["detached"] != false {
		t.Fatalf("servers lists %v", list)
	}
	link := answer(t, "", "server", "link", addr).Data.(map[string]any)["url"].(string)
	resp, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if recs, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(recs) != 0 {
		t.Fatalf("the record outlived the server: %v", recs)
	}
}

func TestServeLogsEachBrokenFeatureAtStartAndServes(t *testing.T) {
	machine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out := &syncBuffer{}
	r := root(func(*cobra.Command) (serve.Site, error) {
		s := site(nil)
		s.Features = features.New([]features.Feature{{ID: "hear", Needs: []features.Value{{Name: "HEAR_URL", Purpose: "where changes go"}}}},
			features.Store{Off: func() ([]string, error) { return nil, nil }}).WithLookup(func(string) bool { return false })
		return s, nil
	})
	r.SetOut(out)
	r.SetErr(out)
	r.SetArgs([]string{"serve"})
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	for servingAt(out.String()) == "" && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(out.String(), "\n")
	var rec struct {
		SeverityText string
		Attributes   struct{ Problem problem.Problem }
	}
	if err := json.Unmarshal([]byte(first), &rec); err != nil || rec.SeverityText != "WARN" || rec.Attributes.Problem.Reason != features.ReasonNeedsValues ||
		!strings.Contains(rec.Attributes.Problem.Detail, "HEAR_URL (where changes go)") {
		t.Fatalf("the first record %q, want a WARN with the feature_needs_values Problem", first)
	}
	if err := contracts.Validate("problem/v2/problem.schema.json", mustJSON(t, rec.Attributes.Problem)); err != nil {
		t.Fatalf("the logged Problem is not problem/v2: %v", err)
	}
}

// startedRecords serves site in the foreground until it says where it serves, and gives its records, one a line, and how often Started ran.
func startedRecords(t *testing.T, s serve.Site) ([]string, int) {
	t.Helper()
	machine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	calls := 0
	if hook := s.Started; hook != nil {
		s.Started = func(log *slog.Logger) { calls++; hook(log) }
	}
	out := &syncBuffer{}
	r := root(func(*cobra.Command) (serve.Site, error) { return s, nil })
	r.SetOut(out)
	r.SetErr(out)
	r.SetArgs([]string{"serve"})
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	for servingAt(out.String()) == "" && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(out.String()), "\n"), calls
}

// A record's level and body.
type startedRecord struct{ SeverityText, Body string }

func TestServeHandsStartedItsLoggerOnceBeforeItServes(t *testing.T) {
	s := site(nil)
	s.Started = func(log *slog.Logger) { log.Warn("the folder is not on the project list") }
	lines, calls := startedRecords(t, s)
	if calls != 1 {
		t.Fatalf("Started ran %d times, want once", calls)
	}
	var first startedRecord
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || first.SeverityText != "WARN" || first.Body != "the folder is not on the project list" {
		t.Fatalf("the first record %q, want the hook's warning before serving on", lines[0])
	}
}

func TestServeWithoutStartedLogsServingOnFirst(t *testing.T) {
	lines, calls := startedRecords(t, site(nil))
	if calls != 0 || servingAt(lines[0]) == "" {
		t.Fatalf("Started ran %d times; the first record %q, want serving on", calls, lines[0])
	}
}

// A settings watch that cannot start, here with no config folder, says so once in the server's log, and the server serves on.
func TestServeRunsOnWhenTheSettingsWatchCannotStart(t *testing.T) {
	s := site(nil)
	s.Running = settings.Door{}.Watch(func() { t.Error("told a change of no file") })
	lines, _ := startedRecords(t, s)
	warned, serving := 0, false
	for _, line := range lines {
		var r startedRecord
		if json.Unmarshal([]byte(line), &r) == nil && r.SeverityText == "WARN" && strings.HasPrefix(r.Body, "the settings file cannot be watched") {
			warned++
		}
		serving = serving || servingAt(line) != ""
	}
	if warned != 1 || !serving {
		t.Fatalf("warned %d times, serving %v, want once and serving:\n%s", warned, serving, strings.Join(lines, "\n"))
	}
}

// Running runs once beside the server, and serve waits for it to stop before it returns, so nothing is left running.
func TestServeStopsRunningBeforeItReturns(t *testing.T) {
	s := site(nil)
	calls, stopped := 0, false
	s.Running = func(ctx context.Context, _ *slog.Logger) {
		calls++
		<-ctx.Done()
		stopped = true
	}
	startedRecords(t, s)
	if calls != 1 || !stopped {
		t.Fatalf("Running ran %d times, stopped %v, want once and stopped", calls, stopped)
	}
}

// A panic beside the server is logged once as an error, and the server still serves and stops well.
func TestServeServesOnWhenRunningPanics(t *testing.T) {
	s := site(nil)
	s.Running = func(context.Context, *slog.Logger) { panic("the watch broke") }
	lines, _ := startedRecords(t, s)
	failed, serving := 0, false
	for _, line := range lines {
		var r startedRecord
		if json.Unmarshal([]byte(line), &r) == nil && r.SeverityText == "ERROR" && strings.Contains(r.Body, "panic") {
			failed++
		}
		serving = serving || servingAt(line) != ""
	}
	if failed != 1 || !serving {
		t.Fatalf("logged the panic %d times, serving %v, want once and serving:\n%s", failed, serving, strings.Join(lines, "\n"))
	}
}

// The settings watch as Running tells one write from outside the server once.
func TestServeTellsAWriteToTheSettingsFileOnce(t *testing.T) {
	machine(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	told := make(chan struct{}, 8)
	s := site(nil)
	s.Running = settings.Door{Path: func() string { return path }}.Watch(func() { calls.Add(1); told <- struct{}{} })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out := &syncBuffer{}
	r := root(func(*cobra.Command) (serve.Site, error) { return s, nil })
	r.SetOut(out)
	r.SetErr(out)
	r.SetArgs([]string{"serve"})
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	for servingAt(out.String()) == "" && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.WriteFile(path, []byte("a: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the write was not told within 5 s")
	}
	time.Sleep(settings.WatchQuiet + 100*time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("told %d times, want once", n)
	}
}

// A detached server hands Started the logger of its file, so the warning is a record in the file and on GET /api/logs, once.
func TestADetachedServersStartedWarningReachesItsLogAndTheLogStream(t *testing.T) {
	const warn = "the folder is not on the project list"
	writeToken(t, machine(t), token)
	t.Setenv(startedWarnEnv, warn)
	rec := detached(t)
	path, _ := rec["spec"].(map[string]any)["log"].(string)
	var raw []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, _ = os.ReadFile(path); servingAt(string(raw)) != "" {
			break
		}
	}
	warned := func(lines []string) int {
		n := 0
		for _, line := range lines {
			var r startedRecord
			if json.Unmarshal([]byte(line), &r) == nil && r.SeverityText == "WARN" && r.Body == warn {
				n++
			}
		}
		return n
	}
	if n := warned(strings.Split(string(raw), "\n")); n != 1 {
		t.Fatalf("the log holds the warning as a record %d times, want once:\n%s", n, raw)
	}
	if _, data := replayed(t, addrOf(rec), "", nil); warned(data) != 1 {
		t.Fatalf("GET /api/logs sends the warning %d times, want once: %v", warned(data), data)
	}
}

// A detached server hands Logged the path of the file it logs to, the one its record names, named for the address it bound.
func TestADetachedServerHandsLoggedItsLogPath(t *testing.T) {
	const body = "the log path"
	writeToken(t, machine(t), token)
	t.Setenv(loggedEnv, body)
	rec := detached(t)
	path, _ := rec["spec"].(map[string]any)["log"].(string)
	if want := strings.TrimSuffix(serve.FileName(addrOf(rec)), ".json") + ".log"; filepath.Base(path) != want {
		t.Fatalf("the record names the log %q, want one named %q for the address bound", path, want)
	}
	var raw []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, _ = os.ReadFile(path); servingAt(string(raw)) != "" {
			break
		}
	}
	var handed []string
	for _, line := range strings.Split(string(raw), "\n") {
		var r struct {
			Body       string
			Attributes struct{ Path string }
		}
		if json.Unmarshal([]byte(line), &r) == nil && r.Body == body {
			handed = append(handed, r.Attributes.Path)
		}
	}
	if len(handed) != 1 || handed[0] != path {
		t.Fatalf("Logged was handed %q, want once the record's log %q:\n%s", handed, path, raw)
	}
}

// A server in the foreground logs to stdout, so Logged is handed no path: there is no file to read back.
func TestAForegroundServerHandsLoggedNoPath(t *testing.T) {
	s := site(nil)
	var handed []string
	s.Logged = func(_ *slog.Logger, path string) { handed = append(handed, path) }
	startedRecords(t, s)
	if len(handed) != 1 || handed[0] != "" {
		t.Fatalf("Logged was handed %q, want once \"\"", handed)
	}
}

// The log variable is the detached child's alone: a foreground server given it still logs to stdout, so Logged and its record name no file.
func TestAForegroundServerWithTheLogVariableSetNamesNoLog(t *testing.T) {
	machine(t)
	t.Setenv("NW_MANKIT_SERVE_LOG", filepath.Join(t.TempDir(), "given.log"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var handed []string
	out := &syncBuffer{}
	r := root(func(*cobra.Command) (serve.Site, error) {
		s := site(nil)
		s.Logged = func(_ *slog.Logger, path string) { handed = append(handed, path) }
		return s, nil
	})
	r.SetOut(out)
	r.SetErr(out)
	r.SetArgs([]string{"serve"})
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	for servingAt(out.String()) == "" && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	list, _ := answer(t, "mankit/v1/server-list.schema.json", "server", "list").Data.([]any)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("servers lists %v", list)
	}
	if spec := list[0].(map[string]any)["record"].(map[string]any)["spec"].(map[string]any); spec["log"] != nil {
		t.Fatalf("the record names the log %v, want none", spec["log"])
	}
	if len(handed) != 1 || handed[0] != "" {
		t.Fatalf("Logged was handed %q, want once \"\"", handed)
	}
}

func TestServeCallsLoggedBeforeStarted(t *testing.T) {
	s := site(nil)
	var calls []string
	s.Logged = func(*slog.Logger, string) { calls = append(calls, "Logged") }
	s.Started = func(*slog.Logger) { calls = append(calls, "Started") }
	startedRecords(t, s)
	if strings.Join(calls, " ") != "Logged Started" {
		t.Fatalf("called %q, want Logged then Started", calls)
	}
}

func TestServeEndsALongAnswerWhenItStops(t *testing.T) {
	machine(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	waiting := make(chan struct{})
	open := func(*cobra.Command) (serve.Site, error) {
		s := site(nil)
		s.Routes = append(s.Routes, serve.Route{Pattern: "GET /api/wait", Handler: func(w http.ResponseWriter, r *http.Request) {
			close(waiting)
			<-serve.Stopping(r)
			serve.Write(w, r, http.StatusOK, "Greeting", greeting{Text: "bye"})
		}})
		return s, nil
	}
	out := &syncBuffer{}
	r := root(open)
	r.SetOut(out)
	r.SetArgs([]string{"serve"})
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	var addr string
	for addr == "" && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
		addr = servingAt(out.String())
	}
	link, err := url.Parse(answer(t, "", "server", "link", addr).Data.(map[string]any)["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	reqCtx, reqCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer reqCancel()
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+addr+"/api/wait", nil)
	req.Header.Set("Authorization", "Bearer "+link.Query().Get("token"))
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		resp.Body.Close()
		status <- resp.StatusCode
	}()
	<-waiting
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("the server did not stop cleanly: %v", err)
	}
	if got := <-status; got != http.StatusOK {
		t.Fatalf("the long answer ended with status %d", got)
	}
}

// Contract

func TestServeDetachAnswersTheContractAskedFor(t *testing.T) {
	machine(t)
	e := answer(t, "", "serve", "--detach", "--contract", "v1")
	t.Cleanup(func() { _, _ = run(t, "server", "stop", "--all", "--yes") })
	if e.Source.Contract != "v1" || e.APIVersion != apiVersion {
		t.Fatalf("got %+v", e)
	}
}

func TestServeRefusesAContractItDoesNotAnswerBeforeItStarts(t *testing.T) {
	dir := machine(t)
	_, err := run(t, "serve", "--detach", "-o", "json", "--contract", "v9")
	var e *problem.Problem
	if !errors.As(err, &e) || e.Type != problem.TypeUnsupportedContract {
		t.Fatalf("got %v", err)
	}
	if recs, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(recs) != 0 {
		t.Fatalf("it started anyway: %v", recs)
	}
}

// Errors and exit codes

func TestServeRefusesToStartWithoutAValueTheAppCannotRunWithout(t *testing.T) {
	dir := machine(t)
	r := root(func(*cobra.Command) (serve.Site, error) {
		s := site(nil)
		s.Needs = []features.Value{{Name: "SHOP_DIR", Purpose: "where the shop lives"}}
		return s, nil
	})
	r.SetOut(&syncBuffer{})
	r.SetErr(&syncBuffer{})
	r.SetArgs([]string{"serve"})
	err := r.Execute()
	var e *problem.Problem
	if !errors.As(err, &e) || e.Type != problem.TypeFailed || e.Reason != serve.ReasonCoreNeedsValues || !strings.Contains(e.Detail, "SHOP_DIR (where the shop lives)") {
		t.Fatalf("got %v, want core_needs_values naming SHOP_DIR", err)
	}
	if recs, _ := filepath.Glob(filepath.Join(dir, "*.json")); len(recs) != 0 {
		t.Fatalf("it started anyway: %v", recs)
	}
}

func TestServeRefusesAnAddressOtherMachinesReach(t *testing.T) {
	machine(t)
	if _, err := run(t, "serve", "--addr", "0.0.0.0:0"); err == nil || !strings.Contains(err.Error(), "--allow-remote") {
		t.Fatalf("got %v", err)
	}
}

func TestServeDetachSaysWhyTheServerDidNotStart(t *testing.T) {
	machine(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, err := run(t, "serve", "--detach", "--addr", ln.Addr().String()); err == nil || !strings.Contains(err.Error(), "cannot listen") {
		t.Fatalf("got %v", err)
	}
}

func TestServeDetachStopsAtOnceOnARecordItCannotRead(t *testing.T) {
	dir := machine(t)
	bad := writeRecord(t, dir, "127.0.0.1:1", 0)
	start := time.Now()
	if _, err := run(t, "serve", "--detach"); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("it waited %s", time.Since(start))
	}
}

func TestServeRefusesATokenOthersCanReach(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, path string){
		"open to others": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("t\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(t *testing.T, path string) {
			real := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.WriteFile(real, []byte("t\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := machine(t)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "token")
			plant(t, path)
			for _, args := range [][]string{{"serve"}, {"server", "link"}} {
				if _, err := run(t, args...); err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("%v: got %v, want a refusal naming %s", args, err, path)
				}
			}
		})
	}
}

func TestCommandsRefusesAnAppItCannotServe(t *testing.T) {
	open := func(*cobra.Command) (serve.Site, error) { return serve.Site{}, nil }
	if _, err := (serve.App{ID: "designer", Version: "1.0.0"}).Commands(open, nil); err == nil {
		t.Fatal("an app without contracts got commands")
	}
	if _, err := app.Commands(open, nil); err == nil {
		t.Fatal("commands without confirm were made")
	}
}

// Asking

func TestServeNeverAsks(t *testing.T) {
	machine(t)
	// No terminal and no --yes: starting a server changes no served thing, so it asks nothing.
	if _, err := run(t, "serve", "--detach"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = run(t, "server", "stop", "--all", "--yes") })
}

// CLI and HTTP parity

func TestServeDetachAnswersLikeHTTP(t *testing.T) {
	dir := machine(t)
	out, err := run(t, "serve", "--detach", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = run(t, "server", "stop", "--all", "--yes") })
	// The record on disk is in its naywee form, whatever form the answer shows it in.
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 1 {
		t.Fatalf("records %v, want one", files)
	}
	if onDisk, _ := os.ReadFile(files[0]); contracts.Validate("mankit/v4/server.schema.json", onDisk) != nil {
		t.Fatalf("the record on disk is not naywee/mankit/server/v2:\n%s", onDisk)
	}
	var e serve.Envelope
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatal(err)
	}
	if e.Source != (serve.Source{Name: "shop", App: "designer", Version: "5.0.0", Contract: "v1"}) {
		t.Fatalf("ran %+v", e.Source)
	}
	raw, _ := json.Marshal(e.Data)
	if err := contracts.Validate("mankit/v1/server.schema.json", raw); err != nil {
		t.Fatal(err)
	}
}

// Help

func TestServeHelpNamesItsFlags(t *testing.T) {
	out := help(t, "serve")
	for _, want := range []string{"--detach", "--addr", "--host", "--allow-remote", "--output", "--contract"} {
		if !strings.Contains(out, want) {
			t.Errorf("serve --help has no %s:\n%s", want, out)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A detached server logs to its file in the app's logs folder (G-STACK-8), records in OpenTelemetry's log shape, and its record names the file.
func TestADetachedServerLogsToItsFileInTheLogsFolder(t *testing.T) {
	machine(t)
	rec := detached(t)
	path, _ := rec["spec"].(map[string]any)["log"].(string)
	folder, err := home.ProductLogs(home.Folder("designer"))
	if err != nil || filepath.Dir(path) != folder || !strings.HasSuffix(folder, "-dev") {
		t.Fatalf("the record's log %q is not in the logs folder %q (%v)", path, folder, err)
	}
	var raw []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if raw, _ = os.ReadFile(path); servingAt(string(raw)) != "" {
			break
		}
	}
	if got := servingAt(string(raw)); got != addrOf(rec) {
		t.Fatalf("the log says serving at %q, want %q:\n%s", got, addrOf(rec), raw)
	}
	if strings.Contains(string(raw), "token=") {
		t.Fatalf("the log holds the link:\n%s", raw)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the log's mode: %v, %v", info, err)
	}
}

// serve --detach prints the token's link only to a person at a terminal; elsewhere its table names the command that prints it.
func TestDetachPrintsTheLinkOnlyToATerminal(t *testing.T) {
	machine(t)
	out, err := run(t, "serve", "--detach")
	t.Cleanup(func() { _, _ = run(t, "server", "stop", "--all", "--yes") })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "token=") {
		t.Fatalf("the link went to a stream that is not a terminal:\n%s", out)
	}
	if !strings.Contains(out, "e-designer server link ") {
		t.Fatalf("it does not say which command prints the link:\n%s", out)
	}
}

// An app's name people read is its Title, and its ID when it gives none.
func TestAnAppsNameIsItsTitleElseItsID(t *testing.T) {
	if n := (serve.App{ID: "designer", Title: "Designer"}).Name(); n != "Designer" {
		t.Fatalf("Name = %q", n)
	}
	if n := (serve.App{ID: "designer"}).Name(); n != "designer" {
		t.Fatalf("Name = %q", n)
	}
}
