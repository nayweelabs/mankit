//go:build !windows

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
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

// stopGroup sends SIGINT to the group of pid, then SIGKILL after grace. The
// SIGKILL still reaches children left in the group after the first process
// ended: a group id is not given out again while any of them lives.
func stopGroup(pid int, grace time.Duration) error {
	if err := syscall.Kill(-pid, syscall.SIGINT); errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone // the group has gone: nothing to kill later
	} else if err != nil {
		return err
	}
	time.AfterFunc(grace, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	return nil
}

// stopOne sends SIGINT to cmd's process, then kills it after grace.
func stopOne(cmd *exec.Cmd, grace time.Duration) error {
	err := cmd.Process.Signal(os.Interrupt)
	time.AfterFunc(grace, func() { _ = cmd.Process.Kill() })
	return err
}
