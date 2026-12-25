package logs

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/home"
)

// A log file is rotated once it would pass rotateAt (G-STACK-8); a var only so a test can shorten it.
var rotateAt int64 = 10 << 20

// stampForm is the UTC time a rotated file was closed, the end of its name: <name>.<stamp>, such as 127.0.0.1-5174.log.20261230T101500Z, so names sort as times do.
const stampForm = "20060102T150405Z"

// now and renameFile are the clock and the rename a rotation uses; vars only so a test can set them.
var (
	now        = time.Now
	renameFile = os.Rename
)

// File is a log file in the app's logs folder, written as records come and rotated by size; only this user may read it. Logs are the one thing an app writes outside the store (ADR-S22).
type File struct {
	mu   sync.Mutex
	path string
	f    *os.File
	size int64
	std  *std // the process's stdout and stderr, written to the file without a secret; nil until TakeStd
	// rotated, when set, is started in its own goroutine after each rotation, such as the cleaner of the logs folder (Clean); it may log, as the file is not held then. A pointer keeps File comparable, as it was before (no major).
	rotated *func()
}

// Path is <logs folder of id>/<name>, such as the file a detached server of id logs to.
func Path(id, name string) (string, error) {
	dir, err := home.ProductLogs(id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// Open opens the log file at path to append to, making its folder this user's alone.
func Open(path string) (*File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &File{path: path}
	return l, l.open()
}

// openFile opens a log file; a var only so a test can make it fail.
var openFile = os.OpenFile

// open opens the file at its path; when it cannot, l.f stays nil and the next Write tries again.
func (l *File) open() error {
	f, err := openFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, info.Size()
	if l.std != nil {
		return crashTo(f)
	}
	return nil
}

// TakeStd makes what the process writes to its stdout and stderr go to this file, a line at a time without a secret (redact.String), the current file across every rotation, so what a detached server says before it logs, or not through its logger, lands there.
// A crash's report goes to the current file as the runtime says it too, as the process ends before it can be scrubbed; server logs scrubs it as it reads.
func (l *File) TakeStd() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.std != nil {
		return nil
	}
	if l.f == nil {
		if err := l.open(); err != nil {
			return err
		}
	}
	s, err := takeStd(l)
	if err != nil {
		return err
	}
	l.std = s
	return crashTo(l.f)
}

// OnRotate makes f run after each rotation, in its own goroutine, such as the cleaner of the logs folder (Clean).
func (l *File) OnRotate(f func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if f == nil {
		l.rotated = nil
		return
	}
	l.rotated = &f
}

// Name is the file's path.
func (l *File) Name() string { return l.path }

// OS is the open file itself, for a process started to write to it directly, such as a detached server's output before it logs.
func (l *File) OS() *os.File { return l.f }

// Write appends p, rotating first when p would take the file past its size; p is written even when the rotation fails, which it says.
func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var rotated error
	if l.f != nil && l.size > 0 && l.size+int64(len(p)) > rotateAt {
		if err := l.rotate(); err != nil {
			// Written all the same, to the file as it is, so a rotation that fails loses no record.
			rotated = fmt.Errorf("the log %s cannot be rotated: %w", l.path, err)
		} else if l.rotated != nil {
			go (*l.rotated)()
		}
	}
	// A file a rotation could not open again is opened now, so a write never goes to a closed file.
	if l.f == nil {
		if err := l.open(); err != nil {
			return 0, errors.Join(fmt.Errorf("the log %s cannot be opened: %w", l.path, err), rotated)
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, errors.Join(err, rotated)
}

// rotate renames the file to <name>.<the UTC time now> and starts it anew; when a step fails, the file is opened again as it is, so the log goes on, and when that fails too, l.f is nil for Write to open.
func (l *File) rotate() error {
	closed := l.f.Close()
	l.f = nil
	var moved error
	if closed == nil {
		var to string
		if to, moved = l.stamped(); moved == nil {
			moved = renameFile(l.path, to)
		}
	}
	return errors.Join(closed, moved, l.open())
}

// stamped is the name the file is rotated to: <name>.<the UTC time now>, or a second after the newest name already there when that is later, so a rotation never overwrites one and name order stays the order the files were closed in, a clock set back too.
// A name that cannot be checked, or one taken since the folder was read, is an error: the rotation fails, and the file goes on as it is.
func (l *File) stamped() (string, error) {
	at := now().UTC().Truncate(time.Second)
	base := filepath.Base(l.path)
	entries, err := os.ReadDir(filepath.Dir(l.path))
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if rotatedForm(base, e.Name()) != formStamped {
			continue
		}
		if t, _ := time.Parse(stampForm, e.Name()[len(base)+1:]); !t.Before(at) {
			at = t.Add(time.Second)
		}
	}
	p := l.path + "." + at.Format(stampForm)
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		if err == nil {
			err = fmt.Errorf("%s is there already", p)
		}
		return "", err
	}
	return p, nil
}

// Files is the log at path and the files rotated from it that are there, oldest first and path last, for a reader of the whole log.
// The files before mankit named them by time, <name>.1 (the newest) to <name>.<n>, are older than every named by time, so they come first, the highest number first.
func Files(path string) []string {
	var numbered, stamped []string
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch rotatedForm(filepath.Base(path), e.Name()) {
		case formNumbered:
			numbered = append(numbered, filepath.Join(filepath.Dir(path), e.Name()))
		case formStamped:
			stamped = append(stamped, filepath.Join(filepath.Dir(path), e.Name()))
		}
	}
	slices.SortFunc(numbered, func(a, b string) int { return cmp.Compare(number(b), number(a)) })
	slices.Sort(stamped)
	return append(append(numbered, stamped...), path)
}

// The forms a file name in the logs folder takes beside a log: none of its, its own rotated one named by number (before mankit named them by time) or by time.
const (
	formNone = iota
	formNumbered
	formStamped
)

// rotatedForm is which rotated file of the log named base name is, formNone when it is none of its.
func rotatedForm(base, name string) int {
	suffix, ok := strings.CutPrefix(name, base+".")
	switch {
	case !ok:
		return formNone
	case number(name) > 0 && strconv.Itoa(number(name)) == suffix:
		return formNumbered
	case len(suffix) == len(stampForm):
		if _, err := time.Parse(stampForm, suffix); err == nil {
			return formStamped
		}
	}
	return formNone
}

// number is the number a numbered rotated file's name ends with, 0 when it ends with none.
func number(name string) int {
	n, err := strconv.Atoi(name[strings.LastIndexByte(name, '.')+1:])
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// Close closes the file, once every line the process wrote to its stdout and stderr is in it; what it writes there after goes to the file as it is.
func (l *File) Close() error {
	l.mu.Lock()
	s := l.std
	l.std = nil
	if s != nil && l.f != nil {
		s.release(l.f)
	}
	l.mu.Unlock()
	if s != nil {
		s.wait()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
