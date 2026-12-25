package serve

import (
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
)

// A server takes retention.events.* as it takes the log ones, and does not start on a value the key's Check refuses.
func TestEventLimitsComeFromTheEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := App{ID: "acme"}
	if lim, err := a.eventLimits(); err != nil || lim != (retention.Limits{Age: 30 * 24 * time.Hour, Size: 200 << 20}) {
		t.Fatalf("defaults %+v, %v; want 30 days and 200 MB", lim, err)
	}
	t.Setenv("NW_ACME_RETENTION_EVENTS_DAYS", "3")
	if lim, err := a.eventLimits(); err != nil || lim.Age != 3*24*time.Hour {
		t.Fatalf("set %+v, %v; want 3 days from the environment", lim, err)
	}
	t.Setenv("NW_ACME_RETENTION_EVENTS_SIZE_MB", "9")
	if _, err := a.eventLimits(); !problem.Is(err, problem.TypeFailed) {
		t.Fatalf("a size the key refuses: %v, want the config that cannot be read", err)
	}
}

// keeper is a Part that records, and remembers what it was given and whether it was stopped.
type keeper struct {
	got     []Recording
	stopped bool
}

func (k *keeper) Record(rec Recording) func() {
	k.got = append(k.got, rec)
	return func() { k.stopped = true }
}

// A server starts every Recorder once, with the app's data folder, its event limits and the address it bound, and stops it as it stops.
func TestAServerStartsEveryRecorderWithItsDataFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	list := features.New([]features.Feature{{ID: "hear", Title: "Hear", Covers: "changes"}}, features.Store{
		Off:  func() ([]string, error) { return nil, nil },
		Keep: func(string, bool) error { return nil },
	})
	k := &keeper{}
	if err := list.Attach("hear", k); err != nil {
		t.Fatal(err)
	}
	a := App{ID: "acme", Version: "1.0.0"}
	stop, err := a.record(Site{Features: list}, slog.New(slog.NewTextHandler(io.Discard, nil)), "127.0.0.1:7001")
	if err != nil {
		t.Fatal(err)
	}
	if len(k.got) != 1 || k.got[0].Data == nil || k.got[0].Server != "127.0.0.1:7001" || k.got[0].Limits != (retention.Limits{Age: 30 * 24 * time.Hour, Size: 200 << 20}) {
		t.Fatalf("recorded with %+v", k.got)
	}
	if keys, err := k.got[0].Data.List(""); err != nil || slices.Contains(keys, "") {
		t.Fatalf("the data folder lists %v, %v", keys, err)
	}
	stop()
	if !k.stopped {
		t.Fatal("the recorder was not stopped")
	}
}
