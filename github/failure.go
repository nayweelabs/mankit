package github

import (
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
	NewName Repo      // moved: the repository's new name
	Need    []string  // github_not_allowed: the permissions GitHub named, such as contents=read
}

func (f *Failure) Error() string { return f.Problem.Detail }

// Unwrap is the Problem, so problem.Is and serve's answers work on a Failure as on any Problem.
func (f *Failure) Unwrap() error { return f.Problem }

// Fault is one way a call to GitHub went wrong, as an adapter finds it; Failure says it, so the REST adapter and githubtest's Fake share one home for the words.
type Fault struct {
	Reason  string    // a Reason… word; empty is not found
	What    string    // what was asked, such as "the latest release of owner/name"
	Said    string    // what GitHub or the network said, never the token
	Until   time.Time // rate_limited
	NewName Repo      // moved
	Need    []string  // github_not_allowed
	Token   bool      // a token was sent, which changes what a not found hints
	Seen    bool      // the repository itself was seen, so a not found hints nothing about access
}

// Failure says f, its detail ending with the fix; fix is the TokenSource's, empty when there is none.
func (f Fault) Failure(fix string) *Failure {
	typ, detail := problem.TypeFailed, ""
	switch f.Reason {
	case ReasonToken:
		typ = problem.TypeRefused
		detail = f.What + ": GitHub refused the token: it is wrong, expired or revoked" + said(f.Said) + then(fix, "give GitHub a token that works")
	case ReasonNotAllowed:
		typ = problem.TypeRefused
		detail = f.What + ": GitHub does not allow the token this" + said(f.Said)
		if len(f.Need) > 0 {
			detail += "; it needs " + strings.Join(f.Need, ", ")
		}
		detail += then(fix, "give the token the permission it needs")
	case ReasonRateLimited:
		typ = problem.TypeRefused
		detail = f.What + ": GitHub's rate limit is reached; asked again after " + f.Until.Local().Format("15:04:05")
	case ReasonMoved:
		typ = problem.TypeNotFound
		detail = f.What + ": the repository is now " + string(f.NewName) + "; change its name where it is set"
	case ReasonOffline:
		detail = f.What + ": GitHub could not be reached" + said(f.Said) + "; check the network"
	case ReasonFailed:
		detail = f.What + ": GitHub answered" + said(f.Said) + "; try again later"
	default:
		typ = problem.TypeNotFound
		switch {
		case f.Seen:
			detail = f.What + " was not found"
		case f.Token:
			detail = f.What + " was not found with the token; check what it can see" + then(fix, "")
		case fix != "":
			detail = f.What + " was not found; if it is private, set a token: " + fix
		default:
			detail = f.What + " was not found; if it is private, a GitHub token is needed"
		}
	}
	return &Failure{Problem: problem.Fail(typ, f.Reason, detail), Until: f.Until, NewName: f.NewName, Need: f.Need}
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
