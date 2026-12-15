// Package envname reads an environment variable that was renamed: the new
// name first, else the old one with a one-line notice on stderr (G-STACK-20).
// A product uses it for one release after the rename, then drops the old name.
package envname

import (
	"fmt"
	"io"
	"os"
	"sync"
)

// noticed holds the old names Lookup has already told the user about, so a
// variable read many times says it once.
var noticed sync.Map

// Lookup is the value of newName when it is set (even empty), else the value
// of oldName when that is set, else not found. The first time the old name
// answers, a one-line notice naming the new name goes to os.Stderr.
func Lookup(newName, oldName string) (string, bool) {
	var w io.Writer = io.Discard
	if _, seen := noticed.LoadOrStore(oldName, true); !seen {
		w = os.Stderr
	}
	return LookupIn(os.LookupEnv, w, newName, oldName)
}

// LookupIn is Lookup with its own lookup function and notice writer, and a
// notice every time the old name answers.
func LookupIn(lookup func(string) (string, bool), notice io.Writer, newName, oldName string) (string, bool) {
	if v, ok := lookup(newName); ok {
		return v, true
	}
	v, ok := lookup(oldName)
	if ok {
		fmt.Fprintf(notice, "%s is the old name of %s; set %s instead (the old name stops working in a later release)\n", oldName, newName, newName)
	}
	return v, ok
}
