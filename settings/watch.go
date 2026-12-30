package settings

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"go.naywee.com/mankit/v5/problem"
)

// The quiet times of Door.Watch: a change is told once no new change came for WatchQuiet, and at most WatchLongest after the first change of a burst, however long the burst goes on.
const (
	WatchQuiet   = 250 * time.Millisecond
	WatchLongest = 2 * time.Second
)

// watchEvery is how often a watched file is looked at again, short beside WatchQuiet so a change is told soon after the quiet.
const watchEvery = 50 * time.Millisecond

// Watch is the door's watch of its config.yaml while the server runs, for serve.Site.Running: `site.Running = door.Watch(changed)`.
// It calls changed once per change of the file, from anywhere: a `config set` or `config apply`, a hand edit, the server's own writes; a file created or removed is a change too.
// A burst of writes is told once, WatchQuiet after its last write or WatchLongest after its first, whichever comes sooner. changed runs on the watch's own goroutine, one call at a time, so it must return quickly.
// mankit names no event: the app picks the one changed sends. The watch looks at the file's state (there, size, time and a sum of its text) every 50 ms, so it needs no file events from the system.
// A watch that cannot start, on a system without a config folder or a file it cannot look at, says so once in the server's log and returns; the server runs on. It stops when ctx ends.
func (d Door) Watch(changed func()) func(ctx context.Context, log *slog.Logger) {
	return func(ctx context.Context, log *slog.Logger) {
		w, err := d.watcher(changed, WatchQuiet, WatchLongest)
		if err != nil {
			log.Warn("the settings file is not watched, so a change to it is not told until the server starts again; the rest serves",
				"problem", problem.Fail(problem.TypeFailed, "", err.Error()))
			return
		}
		w.run(ctx, watchEvery)
	}
}

// watcher tells changed of each change of one file, a burst once: quiet after its last change, longest after its first.
type watcher struct {
	path           string
	changed        func()
	quiet, longest time.Duration
	seen           fileState
	first, last    time.Time // the burst not told yet; zero when there is none
}

// fileState is what the watch compares: whether the file is there, its size, its time and a sum of its text, so a write of the same size in the same tick of the clock is seen too.
// failed is a file that could not be looked at after the watch started: its own state, so its coming and going is a change.
type fileState struct {
	there, failed bool
	size, mod     int64
	sum           [sha256.Size]byte
}

// watcher is the watch of the door's config.yaml as it is now; an error when there is no config folder or the file cannot be looked at.
func (d Door) watcher(changed func(), quiet, longest time.Duration) (*watcher, error) {
	path, err := d.path()
	if err != nil {
		return nil, err
	}
	seen, err := stateOf(path)
	if err != nil {
		return nil, err
	}
	return &watcher{path: path, changed: changed, quiet: quiet, longest: longest, seen: seen}, nil
}

// stateOf is the state of the file at path; a missing file is not there, with no error.
func stateOf(path string) (fileState, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil // removed between the two looks
	}
	if err != nil {
		return fileState{}, err
	}
	return fileState{there: true, size: info.Size(), mod: info.ModTime().UnixNano(), sum: sha256.Sum256(b)}, nil
}

// run looks at the file every every until ctx ends.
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

// look looks at the file at now, and calls changed when a burst not told yet has been quiet for quiet, or began longest ago.
func (w *watcher) look(now time.Time) {
	s, err := stateOf(w.path)
	if err != nil {
		s = fileState{failed: true}
	}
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
	w.changed()
}
