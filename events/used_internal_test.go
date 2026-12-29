package events

import (
	"io/fs"
	"path"
	"testing"
	"testing/fstest"
)

// vanishing is a data folder in which gone names were removed after their folder was read, as a clean running at the same time removes them.
type vanishing struct {
	fstest.MapFS
	gone map[string]bool
}

func (v vanishing) ReadDir(name string) ([]fs.DirEntry, error) {
	if v.gone[name] {
		return nil, fs.ErrNotExist
	}
	entries, err := v.MapFS.ReadDir(name)
	for i, e := range entries {
		if v.gone[path.Join(name, e.Name())] {
			entries[i] = goneEntry{e}
		}
	}
	return entries, err
}

// goneEntry is a name read in its folder and removed before it is counted.
type goneEntry struct{ fs.DirEntry }

func (goneEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrNotExist }

// A segment or a day folder removed while the history is counted counts nothing, and the rest is still counted; a name that is no segment counts nothing either.
func TestHistoryUsedCountsNothingForWhatIsRemovedMeanwhile(t *testing.T) {
	data := vanishing{
		MapFS: fstest.MapFS{
			"events/2026-12-26/a-1.jsonl":      {Data: make([]byte, 100)},
			"events/2026-12-26/a-2.jsonl":      {Data: make([]byte, 7)},
			"events/2026-12-26/notes.txt":      {Data: make([]byte, 50)},
			"events/2026-12-26/.a-3.jsonl":     {Data: make([]byte, 60)},
			"events/2026-12-25/a-0-open.jsonl": {Data: make([]byte, 9)},
			"events/stray.jsonl":               {Data: make([]byte, 40)},
		},
		gone: map[string]bool{"events/2026-12-26/a-2.jsonl": true, "events/2026-12-25": true},
	}
	n, ok := historyUsed(data)
	if !ok || n != 100 {
		t.Fatalf("historyUsed = %d, %v, want 100, true", n, ok)
	}
	if _, ok := historyUsed(fstest.MapFS{}); ok {
		t.Fatal("a history folder not made yet is counted")
	}
}
