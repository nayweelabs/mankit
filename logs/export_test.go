package logs

import (
	"errors"
	"io"
	"os"
	"time"
)

// Rotation sets the size a log file rotates at, for one test, and gives back the func that restores it.
func Rotation(at int64) (restore func()) {
	old := rotateAt
	rotateAt = at
	return func() { rotateAt = old }
}

// Clock makes a rotation take the time from at until the test ends.
func Clock(t interface{ Cleanup(func()) }, at func() time.Time) {
	was := now
	now = at
	t.Cleanup(func() { now = was })
}

// FailRename makes the next n renames of a rotation fail, until the test ends.
func FailRename(t interface{ Cleanup(func()) }, n int) {
	was := renameFile
	left := n
	renameFile = func(from, to string) error {
		if left > 0 {
			left--
			return errors.New("cannot rename, as the test asked")
		}
		return was(from, to)
	}
	t.Cleanup(func() { renameFile = was })
}

// AsTerminal makes every writer read as a terminal until the test ends.
func AsTerminal(t interface{ Cleanup(func()) }) {
	was := terminal
	terminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { terminal = was })
}

// FailOpen makes the next n opens of a log file fail, until the test ends.
func FailOpen(t interface{ Cleanup(func()) }, n int) {
	was := openFile
	left := n
	openFile = func(name string, flag int, perm os.FileMode) (*os.File, error) {
		if left > 0 {
			left--
			return nil, errors.New("cannot open, as the test asked")
		}
		return was(name, flag, perm)
	}
	t.Cleanup(func() { openFile = was })
}
