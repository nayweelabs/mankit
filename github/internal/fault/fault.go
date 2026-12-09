// Package fault is the one home of the GitHub port's failure words: the Failure every call gives, and the Fault the REST adapter or githubtest's Fake finds, which says it.
package fault

import (
	"errors"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/problem"
)

// The reasons of the port's Problems; what each word means lives once, in contracts problem/v2's reason description.
const (
	ReasonToken       = "github_token"
	ReasonNotAllowed  = "github_not_allowed"
	ReasonRateLimited = "rate_limited"
	ReasonMoved       = "moved"
	ReasonOffline     = "offline"
	ReasonFailed      = "github_failed"
)

// Failure is every error the port gives: a Problem a program decides by, and what a program needs beyond it, never serialized.
type Failure struct {
	*problem.Problem
	Until   time.Time // rate_limited: when the limit lifts
	NewName string    // moved: the repository's new name, as owner/name
	Need    []string  // github_not_allowed: the permissions GitHub named, such as contents=read
	stopped error     // the caller's context error, when it ended the call
}

func (f *Failure) Error() string { return f.Problem.Detail }

// Unwrap is the Problem, so problem.Is and serve's answers work on a Failure as on any Problem; and, when the caller's context ended the call, its error, so errors.Is(err, context.Canceled) holds.
func (f *Failure) Unwrap() []error {
	if f.stopped != nil {
		return []error{f.Problem, f.stopped}
	}
	return []error{f.Problem}
}

// Kind is how a call went wrong.
type Kind int

// The kinds of Fault.
const (
	NotFound Kind = iota + 1
	Token         // GitHub refused the token; with Fault.Token false, none was set
	Unread        // the app's TokenSource could not give the token
	NotAllowed
	RateLimited
	Moved
	Offline
	Failed
	Stopped // the caller's context ended the call
	Kept    // the cache could not be read or written
)

// The calls of the port, as a Fault names them.
const (
	LatestRelease = "LatestRelease"
	Releases      = "Releases"
	ReleaseByTag  = "ReleaseByTag"
	DownloadAsset = "DownloadAsset"
	Repo          = "Repo"
	Tags          = "Tags"
	WhoAmI        = "WhoAmI"
)

// Fault is one way a call to GitHub went wrong; Failure says it.
type Fault struct {
	Kind    Kind
	Call    string   // the port call, such as LatestRelease
	Args    []string // its arguments in order, such as the repository and the tag
	Said    string   // what GitHub, the network or the store said, never the token
	Until   time.Time
	NewName string
	Need    []string
	Token   bool  // a token was sent, which changes what a not found hints
	Seen    bool  // the repository itself was seen, so a not found hints nothing about access
	Cause   error // the store's error, for Kept; the context's, for Stopped
}

// What is what the call asked for, such as "the latest release of owner/name".
func (f Fault) What() string {
	arg := func(i int) string {
		if i < len(f.Args) {
			return f.Args[i]
		}
		return ""
	}
	switch f.Call {
	case LatestRelease:
		return "the latest release of " + arg(0)
	case Releases:
		return "the releases of " + arg(0)
	case ReleaseByTag:
		return "the release " + arg(1) + " of " + arg(0)
	case DownloadAsset:
		return arg(2) + " in " + arg(0) + " " + arg(1)
	case Repo:
		return arg(0)
	case Tags:
		return "the tags of " + arg(0)
	case WhoAmI:
		return "the token's account"
	}
	return strings.TrimSpace(f.Call + " " + strings.Join(f.Args, " "))
}

// Failure says f, its detail ending with the fix; fix is the TokenSource's, empty when there is none.
func (f Fault) Failure(fix string) *Failure {
	what := f.What()
	typ, reason, detail := problem.TypeFailed, "", ""
	switch f.Kind {
	case Token:
		typ, reason = problem.TypeRefused, ReasonToken
		if f.Token {
			detail = what + ": GitHub refused the token: it is wrong, expired or revoked" + said(f.Said) + then(fix, "give GitHub a token that works")
		} else {
			detail = what + ": no GitHub token is set" + said(f.Said) + then(fix, "set a GitHub token")
		}
	case Unread:
		typ, reason = problem.TypeRefused, ReasonToken
		detail = what + ": the GitHub token cannot be read" + said(f.Said) + then(fix, "give GitHub a token that works")
	case NotAllowed:
		typ, reason = problem.TypeRefused, ReasonNotAllowed
		detail = what + ": GitHub does not allow the token this" + said(f.Said)
		if len(f.Need) > 0 {
			detail += "; it needs " + strings.Join(f.Need, ", ")
		}
		detail += then(fix, "give the token the permission it needs")
	case RateLimited:
		typ, reason = problem.TypeRefused, ReasonRateLimited
		detail = what + ": GitHub's rate limit is reached; asked again after " + f.Until.Local().Format("15:04:05")
	case Moved:
		typ, reason = problem.TypeNotFound, ReasonMoved
		detail = what + ": the repository is now " + f.NewName + "; change its name where it is set"
	case Offline:
		reason = ReasonOffline
		detail = what + ": GitHub could not be reached" + said(f.Said) + "; check the network"
	case Failed:
		reason = ReasonFailed
		detail = what + ": GitHub answered" + said(f.Said) + "; try again later"
	case Stopped:
		return &Failure{Problem: problem.Fail(typ, "", what+": the call was stopped"+said(f.Said)), stopped: f.Cause}
	case Kept:
		var p *problem.Problem
		if f.Cause != nil && errors.As(f.Cause, &p) {
			return &Failure{Problem: p}
		}
		detail = what + ": " + f.Said
	default:
		typ = problem.TypeNotFound
		notFound := what + " was not found"
		if f.Call == Releases || f.Call == Tags { // What names a list
			notFound = what + " were not found"
		}
		switch {
		case f.Seen:
			detail = notFound
		case f.Token:
			detail = notFound + " with the token; check what it can see"
			if fix != "" {
				detail += ": " + fix
			}
		case fix != "":
			detail = notFound + "; if it is private, set a token: " + fix
		default:
			detail = notFound + "; if it is private, a GitHub token is needed"
		}
	}
	return &Failure{Problem: problem.Fail(typ, reason, detail), Until: f.Until, NewName: f.NewName, Need: f.Need}
}

func said(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

// then is the fix after a semicolon, or fallback when the app gave none; empty when both are.
func then(fix, fallback string) string {
	if fix == "" {
		fix = fallback
	}
	if fix == "" {
		return ""
	}
	return "; " + fix
}
