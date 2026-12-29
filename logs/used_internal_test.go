package logs

import (
	"os"
	"path/filepath"
	"testing"
)

// A log file removed after its folder was read, as a Clean running at the same time removes one, counts nothing, and the rest is still counted; a name that is no log file counts nothing either.
func TestKeptLeavesOutAFileRemovedMeanwhile(t *testing.T) {
	dir := t.TempDir()
	for name, n := range map[string]int{"a.log": 10, "b.log": 5, "notes.txt": 20} {
		if err := os.WriteFile(filepath.Join(dir, name), make([]byte, n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "b.log")); err != nil {
		t.Fatal(err)
	}
	files := kept(dir, entries)
	if len(files) != 1 || files[0].Path != filepath.Join(dir, "a.log") || files[0].Size != 10 {
		t.Fatalf("kept = %+v, want a.log of 10 bytes only", files)
	}
}
