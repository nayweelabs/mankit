package prefs_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/prefs"
	"go.naywee.com/mankit/v5/serve"
	settingscli "go.naywee.com/mankit/v5/settings/cli"
)

// acme answers mankit/v5, the first set whose LocationList carries sizes.
var acme = serve.App{ID: "acme", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}

// listLocations is `acme location list -o json` in a home of the test's own, checked against contracts mankit/v5 location-list, by key.
func listLocations(t *testing.T) map[string]prefs.Location {
	t.Helper()
	return listLocationsOf(t, acme)
}

// listLocationsOf is listLocations as app answers it.
func listLocationsOf(t *testing.T, app serve.App) map[string]prefs.Location {
	t.Helper()
	config := filepath.Join(t.TempDir(), "config.yaml")
	root := &cobra.Command{Use: "acme"}
	settingscli.AddTo(root, app, nil, func() string { return config })
	o := prefs.Options{App: app, Config: func() string { return config }, Types: []ask.Type{ask.Delete}, Asker: prefs.Asker{Config: func() string { return config }}}
	if err := prefs.AddTo(root, o); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"location", "list", "-o", "json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if err := contracts.Validate("mankit/v5/location-list.schema.json", out.Bytes()); err != nil {
		t.Fatalf("not a mankit/v5 LocationList: %v\n%s", err, out.String())
	}
	var answer struct{ Data []prefs.Location }
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, len(answer.Data))
	byKey := map[string]prefs.Location{}
	for i, l := range answer.Data {
		keys[i] = l.Key
		byKey[l.Key] = l
	}
	if want := []string{"config", "data", "events", "logs"}; len(keys) != len(want) || keys[0] != want[0] || keys[1] != want[1] || keys[2] != want[2] || keys[3] != want[3] {
		t.Fatalf("rows %v, want %v", keys, want)
	}
	for _, k := range []string{"config", "data"} {
		if l := byKey[k]; l.UsedBytes != nil || l.CapBytes != nil {
			t.Errorf("%s carries sizes: %+v", k, l)
		}
	}
	return byKey
}

// writeBytes writes a file of n bytes at path, making its folders.
func writeBytes(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The events and logs rows count the files their clean governs, an events segment of a day folder and a log file, not another file beside them, and cap at the stream's retention size-mb << 20, as the environment sets it.
func TestLocationListCountsTheStreamsSpace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("NW_ACME_RETENTION_EVENTS_SIZE_MB", "30")
	t.Setenv("NW_ACME_RETENTION_LOGS_SIZE_MB", "40")
	locs := listLocations(t)
	if locs["events"].Path != filepath.Join(locs["data"].Path, "events") {
		t.Fatalf("events at %s, not in the data folder %s", locs["events"].Path, locs["data"].Path)
	}
	writeBytes(t, filepath.Join(locs["events"].Path, "2026-12-26", "a-1.jsonl"), 100)
	writeBytes(t, filepath.Join(locs["events"].Path, "2026-12-25", "a-0-open.jsonl"), 23)
	writeBytes(t, filepath.Join(locs["events"].Path, "2026-12-26", "notes.txt"), 500)
	writeBytes(t, filepath.Join(locs["logs"].Path, "127.0.0.1_7480.log"), 2048)
	writeBytes(t, filepath.Join(locs["logs"].Path, "notes.txt"), 500)
	locs = listLocations(t)
	for key, want := range map[string]struct{ used, cap int64 }{"events": {123, 30 << 20}, "logs": {2048, 40 << 20}} {
		l := locs[key]
		if l.UsedBytes == nil || *l.UsedBytes != want.used || l.CapBytes == nil || *l.CapBytes != want.cap {
			t.Errorf("%s = %+v, want used %d of %d", key, l, want.used, want.cap)
		}
	}
}

// A stream whose folder is not there yet has no usedBytes, still its cap, and the list is still answered.
func TestLocationListWithNoFolderHasNoUsedBytes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	locs := listLocations(t)
	for key, cap := range map[string]int64{"events": 200 << 20, "logs": 500 << 20} {
		l := locs[key]
		if _, err := os.Stat(l.Path); err == nil {
			t.Fatalf("%s is there: %s", key, l.Path)
		}
		if l.UsedBytes != nil || l.CapBytes == nil || *l.CapBytes != cap {
			t.Errorf("%s = %+v, want no usedBytes and cap %d", key, l, cap)
		}
	}
}

// A cap the app's config refuses, a size-mb under 10, leaves that row without capBytes, still with its usedBytes, and the list is still answered.
func TestLocationListWithARefusedCapHasNoCapBytes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("NW_ACME_RETENTION_EVENTS_SIZE_MB", "5")
	locs := listLocations(t)
	writeBytes(t, filepath.Join(locs["events"].Path, "2026-12-26", "a-1.jsonl"), 100)
	locs = listLocations(t)
	if l := locs["events"]; l.CapBytes != nil || l.UsedBytes == nil || *l.UsedBytes != 100 {
		t.Errorf("events = %+v, want used 100 and no capBytes", l)
	}
	if l := locs["logs"]; l.CapBytes == nil || *l.CapBytes != 500<<20 {
		t.Errorf("logs = %+v, want cap %d", l, 500<<20)
	}
}

// A contract on mankit/v6 answers mankit/v5's LocationList, sizes and all, as mankit/v6 holds only ConfigList.
func TestLocationListOnMankitV6IsV5s(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	v6 := serve.App{ID: "acme", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v6"}}}
	locs := listLocationsOf(t, v6)
	for _, key := range []string{"events", "logs"} {
		if l := locs[key]; l.CapBytes == nil {
			t.Errorf("%s = %+v, want its cap, as mankit/v5 answers it", key, l)
		}
	}
}
