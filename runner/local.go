package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/internal/localexec"
)

func init() {
	localexec.Command = func(ctx context.Context, s any) (*exec.Cmd, error) {
		cmd, _, err := command(ctx, s.(Spec))
		return cmd, err
	}
}

// Local is the adapter that starts real processes with os/exec.
type Local struct{}

// Start starts s as a real process.
func (Local) Start(ctx context.Context, s Spec) (Process, error) {
	cmd, st, err := command(ctx, s)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &local{cmd: cmd, stop: st}, nil
}

// command is the *exec.Cmd for s: the end of ctx stops it as Stop does, and
// Wait returns at most a second after the grace, even when a child still
// holds its output open.
func command(ctx context.Context, s Spec) (*exec.Cmd, *stopper, error) {
	if s.Program == "" {
		return nil, nil, errors.New("runner: the spec names no program")
	}
	cmd := exec.CommandContext(ctx, s.Program, s.Args...)
	cmd.Env = s.Env
	cmd.Dir = s.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.Stdin, s.Stdout, s.Stderr
	setMode(cmd, s.Mode)
	st := &stopper{cmd: cmd, mode: s.Mode, grace: s.grace()}
	cmd.Cancel = st.stop
	cmd.WaitDelay = st.grace + time.Second
	return cmd, st, nil
}

// stopper is the one stop of a process, for Stop and the end of its context.
type stopper struct {
	cmd   *exec.Cmd
	mode  Mode
	grace time.Duration

	mu    sync.Mutex
	done  bool        // Wait returned: the process id may belong to another process now
	timer *time.Timer // the kill after the grace
}

func (s *stopper) stop() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return os.ErrProcessDone
	}
	var later func()
	var err error
	if s.mode == Terminal {
		later, err = stopOne(s.cmd)
	} else {
		later, err = stopGroup(s.cmd.Process.Pid)
	}
	if later != nil && s.timer == nil {
		s.timer = time.AfterFunc(s.grace, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if !s.done {
				later()
			}
		})
	}
	return err
}

// reaped records that Wait returned and disarms the kill after the grace.
func (s *stopper) reaped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done = true
	if s.timer != nil {
		s.timer.Stop()
	}
}

type local struct {
	cmd  *exec.Cmd
	stop *stopper
}

func (p *local) Pid() int { return p.cmd.Process.Pid }

func (p *local) Wait() error {
	err := p.cmd.Wait()
	p.stop.reaped()
	var e *exec.ExitError
	if errors.As(err, &e) {
		return &ExitError{Code: e.ExitCode(), Err: err}
	}
	return err
}

func (p *local) Stop() error { return p.stop.stop() }
