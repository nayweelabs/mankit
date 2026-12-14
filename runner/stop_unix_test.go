//go:build !windows

package runner

import (
	"context"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// TestNoKillAfterWait starts a process, stops it, lets it exit within the
// grace and waits past the grace: only the SIGINT is ever sent.
func TestNoKillAfterWait(t *testing.T) {
	var kills, ints atomic.Int32
	real := signal
	signal = func(pid int, sig syscall.Signal) error {
		if sig == syscall.SIGKILL {
			kills.Add(1)
		} else {
			ints.Add(1)
		}
		return real(pid, sig)
	}
	t.Cleanup(func() { signal = real })

	p, err := Local{}.Start(context.Background(), Spec{Program: "sleep", Args: []string{"5"}, Mode: Group, Grace: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	_ = p.Wait()
	time.Sleep(500 * time.Millisecond)
	if kills.Load() != 0 || ints.Load() != 1 {
		t.Fatalf("signals after Wait: %d SIGINT, %d SIGKILL; want 1 and 0", ints.Load(), kills.Load())
	}
}
