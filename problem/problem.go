// Package problem is a Problem, one thing that went wrong (contracts problem/v2), with the types a program decides by; it sits below everything that makes one, so the storage port and the server say what went wrong the same way.
package problem

import (
	"errors"
	"fmt"
	"strings"
)

// The types of a Problem, a few general words a program decides by, never by detail (problem/v2, G-STACK-15).
const (
	TypeRefused             = "refused"
	TypeFailed              = "failed"
	TypeNotFound            = "not_found"
	TypeUnsupportedContract = "unsupported_contract"
	TypeUnread              = "unread"
	TypeUndeclared          = "undeclared"
	TypeOld                 = "old"
)

// The apiVersion and kind every Problem carries (problem/v2), filled in where one is answered or logged; a contract on envelope/v2 answers it in its released form, ReleasedAPIVersion (problem/v1), and one on envelope/v4 in NextAPIVersion (problem/v3, problem/v2 with its markers), the same shape.
const (
	APIVersion         = "naywee/contracts/problem/v2"
	ReleasedAPIVersion = "elderlygate/contracts/problem/v1"
	NextAPIVersion     = "naywee/contracts/problem/v3"
	Kind               = "Problem"
)

// Problem is one thing that went wrong (contracts problem/v2); Fail makes one, and an answer fills in its apiVersion and kind.
type Problem struct {
	APIVersion string  `json:"apiVersion"`
	Kind       string  `json:"kind"`
	Type       string  `json:"type"`
	Title      string  `json:"title,omitempty"`
	Detail     string  `json:"detail"`
	Reason     string  `json:"reason,omitempty"`
	At         []Place `json:"at,omitempty"`
}

// Place is where a Problem points (problem/v2); a field it does not know is left empty.
type Place struct {
	File     string `json:"file,omitempty"`
	Document int    `json:"document,omitempty"`
	Line     int    `json:"line,omitempty"`
	Path     string `json:"path,omitempty"`
}

// Error is the detail as a person at a terminal reads it: after the first place's file and line when it names a line ("config.yaml:7: reason"), as an answer carries the detail bare beside its place.
func (p *Problem) Error() string {
	if len(p.At) == 0 || p.At[0].Line == 0 {
		return p.Detail
	}
	if p.At[0].File == "" {
		return fmt.Sprintf("line %d: %s", p.At[0].Line, p.Detail)
	}
	return fmt.Sprintf("%s:%d: %s", p.At[0].File, p.At[0].Line, p.Detail)
}

// Problems is several problems found at once, such as each one a refused write found: an answer carries each in its errors, and errors.As finds the first.
type Problems []*Problem

// Error is each problem on a line of its own.
func (ps Problems) Error() string {
	lines := make([]string, len(ps))
	for i, p := range ps {
		lines[i] = p.Error()
	}
	return strings.Join(lines, "\n")
}

func (ps Problems) Unwrap() []error {
	out := make([]error, len(ps))
	for i, p := range ps {
		out[i] = p
	}
	return out
}

// Fail is a Problem of typ, with reason when a program needs more than the type (empty for none), for an answer.
// problem/v2 requires a detail, so serve's Failure writes the type and reason as the detail when it is empty.
func Fail(typ, reason, detail string) *Problem {
	return &Problem{Type: typ, Reason: reason, Detail: detail}
}

// FailAt is Fail pointing at file, a key or a path, when it names one.
func FailAt(typ, reason, file, detail string) *Problem {
	p := Fail(typ, reason, detail)
	if file != "" {
		p.At = []Place{{File: file}}
	}
	return p
}

// Is reports whether err is, or wraps, a Problem of type typ.
func Is(err error, typ string) bool {
	var p *Problem
	return errors.As(err, &p) && p.Type == typ
}
