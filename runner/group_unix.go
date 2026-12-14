//go:build !windows

package runner

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// inGroup starts cmd in a process group of its own and makes the end of its
// context stop the whole group, so nothing it started outlives a stop, even
// once its first process is gone.
func inGroup(cmd *exec.Cmd, grace time.Duration) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = grace + time.Second
	cmd.Cancel = func() error { return stopGroup(cmd.Process.Pid, grace) }
}

// stopGroup sends SIGINT to the group of pid, then SIGKILL after grace.
func stopGroup(pid int, grace time.Duration) error {
	err := syscall.Kill(-pid, syscall.SIGINT)
	time.AfterFunc(grace, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	return err
}

// stopOne sends SIGINT to cmd's process, then kills it after grace.
func stopOne(cmd *exec.Cmd, grace time.Duration) error {
	err := cmd.Process.Signal(os.Interrupt)
	time.AfterFunc(grace, func() { _ = cmd.Process.Kill() })
	return err
}
