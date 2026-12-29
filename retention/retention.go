// Package retention chooses which whole files of a stream go, by age and by size (ADR-E10): every stream, logs and events, tells it only its files and its limits, and deletes them its own way.
package retention

import (
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"
)

// File is one whole file of a stream as the cleaner weighs it.
type File struct {
	Path string
	Size int64
	// Newest is when its newest record was written, the file's modification time: a write sets it, a rename keeps it, and it needs no file read.
	Newest time.Time
	Open   bool // being written: counted in the size, never deleted
}

// Limits are a stream's two caps, whichever is reached first: files whose newest record is older than Age go, then the oldest until the stream is at most Size bytes.
type Limits struct {
	Age  time.Duration
	Size int64
}

// Doomed is the files of a stream that go at now, oldest first: first every file older than lim.Age, then the oldest until what is left is at most lim.Size bytes, the open files counted too.
// An open file never goes, even when the open files alone are past the size.
func Doomed(files []File, lim Limits, now time.Time) []File {
	files = slices.Clone(files)
	slices.SortStableFunc(files, func(a, b File) int {
		if c := a.Newest.Compare(b.Newest); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
	var total int64
	for _, f := range files {
		total += f.Size
	}
	var out []File
	for _, f := range files {
		if f.Open {
			continue
		}
		if now.Sub(f.Newest) > lim.Age || total > lim.Size {
			out = append(out, f)
			total -= f.Size
		}
	}
	return out
}

// Clean deletes the Doomed files with remove, oldest first, and gives the paths it deleted; a file already gone counts as deleted, so two cleaners at once do no harm, and one that fails is said and the rest still go.
// A crash between two deletes leaves an extra old file, which the next Clean deletes.
func Clean(files []File, lim Limits, now time.Time, remove func(path string) error) ([]string, error) {
	var deleted []string
	var errs []error
	for _, f := range Doomed(files, lim, now) {
		if err := remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		deleted = append(deleted, f.Path)
	}
	return deleted, errors.Join(errs...)
}
