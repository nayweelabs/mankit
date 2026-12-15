//go:build !windows

package runner_test

import (
	"bytes"
	"context"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
	"testing"

	"go.naywee.com/mankit/v5/runner"
)

func TestEachModeRunsWhereItSays(t *testing.T) {
	cases := map[runner.Mode]struct{ ownGroup, ownSession bool }{
		runner.Group:    {true, false},
		runner.Terminal: {false, false},
		runner.Session:  {true, true},
	}
	ourSid, _ := unix.Getsid(0)
	for mode, c := range cases {
		p, err := runner.Local{}.Start(context.Background(), runner.Spec{Program: "sleep", Args: []string{"5"}, Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		pgid, err := syscall.Getpgid(p.Pid())
		sid, serr := unix.Getsid(p.Pid())
		_ = p.Stop()
		_ = p.Wait()
		if err != nil || serr != nil {
			t.Fatal(err, serr)
		}
		if own := pgid == p.Pid(); own != c.ownGroup || (!own && pgid != syscall.Getpgrp()) {
			t.Errorf("mode %d: group %d, pid %d, ours %d", mode, pgid, p.Pid(), syscall.Getpgrp())
		}
		if own := sid == p.Pid(); own != c.ownSession || (!own && sid != ourSid) {
			t.Errorf("mode %d: session %d, pid %d, ours %d", mode, sid, p.Pid(), ourSid)
		}
	}
}

// TestASessionHasNoControllingTerminal opens /dev/tty, which fails in a process without one.
func TestASessionHasNoControllingTerminal(t *testing.T) {
	var out bytes.Buffer
	p, err := runner.Local{}.Start(context.Background(), runner.Spec{
		Program: "sh", Args: []string{"-c", "if ( : </dev/tty ) 2>/dev/null; then echo tty; else echo none; fi"},
		Stdout: &out, Mode: runner.Session,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "none" {
		t.Fatalf("a session process has a terminal: %q", got)
	}
}
