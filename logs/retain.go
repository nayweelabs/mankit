package logs

import (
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
	var files []retention.File
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		path := filepath.Join(dir, name)
		open := strings.HasSuffix(name, ".log") && writing(path)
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
		files = append(files, retention.File{Path: path, Size: info.Size(), Newest: info.ModTime(), Open: open})
	}
	return retention.Clean(files, lim, at, os.Remove)
}
