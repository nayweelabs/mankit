// Package forms names mankit's own file forms, each in its naywee form (contracts mankit/v4) and in the released form it is still read in (contracts apiversion/v2), so serve, the store and licenses share one list.
// mankit writes only the naywee forms. A server record, a queue ticket, a store journal and an unfinished mark in the released form are read and never rewritten: each lives only for its server or its change, and an app on mankit v4 may still read it.
// The queue's backend marker and an app's trial note are rewritten once; when the rewrite would not read back the same, the old file stays, is still read, and a warning says so.
package forms

import "go.naywee.com/mankit/v5/home"

// The forms mankit writes, and the released form each replaces.
const (
	Server         = "naywee/mankit/server/v2"
	ReleasedServer = home.ReleasedForms + "/mankit/server/v1"
	Queue          = "naywee/mankit/queue/v2"
	ReleasedQueue  = home.ReleasedForms + "/mankit/queue/v1"
	Store          = "naywee/mankit/store/v2"
	ReleasedStore  = home.ReleasedForms + "/mankit/store/v1"
	Trial          = "naywee/mankit/trial/v2"
	ReleasedTrial  = home.ReleasedForms + "/mankit/trial/v1"
)

// next is each released form's naywee form.
var next = map[string]string{ReleasedServer: Server, ReleasedQueue: Queue, ReleasedStore: Store, ReleasedTrial: Trial}

// Reads is whether a reader of form takes a file in apiVersion: form itself, or the released form it replaces.
func Reads(form, apiVersion string) bool {
	return apiVersion == form || next[apiVersion] == form
}

// Released is the released form form replaces; form itself when it replaces none.
func Released(form string) string {
	for old, n := range next {
		if n == form {
			return old
		}
	}
	return form
}

// Next is the naywee form of a released form; form itself when it is none.
func Next(form string) string {
	if n, ok := next[form]; ok {
		return n
	}
	return form
}
