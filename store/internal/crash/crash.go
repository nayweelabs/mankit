// Package crash stops a change dead after its n-th write, as a process killed there would, for the tests of every store adapter; nothing but a test sets it.
package crash

import (
	"errors"
	"sync/atomic"
)

// Err is what a change stopped dead gives back; an adapter returns it as it is, putting nothing back, as a killed process would not.
var Err = errors.New("store: stopped dead after a write, as a test asked")

var (
	after  atomic.Int64
	fired  atomic.Bool
	onFire atomic.Pointer[func()]
)

// After stops the next change dead after its n-th write; stopped says whether it did, and ends the crash either way.
func After(n int) (stopped func() bool) {
	fired.Store(false)
	after.Store(int64(n))
	return func() bool {
		after.Store(0)
		return fired.Load()
	}
}

// Exit runs exit, which ends the process, where the next change's n-th write stops it.
func Exit(n int, exit func()) {
	onFire.Store(&exit)
	after.Store(int64(n))
}

// Counter counts one change's writes: step is called after each, and gives Err after the n-th one After or Exit asked for.
func Counter() (step func() error) {
	n := 0
	return func() error {
		n++
		if c := after.Load(); c > 0 && int64(n) == c {
			after.Store(0)
			fired.Store(true)
			if exit := onFire.Load(); exit != nil {
				(*exit)()
			}
			return Err
		}
		return nil
	}
}
