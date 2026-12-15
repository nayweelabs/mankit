// Package runner is the one port every app starts a process through: a
// Runner starts a Spec and hands back its Process. Local is the adapter that
// starts real processes (os/exec); runnertest.Fake is the one tests use,
// which records each Spec and answers from a script without starting
// anything.
//
// The rules the port keeps:
//   - A Spec names its program and each argument apart; nothing is read by a
//     shell unless the Spec itself starts one (sh -c).
//   - A Spec's Mode says where it runs: Group (the default) in a process
//     group of its own, Session in a session of its own with no controlling
//     terminal (so ssh asks an askpass helper, never the terminal), Terminal
//     in the caller's group, so it can read the terminal.
//   - Stop and the end of the context Start was given stop it the same way:
//     SIGINT, then SIGKILL after Grace, to the whole group (Group, Session),
//     so nothing it started outlives the stop, or to the process (Terminal).
//     On Windows a stop kills the process.
//   - A Stop after Wait returned does nothing and returns os.ErrProcessDone.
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
	Env     []string // its whole environment as KEY=value; nil is the caller's environment, an empty slice none at all
	Dir     string   // its working folder; "" is the caller's

	Stdin  io.Reader // nil reads nothing
	Stdout io.Writer // nil drops the output
	Stderr io.Writer // nil drops the output

	Mode  Mode          // where it runs; the zero value is Group
	Grace time.Duration // how long a stop waits between SIGINT and SIGKILL; 0 is DefaultGrace
}

// Mode is where a process runs; a stop of Group or Session ends the whole group.
type Mode int

const (
	Group    Mode = iota // a process group of its own, no terminal handover
	Terminal             // the caller's group and terminal (a prompt, an editor)
	Session              // a session of its own with no controlling terminal; the session id is its group id
)

// DefaultGrace is the time between SIGINT and SIGKILL of a stop when the Spec names none.
const DefaultGrace = 2 * time.Second

// Process is one started process.
type Process interface {
	// Pid is the process id the system gave it.
	Pid() int
	// Wait waits until it ends and its output is copied: nil for exit code 0, an *ExitError for another code.
	Wait() error
	// Stop stops it as the package rules say; after Wait returned it does nothing. Wait says how it ended.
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
