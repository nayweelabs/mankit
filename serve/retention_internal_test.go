package serve

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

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
	lim, err := a.logLimits()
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
	if lim, err := a.logLimits(); err != nil || lim != (retention.Limits{Age: 7 * 24 * time.Hour, Size: 40 << 20}) {
		t.Fatalf("set %+v, %v; want 7 days from the file and 40 MB from the environment", lim, err)
	}
	t.Setenv("NW_ACME_RETENTION_LOGS_DAYS", "0")
	if _, err := a.logLimits(); !problem.Is(err, problem.TypeFailed) {
		t.Fatalf("a day count the key refuses: %v, want the config that cannot be read", err)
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
	stop := keepLogs(slog.New(slog.NewTextHandler(io.Discard, nil)), f, retention.Limits{Age: 90 * 24 * time.Hour, Size: 1 << 30})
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
