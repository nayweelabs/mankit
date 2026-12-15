package store

import (
	"os"

	"go.naywee.com/mankit/v5/store/internal/crash"
)

// CrashAfter stops the next change dead after its n-th write; fired says whether it did, and ends the crash either way.
func CrashAfter(n int) (fired func() bool) { return crash.After(n) }

// ExitAfter ends this process with code 3 after the next change's n-th write, as a process killed there would end.
func ExitAfter(n int) { crash.Exit(n, func() { os.Exit(3) }) }

// BeforeReadBack runs fn once a change's writes are made and before they are read back, until the test ends.
func BeforeReadBack(t interface{ Cleanup(func()) }, fn func()) {
	beforeReadBack = fn
	t.Cleanup(func() { beforeReadBack = nil })
}
