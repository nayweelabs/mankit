//go:build unix

package logs

import (
	"bufio"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"go.naywee.com/mankit/v5/redact"
)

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
		for {
			line, err := in.ReadString('\n')
			if text, ended := strings.CutSuffix(line, "\n"); line != "" {
				out := redact.String(text)
				if ended {
					out += "\n"
				}
				_, _ = l.Write([]byte(out))
			}
			if err != nil {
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

// wait returns once every line in the pipe is in the file.
func (s *std) wait() { <-s.done }
