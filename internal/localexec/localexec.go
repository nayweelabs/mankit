// Package localexec lets usercmd's Cmd build the *exec.Cmd that
// runner.Local starts, without a public way past the runner port.
package localexec

import (
	"context"
	"os/exec"
)

// Command builds the *exec.Cmd runner.Local starts for spec, a runner.Spec.
// The runner package sets it.
var Command func(ctx context.Context, spec any) (*exec.Cmd, error)
