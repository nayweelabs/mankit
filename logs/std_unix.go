//go:build unix

package logs

import (
	"bufio"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"go.naywee.com/mankit/v5/redact"
)

// maxLine is the most of one line the pipe holds before it is written; a secret cut by it may be written in part.
const maxLine = 1 << 20

// waitFor is the longest Close waits for the pipe to be read: a process started meanwhile keeps the pipe open as long as it runs.
const waitFor = 2 * time.Second

// std is the pipe the process's stdout and stderr write to, read a line at a time into the log file.
type std struct{ done chan struct{} }

// takeStd points stdout and stderr at a pipe whose every line goes to l without a secret.
func takeStd(l *File) (*std, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer w.Close()
	for _, fd := range []int{1, 2} {
		if err := unix.Dup2(int(w.Fd()), fd); err != nil {
			r.Close()
			return nil, err
		}
	}
	s := &std{done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer r.Close()
		in := bufio.NewReader(r)
		var line []byte
		for {
			chunk, err := in.ReadSlice('\n')
			line = append(line, chunk...)
			// A line past maxLine is written as far as it has come, so one without an end never grows without bound.
			if err != bufio.ErrBufferFull || len(line) >= maxLine {
				if text, ended := strings.CutSuffix(string(line), "\n"); len(line) > 0 {
					out := redact.String(text)
					if ended {
						out += "\n"
					}
					_, _ = l.Write([]byte(out))
				}
				line = line[:0]
			}
			if err != nil && err != bufio.ErrBufferFull {
				return
			}
		}
	}()
	return s, nil
}

// release points stdout and stderr at f itself, which ends the pipe once what is in it is read.
func (s *std) release(f *os.File) {
	for _, fd := range []int{1, 2} {
		_ = unix.Dup2(int(f.Fd()), fd)
	}
}

// wait returns once every line in the pipe is in the file, or after waitFor, as a process that took stdout or stderr from this one may hold the pipe open past its end.
func (s *std) wait() {
	select {
	case <-s.done:
	case <-time.After(waitFor):
	}
}
