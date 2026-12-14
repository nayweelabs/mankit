package runner

import (
	"os"
	"os/exec"
)

// setMode leaves cmd as it is on Windows, which has no groups to signal.
func setMode(*exec.Cmd, Mode) {}

// stopGroup kills the process on Windows, which has no group to signal.
func stopGroup(pid int) (func(), error) {
	p, err := os.FindProcess(pid)
	if err != nil {
		return nil, err
	}
	return nil, p.Kill()
}

// stopOne kills cmd's process on Windows.
func stopOne(cmd *exec.Cmd) (func(), error) { return nil, cmd.Process.Kill() }
