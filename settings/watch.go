package settings

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"runtime/debug"
	"time"

	"go.naywee.com/mankit/v5/problem"
)

// The quiet times of Door.Watch, so a burst of writes is told once and a long burst still soon.
const (
	WatchQuiet   = 250 * time.Millisecond
	WatchLongest = 2 * time.Second
)

// watchEvery is short beside WatchQuiet, so a change is told soon after the quiet.
const watchEvery = 50 * time.Millisecond

// Watch tells the app, through changed, of each change of its config.yaml while the server runs (serve.Site.Running), so its page needs no polling.
func (d Door) Watch(changed func()) func(ctx context.Context, log *slog.Logger) {
	if d.Path == nil {
		return func(_ context.Context, log *slog.Logger) {
			log.Warn("the settings file cannot be watched: the app's config door names no file; the rest serves")
		}
	}
	// The first state is taken here, before serve serves, so a write once it serves is always a change.
	w, err := d.watcher(changed, WatchQuiet, WatchLongest)
	return func(ctx context.Context, log *slog.Logger) {
		if err != nil {
			log.Warn("the settings file cannot be watched yet, so a change to it is told only once it can be; the rest serves",
				"problem", problem.Fail(problem.TypeFailed, "", err.Error()))
		}
		w.log = log
		w.run(ctx, watchEvery)
	}
}

// watcher tells changed of each change of the door's file, a burst once: quiet after its last change, longest after its first.
type watcher struct {
	door           Door
	changed        func()
	quiet, longest time.Duration
	seen           fileState
	first, last    time.Time    // zero while no burst waits to be told
	log            *slog.Logger // where a panic in changed is told; nil tells none
}

// fileState holds a sum of the text too, so a write of the same size in the same tick of the file's clock is seen.
type fileState struct {
	path          string
	there, failed bool
	size, mod     int64
	sum           [sha256.Size]byte
}

// watcher is the watch of the door's file as it is now, with why it cannot be looked at yet, if so: the watch keeps looking either way.
func (d Door) watcher(changed func(), quiet, longest time.Duration) (*watcher, error) {
	seen, err := d.state()
	return &watcher{door: d, changed: changed, quiet: quiet, longest: longest, seen: seen}, err
}

// state reads the path on each look, as the door's other methods do, so a moved file is followed; a missing file is not there, with no error.
func (d Door) state() (fileState, error) {
	path, err := d.path()
	if err != nil {
		return fileState{failed: true}, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{path: path}, nil
	}
	if err != nil {
		return fileState{path: path, failed: true}, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{path: path}, nil
	}
	if err != nil {
		return fileState{path: path, failed: true}, err
	}
	return fileState{path: path, there: true, size: info.Size(), mod: info.ModTime().UnixNano(), sum: sha256.Sum256(b)}, nil
}

func (w *watcher) run(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			w.look(now)
		}
	}
}

// look takes now from its caller, so a test steps the clock rather than sleeping.
func (w *watcher) look(now time.Time) {
	s, _ := w.door.state()
	if s != w.seen {
		w.seen = s
		if w.first.IsZero() {
			w.first = now
		}
		w.last = now
	}
	if w.first.IsZero() || (now.Sub(w.last) < w.quiet && now.Sub(w.first) < w.longest) {
		return
	}
	w.first, w.last = time.Time{}, time.Time{}
	w.tell()
}

// tell recovers a panic in the app's changed, so one bad call does not end the watch.
func (w *watcher) tell() {
	defer func() {
		if p := recover(); p != nil && w.log != nil {
			w.log.Error("telling the app of a settings change stopped on a panic; the watch goes on", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
		}
	}()
	w.changed()
}
