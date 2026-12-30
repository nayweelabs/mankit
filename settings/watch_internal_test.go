package settings

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// watched is a watch of a config.yaml in a folder of the test's own, with the real quiet times, and how often it told a change.
func watched(t *testing.T, text string) (*watcher, string, *int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if text != "" {
		write(t, path, text)
	}
	calls := new(int)
	w, err := Door{Path: func() string { return path }}.watcher(func() { *calls++ }, WatchQuiet, WatchLongest)
	if err != nil {
		t.Fatal(err)
	}
	return w, path, calls
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// at is the time ms milliseconds after a fixed start, so a test steps the watch's clock rather than sleeping.
func at(ms int) time.Time {
	return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC).Add(time.Duration(ms) * time.Millisecond)
}

func TestWatchTellsAWriteFromOutsideOnceAfterTheQuiet(t *testing.T) {
	w, path, calls := watched(t, "a: 1\n")
	write(t, path, "a: 2\n") // the same size, most likely in the same tick of the file's clock
	w.look(at(0))
	w.look(at(200))
	if *calls != 0 {
		t.Fatalf("told %d times before the quiet, want none", *calls)
	}
	w.look(at(250))
	w.look(at(1000))
	if *calls != 1 {
		t.Fatalf("told %d times, want once", *calls)
	}
}

func TestWatchTellsABurstOfWritesOnce(t *testing.T) {
	w, path, calls := watched(t, "a: 1\n")
	for i := range 5 {
		write(t, path, strings.Repeat("a", i+1)+": 1\n")
		w.look(at(i * 100))
	}
	w.look(at(400 + 249))
	if *calls != 0 {
		t.Fatalf("told %d times inside the burst, want none", *calls)
	}
	w.look(at(400 + 250))
	w.look(at(2000))
	if *calls != 1 {
		t.Fatalf("told %d times, want once", *calls)
	}
}

func TestWatchTellsABurstThatGoesOnAtTheLongest(t *testing.T) {
	w, path, calls := watched(t, "a: 1\n")
	for i := range 20 {
		write(t, path, strings.Repeat("a", i+1)+": 1\n")
		w.look(at(i * 100))
	}
	if *calls != 0 {
		t.Fatalf("told %d times before the longest, want none", *calls)
	}
	write(t, path, "b: 1\n")
	w.look(at(2000))
	if *calls != 1 {
		t.Fatalf("told %d times at the longest, want once", *calls)
	}
}

func TestWatchTellsAFileCreatedAndAFileRemoved(t *testing.T) {
	w, path, calls := watched(t, "")
	write(t, path, "a: 1\n")
	w.look(at(0))
	w.look(at(250))
	if *calls != 1 {
		t.Fatalf("a file created told %d times, want once", *calls)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w.look(at(1000))
	w.look(at(1250))
	if *calls != 2 {
		t.Fatalf("a file removed told %d times in all, want twice", *calls)
	}
}

func TestWatchTellsNothingWhileTheFileStaysAsItIs(t *testing.T) {
	w, _, calls := watched(t, "a: 1\n")
	for i := range 10 {
		w.look(at(i * 500))
	}
	if *calls != 0 {
		t.Fatalf("told %d times with no change, want none", *calls)
	}
}

// A watch with no config folder at start says so once, then keeps looking quietly until its context ends.
func TestWatchThatCannotStartSaysSoOnceAndKeepsLooking(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&out, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Door{Path: func() string { return "" }}.Watch(func() { t.Error("told a change of no file") })(ctx, log)
	}()
	time.Sleep(4 * watchEvery)
	select {
	case <-done:
		t.Fatal("the watch of no config folder returned before its context ended")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not stop when its context ended")
	}
	if lines := strings.Count(out.String(), "\n"); lines != 1 || !strings.Contains(out.String(), `"level":"WARN"`) {
		t.Fatalf("logged %q, want one warning", out.String())
	}
}

// A door that names no path can never get one, so its watch says so once and returns.
func TestWatchOfADoorWithNoPathSaysSoOnceAndReturns(t *testing.T) {
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		Door{}.Watch(func() { t.Error("told a change of no file") })(context.Background(), slog.New(slog.NewJSONHandler(&out, nil)))
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch of a door with no path did not return")
	}
	if lines := strings.Count(out.String(), "\n"); lines != 1 || !strings.Contains(out.String(), `"level":"WARN"`) {
		t.Fatalf("logged %q, want one warning", out.String())
	}
}

// A panic in the app's callback is logged with its stack, and the next change is still told.
func TestWatchGoesOnAfterTheCallbackPanics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	calls := 0
	w, err := Door{Path: func() string { return path }}.watcher(func() {
		calls++
		if calls == 1 {
			panic("the app broke")
		}
	}, WatchQuiet, WatchLongest)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w.log = slog.New(slog.NewJSONHandler(&out, nil))
	write(t, path, "a: 1\n")
	w.look(at(0))
	w.look(at(250))
	write(t, path, "a: 22\n")
	w.look(at(1000))
	w.look(at(1250))
	if calls != 2 {
		t.Fatalf("told %d times, want twice: the panic and the next change", calls)
	}
	if strings.Count(out.String(), `"level":"ERROR"`) != 1 || !strings.Contains(out.String(), `"stack":"goroutine`) {
		t.Fatalf("logged %q, want one error with its stack", out.String())
	}
}

func TestWatchTellsAConfigFolderThatAppearsLate(t *testing.T) {
	path, calls := "", 0
	w, err := Door{Path: func() string { return path }}.watcher(func() { calls++ }, WatchQuiet, WatchLongest)
	if err == nil {
		t.Fatal("a watch with no config folder gave no reason")
	}
	w.look(at(0))
	path = filepath.Join(t.TempDir(), "config.yaml")
	w.look(at(500))
	w.look(at(750))
	if calls != 1 {
		t.Fatalf("a config folder that appeared told %d times, want once", calls)
	}
	write(t, path, "a: 1\n")
	w.look(at(1000))
	w.look(at(1250))
	if calls != 2 {
		t.Fatalf("a file created in it told %d times in all, want twice", calls)
	}
}

func TestWatchTellsAPathThatMovesOnce(t *testing.T) {
	dir := t.TempDir()
	path, calls := filepath.Join(dir, "a.yaml"), 0
	write(t, path, "a: 1\n")
	write(t, filepath.Join(dir, "b.yaml"), "a: 1\n")
	w, err := Door{Path: func() string { return path }}.watcher(func() { calls++ }, WatchQuiet, WatchLongest)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "b.yaml")
	w.look(at(0))
	w.look(at(250))
	w.look(at(1000))
	if calls != 1 {
		t.Fatalf("a moved path told %d times, want once", calls)
	}
	write(t, path, "a: 2\n")
	w.look(at(1100))
	w.look(at(1350))
	if calls != 2 {
		t.Fatalf("a write to the new path told %d times in all, want twice", calls)
	}
}

func TestWatchRunsUntilItsContextEnds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	told := make(chan struct{}, 1)
	w, err := Door{Path: func() string { return path }}.watcher(func() { told <- struct{}{} }, time.Millisecond, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.run(ctx, time.Millisecond)
	}()
	write(t, path, "a: 1\n")
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the running watch did not tell a file created")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not stop when its context ended")
	}
}
