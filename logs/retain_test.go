package logs_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/retention"
)

// put writes a file of size bytes in dir whose newest record is at modTime.
func put(t *testing.T, dir, name string, size int, modTime time.Time) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, modTime, modTime); err != nil {
		t.Fatal(err)
	}
	return p
}

// Clean weighs the files of every server in the logs folder together, old numbered ones too, by their modification time:
// first those past the age, then the oldest until under the size, never the <name>.log a live server writes and never a file of another kind; a <name>.log no server writes goes like the rest.
func TestCleanDeletesOldLogFilesByAgeThenSizeOldestFirst(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	day := 24 * time.Hour
	a := "127.0.0.1-7480.log"
	b := "127.0.0.1-5174.log"
	ancientNumbered := put(t, dir, a+".2", 10, ago(120*day))
	oldNumbered := put(t, dir, a+".1", 10, ago(100*day))
	oldB := put(t, dir, b+".20261201T000000Z", 30, ago(29*day))
	midA := put(t, dir, a+".20261220T000000Z", 30, ago(10*day))
	newB := put(t, dir, b+".20261229T000000Z", 30, ago(day))
	openA := put(t, dir, a, 50, ago(400*day)) // a server that has not written for long still writes this one
	openB := put(t, dir, b, 10, now)
	dead := put(t, dir, "127.0.0.1-50123.log", 10, ago(200*day)) // left by a server gone, as port 0 leaves one each start
	writing := func(p string) bool { return p == openA || p == openB }
	other := put(t, dir, "notes.txt", 10, ago(400*day))
	if err := os.Mkdir(filepath.Join(dir, a+".20200101T000000Z"), 0o700); err != nil {
		t.Fatal(err)
	}

	deleted, err := logs.Clean(dir, retention.Limits{Age: 90 * day, Size: 100}, now, writing)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{dead, ancientNumbered, oldNumbered, oldB, midA}; !slices.Equal(deleted, want) {
		t.Errorf("deleted\n%v\nwant\n%v", deleted, want)
	}
	for _, p := range []string{newB, openA, openB, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
	// Under both limits now: a second run, as after a crash, deletes nothing more.
	if again, err := logs.Clean(dir, retention.Limits{Age: 90 * day, Size: 100}, now, writing); err != nil || len(again) != 0 {
		t.Errorf("a second clean deleted %v, %v", again, err)
	}
	if got, err := logs.Clean(filepath.Join(dir, "missing"), retention.Limits{}, now, writing); err != nil || got != nil {
		t.Errorf("a missing folder: %v, %v", got, err)
	}
}

// After each rotation the file runs what OnRotate gave it.
func TestOnRotateRunsAfterARotation(t *testing.T) {
	defer logs.Rotation(50)()
	path := filepath.Join(t.TempDir(), "x.log")
	f, err := logs.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ran := make(chan struct{}, 4)
	f.OnRotate(func() { ran <- struct{}{} })
	line := []byte("0123456789012345678901234567890123456789\n")
	f.Write(line)
	select {
	case <-ran:
		t.Fatal("ran with no rotation")
	default:
	}
	f.Write(line)
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("did not run after a rotation")
	}
}
