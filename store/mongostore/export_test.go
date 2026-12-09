package mongostore

import "os"

// CrashAfter stops the next commit dead after its n-th write, before it commits; fired says whether it did, and ends the crash either way.
func CrashAfter(n int) (fired func() bool) {
	crashed.Store(false)
	crashAfter.Store(int64(n))
	return func() bool {
		crashAfter.Store(0)
		return crashed.Load()
	}
}

// ExitAfter ends this process with code 3 after the next commit's n-th write, as a process killed there would end, its transaction left open on the server.
func ExitAfter(n int) {
	onCrash = func() { os.Exit(3) }
	crashAfter.Store(int64(n))
}
