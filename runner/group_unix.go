//go:build !windows

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// setMode starts cmd in a group (Group) or session (Session) of its own; a
// Terminal cmd stays in the caller's group.
func setMode(cmd *exec.Cmd, m Mode) {
	if m == Terminal {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if m == Session {
		cmd.SysProcAttr.Setsid = true
	} else {
		cmd.SysProcAttr.Setpgid = true
	}
}

// signal sends sig to a process or, for a negative pid, a group. A test
// replaces it to count the signals.
var signal = syscall.Kill

// stopGroup sends SIGINT to the group of pid and returns the SIGKILL to send
// after the grace. That SIGKILL still reaches children left in the group
// after the first process ended: a group id is not given out again while any
// of them lives.
func stopGroup(pid int) (func(), error) {
	if err := signal(-pid, syscall.SIGINT); errors.Is(err, syscall.ESRCH) {
		return nil, os.ErrProcessDone // the group has gone: nothing to kill later
	} else if err != nil {
		return nil, err
	}
	return func() { _ = signal(-pid, syscall.SIGKILL) }, nil
}

// stopOne sends SIGINT to cmd's process and returns the kill to send after
// the grace.
func stopOne(cmd *exec.Cmd) (func(), error) {
	err := signal(cmd.Process.Pid, syscall.SIGINT)
	return func() { _ = signal(cmd.Process.Pid, syscall.SIGKILL) }, err
}
