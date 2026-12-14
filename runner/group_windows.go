package runner

import (
	"os"
	"os/exec"
	"time"
)

// setMode leaves cmd as it is on Windows, which has no groups to signal.
func setMode(*exec.Cmd, Mode) {}

// stopGroup kills the process on Windows, which has no group to signal.
func stopGroup(pid int, _ time.Duration) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

// stopOne kills cmd's process on Windows.
func stopOne(cmd *exec.Cmd, _ time.Duration) error { return cmd.Process.Kill() }
