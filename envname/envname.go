// Package envname is how an app's environment variable is named, the one home of the rule (Name),
// and reads one that was renamed: the new name first, else the old one with a one-line notice on stderr (G-STACK-20).
// A product uses Lookup for one release after the rename, then drops the old name.
package envname

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// Name is the environment variable of key for the product id: NW_{PRODUCT}_{KEY}, both in capitals with '.' and '-' as '_', such as NW_DESIGNER_THEME.
// settings.Variable and actor.SourceVariable name theirs here.
func Name(id, key string) string {
	upper := strings.NewReplacer(".", "_", "-", "_")
	return "NW_" + strings.ToUpper(upper.Replace(id)) + "_" + strings.ToUpper(upper.Replace(key))
}

// noticed holds the old names Lookup has already told the user about (keyed by
// the old name alone), so a variable read many times says it once.
var noticed sync.Map

// stderr is where Lookup's notice goes.
var stderr io.Writer = os.Stderr

// Lookup is the value of newName when it is set (even empty), else the value
// of oldName when that is set, else not found. The first time the old name
// answers, a one-line notice naming the new name goes to os.Stderr; a call that
// finds the new name, or neither, does not use up the notice.
func Lookup(newName, oldName string) (string, bool) {
	if v, ok := os.LookupEnv(newName); ok {
		return v, true
	}
	v, ok := os.LookupEnv(oldName)
	if ok {
		if _, seen := noticed.LoadOrStore(oldName, true); !seen {
			notify(stderr, newName, oldName)
		}
	}
	return v, ok
}

// LookupIn is Lookup with its own lookup function and notice writer, and a
// notice every time the old name answers.
func LookupIn(lookup func(string) (string, bool), notice io.Writer, newName, oldName string) (string, bool) {
	if v, ok := lookup(newName); ok {
		return v, true
	}
	v, ok := lookup(oldName)
	if ok {
		notify(notice, newName, oldName)
	}
	return v, ok
}

func notify(w io.Writer, newName, oldName string) {
	fmt.Fprintf(w, "%s is the old name of %s; set %s instead (the old name stops working in a later release)\n", oldName, newName, newName)
}
