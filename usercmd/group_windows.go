package usercmd

import "os/exec"

// stopGroup leaves the stop as it is on Windows: the end of the context kills the command.
func stopGroup(*exec.Cmd) {}
