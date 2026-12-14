//go:build !windows

package runner_test

import (
	"context"
	"syscall"
	"testing"

	"go.naywee.com/mankit/v5/runner"
)

func TestOnlyAGroupSpecGetsAGroupOfItsOwn(t *testing.T) {
	cases := map[string]struct {
		spec runner.Spec
		own  bool
	}{
		"group":               {runner.Spec{Group: true}, true},
		"terminal keeps ours": {runner.Spec{Group: true, Terminal: true}, false},
		"plain":               {runner.Spec{}, false},
	}
	for what, c := range cases {
		c.spec.Program, c.spec.Args = "sleep", []string{"5"}
		p, err := runner.Local{}.Start(context.Background(), c.spec)
		if err != nil {
			t.Fatal(err)
		}
		pgid, err := syscall.Getpgid(p.Pid())
		_ = p.Stop()
		_ = p.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if own := pgid == p.Pid(); own != c.own || (!own && pgid != syscall.Getpgrp()) {
			t.Errorf("%s: group %d, pid %d, ours %d", what, pgid, p.Pid(), syscall.Getpgrp())
		}
	}
}
