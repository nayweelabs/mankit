package serve

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/settings"
)

// A server takes retention.logs.* from its environment over its config.yaml, the defaults otherwise, and does not start on a value the key's Check refuses.
func TestLogLimitsComeFromTheConfigAndTheEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := App{ID: "acme"}
	lim, err := a.LogLimits()
	if err != nil || lim != (retention.Limits{Age: 90 * 24 * time.Hour, Size: 500 << 20}) {
		t.Fatalf("defaults %+v, %v; want 90 days and 500 MB", lim, err)
	}
	path := settings.Path(a.ID, "")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("retention.logs.days: 7\nretention.logs.size-mb: 20\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NW_ACME_RETENTION_LOGS_SIZE_MB", "40")
	if lim, err := a.LogLimits(); err != nil || lim != (retention.Limits{Age: 7 * 24 * time.Hour, Size: 40 << 20}) {
		t.Fatalf("set %+v, %v; want 7 days from the file and 40 MB from the environment", lim, err)
	}
	t.Setenv("NW_ACME_RETENTION_LOGS_DAYS", "0")
	if _, err := a.LogLimits(); !problem.Is(err, problem.TypeFailed) {
		t.Fatalf("a day count the key refuses: %v, want the config that cannot be read", err)
	}
}

// A config.yaml the limits cannot read is the config_unreadable Problem, its detail naming the file by its name, never by its absolute path: a value that is not a single one, and a file that cannot be read.
func TestAnUnreadableConfigNamesNoAbsolutePath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := App{ID: "acme"}
	path := settings.Path(a.ID, "")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, plant := range map[string]func() error{
		"a list":      func() error { return os.WriteFile(path, []byte("retention.logs.days: [7]\n"), 0o600) },
		"a directory": func() error { return os.Mkdir(path, 0o700) },
	} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := plant(); err != nil {
			t.Fatal(err)
		}
		_, err := a.LogLimits()
		var p *problem.Problem
		if !errors.As(err, &p) || p.Reason != ReasonConfigUnreadable || !strings.HasPrefix(p.Detail, "config.yaml") && !strings.Contains(p.Detail, " config.yaml: ") || strings.Contains(p.Detail, filepath.Dir(path)) {
			t.Errorf("%s: %#v (%v), want config_unreadable naming config.yaml and no folder", name, p, err)
		}
	}
}

// A server cleans its logs folder as it starts and then every cleanEvery, and stops cleaning when told.
func TestKeepLogsCleansAtStartAndOnTheHour(t *testing.T) {
	was := cleanEvery
	cleanEvery = 20 * time.Millisecond
	t.Cleanup(func() { cleanEvery = was })
	dir := t.TempDir()
	old := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ago := time.Now().Add(-200 * 24 * time.Hour)
		if err := os.Chtimes(p, ago, ago); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := old("127.0.0.1-7480.log.20260101T000000Z")
	f, err := logs.Open(filepath.Join(dir, "127.0.0.1-7480.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stop := keepLogs(slog.New(slog.NewTextHandler(io.Discard, nil)), f, retention.Limits{Age: 90 * 24 * time.Hour, Size: 1 << 30}, filepath.Join(dir, "servers"))
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("%s is kept past the age at the start", first)
	}
	later := old("127.0.0.1-7480.log.20260102T000000Z")
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(later); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is kept past the age: no clean ran on the tick", later)
		}
	}
	stop()
	last := old("127.0.0.1-7480.log.20260103T000000Z")
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(last); err != nil {
		t.Errorf("a clean ran after stop: %v", err)
	}
	if _, err := os.Stat(f.Name()); err != nil {
		t.Errorf("the file being written is gone: %v", err)
	}
}

// oldFile writes a file in dir whose newest record is 200 days old.
func oldFile(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ago := time.Now().Add(-200 * 24 * time.Hour)
	if err := os.Chtimes(p, ago, ago); err != nil {
		t.Fatal(err)
	}
	return p
}

// waitGone polls until path is gone, failing at a deadline with why.
func waitGone(t *testing.T, path, why string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s is kept past the age: %s", path, why)
		}
	}
}

// A server keeps the <name>.log of every live server, the one a server record names, and cleans a dead server's like any old file; after a rotation it cleans again.
func TestKeepLogsCleansDeadLogsAndAfterARotation(t *testing.T) {
	dir := t.TempDir()
	servers := filepath.Join(dir, "servers")
	if err := os.Mkdir(servers, 0o700); err != nil {
		t.Fatal(err)
	}
	other := oldFile(t, dir, "127.0.0.1-7481.log")
	dead := oldFile(t, dir, "127.0.0.1-50123.log")
	data, err := encode.JSON(record{APIVersion: recordAPIVersion(), Kind: recordKind, Metadata: recordMetadata{App: "acme", Addr: "127.0.0.1:7481", PID: 42}, Spec: recordSpec{Log: other}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(servers, fileName("127.0.0.1:7481")), data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := logs.Open(filepath.Join(dir, "127.0.0.1-7480.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stop := keepLogs(slog.New(slog.NewTextHandler(io.Discard, nil)), f, retention.Limits{Age: 90 * 24 * time.Hour, Size: 1 << 30}, servers)
	defer stop()
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Errorf("%s, which no server record names, is kept past the age", dead)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("the log a live server writes is gone: %v", err)
	}
	rotated := oldFile(t, dir, "127.0.0.1-7480.log.20260101T000000Z")
	// The hour is far off, so only the rotation these writes make can clean it.
	if _, err := f.Write(make([]byte, 10<<20)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("x\n")); err != nil {
		t.Fatal(err)
	}
	waitGone(t, rotated, "no clean ran after the rotation")
}

// stop waits for a clean under way.
func TestKeepLogsStopWaitsForACleanUnderWay(t *testing.T) {
	was, wasEvery := cleanLogs, cleanEvery
	t.Cleanup(func() { cleanLogs, cleanEvery = was, wasEvery })
	cleanEvery = 10 * time.Millisecond
	var calls, finished atomic.Int32
	held, release := make(chan struct{}), make(chan struct{})
	cleanLogs = func(dir string, lim retention.Limits, at time.Time, writing func(string) bool) ([]string, error) {
		// The clean at the start goes through; the first on a tick is held until the test lets it go.
		if calls.Add(1) == 2 {
			close(held)
			<-release
			finished.Store(1)
		}
		return nil, nil
	}
	dir := t.TempDir()
	f, err := logs.Open(filepath.Join(dir, "127.0.0.1-7480.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stop := keepLogs(slog.New(slog.NewTextHandler(io.Discard, nil)), f, retention.Limits{Age: time.Hour, Size: 1 << 30}, filepath.Join(dir, "servers"))
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("no clean ran on the tick")
	}
	stopped := make(chan struct{})
	go func() { stop(); close(stopped) }()
	close(release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop does not return")
	}
	if finished.Load() != 1 {
		t.Error("stop returned while a clean was under way")
	}
}
