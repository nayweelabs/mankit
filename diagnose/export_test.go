package diagnose

// FakeWSL makes the report's WSL check answer on, as /proc/version on WSL would; the returned func puts the real check back.
func FakeWSL(on bool) (restore func()) {
	real := wsl
	wsl = func() bool { return on }
	return func() { wsl = real }
}
