package retention_test

import (
	"errors"
	"io/fs"
	"slices"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/retention"
)

var day = 24 * time.Hour

// at is the test's now.
var at = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

// file is a closed file of size bytes whose newest record is age before at.
func file(path string, size int64, age time.Duration) retention.File {
	return retention.File{Path: path, Size: size, Newest: at.Add(-age)}
}

func paths(files []retention.File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

// Every file older than the age goes, oldest first, whatever their size, and a file just at the age stays.
func TestDoomedByAgeOldestFirst(t *testing.T) {
	files := []retention.File{file("c", 1, 91*day), file("a", 1, 200*day), file("keep", 1, 90*day), file("b", 1, 100*day)}
	got := paths(retention.Doomed(files, retention.Limits{Age: 90 * day, Size: 1 << 30}, at))
	if want := []string{"a", "b", "c"}; !slices.Equal(got, want) {
		t.Errorf("doomed %v, want %v", got, want)
	}
}

// Past the size, the oldest go until the stream is under it, the open file counted in the size.
func TestDoomedBySizeOldestFirst(t *testing.T) {
	files := []retention.File{file("new", 40, day), file("old", 40, 3*day), file("mid", 40, 2*day), {Path: "open", Size: 40, Newest: at, Open: true}}
	got := paths(retention.Doomed(files, retention.Limits{Age: 90 * day, Size: 100}, at))
	if want := []string{"old", "mid"}; !slices.Equal(got, want) {
		t.Errorf("doomed %v, want %v", got, want)
	}
}

// Age first, then size: what age took counts as gone before the size is weighed.
func TestDoomedByAgeThenSize(t *testing.T) {
	files := []retention.File{file("ancient", 100, 400*day), file("old", 30, 3*day), file("new", 30, day)}
	got := paths(retention.Doomed(files, retention.Limits{Age: 90 * day, Size: 40}, at))
	if want := []string{"ancient", "old"}; !slices.Equal(got, want) {
		t.Errorf("doomed %v, want %v", got, want)
	}
}

// The file being written never goes, though it is the oldest, past the age, and alone past the size.
func TestDoomedNeverTheOpenFile(t *testing.T) {
	files := []retention.File{{Path: "open", Size: 500, Newest: at.Add(-400 * day), Open: true}, file("closed", 10, day)}
	got := paths(retention.Doomed(files, retention.Limits{Age: 90 * day, Size: 100}, at))
	if want := []string{"closed"}; !slices.Equal(got, want) {
		t.Errorf("doomed %v, want %v", got, want)
	}
}

// Clean deletes the doomed files oldest first; one already gone counts as deleted, and one that fails is said while the rest still go.
func TestCleanDeletesOldestFirst(t *testing.T) {
	files := []retention.File{file("b", 1, 200*day), file("a", 1, 300*day), file("gone", 1, 250*day), file("stuck", 1, 220*day), file("new", 1, day)}
	var removed []string
	deleted, err := retention.Clean(files, retention.Limits{Age: 90 * day, Size: 1 << 30}, at, func(p string) error {
		removed = append(removed, p)
		switch p {
		case "gone":
			return fs.ErrNotExist
		case "stuck":
			return errors.New("busy")
		}
		return nil
	})
	if err == nil {
		t.Error("a delete that failed was not said")
	}
	if want := []string{"a", "gone", "stuck", "b"}; !slices.Equal(removed, want) {
		t.Errorf("removed %v, want %v", removed, want)
	}
	if want := []string{"a", "gone", "b"}; !slices.Equal(deleted, want) {
		t.Errorf("deleted %v, want %v", deleted, want)
	}
}
