package logs

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/retention"
)

// Clean deletes the old log files of the logs folder dir that lim no longer keeps (retention.Clean), the files of all its servers together, as the cap is the app's: whole files only, oldest first, and never a <name>.log that writing says a server writes.
// A <name>.log no server writes, left by a server gone, goes by age and size like a rotated file.
// It goes by each file's modification time, the time of its newest record, so it reads no file; a file already gone counts as deleted, and a crash leaves an extra old file the next Clean deletes.
func Clean(dir string, lim retention.Limits, at time.Time, writing func(path string) bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	files := kept(dir, entries)
	for i, f := range files {
		files[i].Open = strings.HasSuffix(f.Path, ".log") && writing(f.Path)
	}
	return retention.Clean(files, lim, at, os.Remove)
}

// Used is how many bytes the log files of the logs folder dir use, the files Clean governs; false when dir cannot be read, as one not made yet. A file removed while it is counted, as a Clean removes one, counts nothing.
func Used(dir string) (int64, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, false
	}
	var n int64
	for _, f := range kept(dir, entries) {
		n += f.Size
	}
	return n, true
}

// kept are the log files among entries, the logs folder dir read, that Clean governs: each <name>.log and its rotated files, with its size and modification time; one gone since the folder was read is left out.
func kept(dir string, entries []fs.DirEntry) []retention.File {
	var files []retention.File
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".log") {
			i := strings.LastIndex(name, ".log.")
			if i < 0 || rotatedForm(name[:i+len(".log")], name) == formNone {
				continue
			}
		}
		info, err := e.Info()
		if err != nil {
			continue // gone since the folder was read
		}
		files = append(files, retention.File{Path: filepath.Join(dir, name), Size: info.Size(), Newest: info.ModTime()})
	}
	return files
}
