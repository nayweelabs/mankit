// Package runner is the one port every app starts a process through: a
// Runner starts a Spec and hands back its Process. Local is the adapter that
// starts real processes (os/exec); runnertest.Fake is the one tests use,
// which records each Spec and answers from a script without starting
// anything.
//
// The rules the port keeps:
//   - A Spec names its program and each argument apart; nothing is read by a
//     shell unless the Spec itself starts one (sh -c).
//   - A Spec with Group and without Terminal runs in a process group of its
//     own: Stop, and the end of the context Start was given, stop the whole
//     group (SIGINT, then SIGKILL after Grace), so nothing it started outlives
//     the stop. On Windows a stop kills the process.
//   - A Terminal Spec stays in the caller's process group, so it can read the
//     terminal; the end of the context kills it.
//   - A process that ends with another code than 0 makes Wait return an
//     *ExitError with that code.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Runner starts processes.
type Runner interface {
	// Start starts s and returns at once; the end of ctx stops the process (see the package rules).
	Start(ctx context.Context, s Spec) (Process, error)
}

// Spec is one process to start.
type Spec struct {
	Program string   // the program: a name looked up in PATH, or a path
	Args    []string // its arguments, each one as it is, without the program
	Env     []string // its whole environment as KEY=value; nil is the caller's environment
	Dir     string   // its working folder; "" is the caller's

	Stdin  io.Reader // nil reads nothing
	Stdout io.Writer // nil drops the output
	Stderr io.Writer // nil drops the output

	Terminal bool          // it takes over the terminal (a prompt, an editor): it stays in the caller's group
	Group    bool          // it runs in a process group of its own, which a stop ends as a whole; ignored with Terminal
	Grace    time.Duration // how long a stop waits between SIGINT and SIGKILL; 0 is DefaultGrace
}

// DefaultGrace is the time between SIGINT and SIGKILL of a stop when the Spec names none.
const DefaultGrace = 2 * time.Second

// Process is one started process.
type Process interface {
	// Pid is the process id the system gave it.
	Pid() int
	// Wait waits until it ends and its output is copied: nil for exit code 0, an *ExitError for another code.
	Wait() error
	// Stop stops it: its group when the Spec has Group, SIGINT then SIGKILL after the grace. Wait says how it ended.
	Stop() error
}

// ExitError is a process that ended with a code other than 0, or by a signal (Code -1).
type ExitError struct {
	Code int
	Err  error // the adapter's own error, such as *exec.ExitError; nil from the fake
}

func (e *ExitError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit status %d", e.Code)
}

func (e *ExitError) Unwrap() error { return e.Err }

// Code is err's exit code: 0 for nil, the code of an *ExitError, else -1.
func Code(err error) int {
	if err == nil {
		return 0
	}
	var e *ExitError
	if errors.As(err, &e) {
		return e.Code
	}
	return -1
}

func (s Spec) grace() time.Duration {
	if s.Grace > 0 {
		return s.Grace
	}
	return DefaultGrace
}

// group is whether s runs in a process group of its own.
func (s Spec) group() bool { return s.Group && !s.Terminal }
