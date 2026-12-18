// Package forms names mankit's own file forms, so serve, the store and licenses share one list (contracts apiversion/v2).
// A file private to one app is written in its naywee form (contracts mankit/v4): the server record, a store journal, the trial note. One in the released form is read; only the trial note, the app's alone, is rewritten (licenses StartTrial).
// The queue's files and the store's unfinished mark are signals in a served folder that app versions share, so they keep their released forms until mankit's next major (ADR-S15); a naywee one an unreleased build wrote is read too.
package forms

import "go.naywee.com/mankit/v5/home"

// The forms of the files private to one app, and the released form each replaces.
const (
	Server         = "naywee/mankit/server/v2"
	ReleasedServer = home.ReleasedForms + "/mankit/server/v1"
	Store          = "naywee/mankit/store/v2" // a store journal's lines
	ReleasedStore  = home.ReleasedForms + "/mankit/store/v1"
	Trial          = "naywee/mankit/trial/v2"
	ReleasedTrial  = home.ReleasedForms + "/mankit/trial/v1"
)

// The license file's form, the two forms read beside it for good, never rewritten (contracts mankit/v5 license-file says why), and the form before them, refused with the way out (licenses Verify).
const (
	License         = "naywee/mankit/license/v4"
	PreviousLicense = "naywee/mankit/license/v3"
	ReleasedLicense = home.ReleasedForms + "/mankit/license/v2"
	RefusedLicense  = home.ReleasedForms + "/mankit/license/v1"
)

// The forms of the shared signal files: the queue's ticket and marker, the store's unfinished mark, and who made the last change in a turn.
const (
	Queue      = home.ReleasedForms + "/mankit/queue/v1"
	Mark       = ReleasedStore
	LastChange = "naywee/mankit/last-change/v1"
)

// next is each released form's naywee form, a private file's; shared is each naywee form an unreleased build wrote for a shared file, read as the shared form; signed is each form a license file was signed in before License, read as License as a signed file is never rewritten.
var (
	next   = map[string]string{ReleasedServer: Server, ReleasedStore: Store, ReleasedTrial: Trial}
	shared = map[string]string{"naywee/mankit/queue/v2": Queue, Store: Mark}
	signed = map[string]string{PreviousLicense: License, ReleasedLicense: License}
)

// Reads is whether a reader of form takes a file in apiVersion: form itself, the released form it replaces, for a shared file the naywee form an unreleased build wrote, or for a license a form it was signed in before.
func Reads(form, apiVersion string) bool {
	return apiVersion == form || next[apiVersion] == form || shared[apiVersion] == form || signed[apiVersion] == form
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

// Next is the naywee form of a released private form; form itself when it is none.
func Next(form string) string {
	if n, ok := next[form]; ok {
		return n
	}
	return form
}
