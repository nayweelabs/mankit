//go:build !windows

package usercmd

import (
	"os/exec"
	"syscall"
	"time"
)

// stopGrace is how long a stopped command has between SIGINT and SIGKILL.
var stopGrace = 2 * time.Second

// stopGroup starts cmd in a process group of its own and makes the end of
// its context stop the whole group: SIGINT, then SIGKILL after stopGrace,
// so nothing it started outlives a stop, even once the shell itself is gone.
// A command that takes over the terminal stays out of it: a group of its
// own could not read the terminal.
func stopGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = stopGrace + time.Second
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGINT)
		time.AfterFunc(stopGrace, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
		return nil
	}
}
