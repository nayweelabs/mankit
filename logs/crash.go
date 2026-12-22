package logs

import (
	"os"
	"runtime/debug"
)

// crashTo sends the report of a crash to f too, as the runtime says it: the process ends before its stderr is read.
func crashTo(f *os.File) error { return debug.SetCrashOutput(f, debug.CrashOptions{}) }
