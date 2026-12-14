package runner

import (
	"context"
	"errors"
	"os/exec"
)

// Local is the adapter that starts real processes with os/exec.
type Local struct{}

// Start starts s as a real process.
func (Local) Start(ctx context.Context, s Spec) (Process, error) {
	cmd, err := Command(ctx, s)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &local{cmd: cmd, spec: s}, nil
}

// Command is the *exec.Cmd Local starts for s, for a caller that needs the
// exec.Cmd itself; prefer a Runner. The end of ctx stops it as Stop does.
func Command(ctx context.Context, s Spec) (*exec.Cmd, error) {
	if s.Program == "" {
		return nil, errors.New("runner: the spec names no program")
	}
	cmd := exec.CommandContext(ctx, s.Program, s.Args...)
	cmd.Env = s.Env
	cmd.Dir = s.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.Stdin, s.Stdout, s.Stderr
	if s.group() {
		inGroup(cmd, s.grace())
	}
	return cmd, nil
}

type local struct {
	cmd  *exec.Cmd
	spec Spec
}

func (p *local) Pid() int { return p.cmd.Process.Pid }

func (p *local) Wait() error {
	err := p.cmd.Wait()
	var e *exec.ExitError
	if errors.As(err, &e) {
		return &ExitError{Code: e.ExitCode(), Err: err}
	}
	return err
}

func (p *local) Stop() error {
	if p.spec.group() {
		return stopGroup(p.cmd.Process.Pid, p.spec.grace())
	}
	return stopOne(p.cmd, p.spec.grace())
}
