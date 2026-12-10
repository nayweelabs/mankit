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
	ReasonDuplicate   = "duplicate"
)

// Failure is github.Failure; what it and its fields mean is written once, on that alias.
type Failure struct {
	*problem.Problem
	Until   time.Time
	NewName string
	Need    []string
	stopped error // the caller's context error, when it ended the call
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
	Stopped   // the caller's context ended the call
	Kept      // the cache could not be read or written
	Duplicate // a write would make what is already there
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
	OrgRepos      = "OrgRepos"
	Pulls         = "Pulls"
	Pull          = "Pull"
	Reviews       = "Reviews"
	SearchPulls   = "SearchPulls"
	Branches      = "Branches"
	Commits       = "Commits"
	Commit        = "Commit"
	Compare       = "Compare"
	Ref           = "Ref"
	Contents      = "Contents"
	Dir           = "Dir"
	Runs          = "Runs"
	Jobs          = "Jobs"
	CheckRuns     = "CheckRuns"
	Status        = "Status"
	Variable      = "Variable"
	OrgVariables  = "OrgVariables"
	Runners       = "Runners"
	RepoLabels    = "RepoLabels"
	Label         = "Label"
	PullLabels    = "PullLabels"
	CreateLabel   = "CreateLabel"
	EditLabel     = "EditLabel"
	AddLabel      = "AddLabel"
	RemoveLabel   = "RemoveLabel"
	Probe         = "Probe"
)

// lists are the calls whose What names many things, so a not found says "were".
var lists = map[string]bool{Releases: true, Tags: true, OrgRepos: true, Pulls: true, Reviews: true, SearchPulls: true, Branches: true, Commits: true, Runs: true, Jobs: true, CheckRuns: true, OrgVariables: true, Runners: true, RepoLabels: true, PullLabels: true}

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
	case OrgRepos:
		return "the repositories of " + arg(0)
	case Pulls:
		return "the pull requests of " + arg(0)
	case Pull:
		return "pull request " + arg(0) + "#" + arg(1)
	case Reviews:
		return "the reviews of " + arg(0) + "#" + arg(1)
	case SearchPulls:
		return "the pull requests found by \"" + arg(0) + "\""
	case Branches:
		return "the branches of " + arg(0)
	case Commits:
		return "the commits of " + arg(0) + " at " + at(arg(1))
	case Commit:
		return "commit " + arg(1) + " of " + arg(0)
	case Compare:
		return arg(1) + "..." + arg(2) + " in " + arg(0)
	case Ref:
		return arg(1) + " of " + arg(0)
	case Contents:
		return arg(1) + " of " + arg(0) + " at " + at(arg(2))
	case Dir:
		return "the folder " + arg(1) + " of " + arg(0) + " at " + at(arg(2))
	case Runs:
		return "the workflow runs of " + arg(0)
	case Jobs:
		return "the jobs of run " + arg(1) + " in " + arg(0)
	case CheckRuns:
		return "the check runs of " + arg(1) + " in " + arg(0)
	case Status:
		return "the status of " + arg(1) + " in " + arg(0)
	case Variable:
		return "the variable " + arg(1) + " of " + arg(0)
	case OrgVariables:
		return "the organization variables of " + arg(0)
	case Runners:
		return "the self-hosted runners of " + arg(0)
	case RepoLabels:
		return "the labels of " + arg(0)
	case Label:
		return "the label " + arg(1) + " of " + arg(0)
	case PullLabels:
		return "the labels of " + arg(0) + "#" + arg(1)
	case CreateLabel:
		return "the new label " + arg(1) + " in " + arg(0)
	case EditLabel:
		return "the label " + arg(1) + " of " + arg(0)
	case AddLabel:
		return "the label " + arg(2) + " for " + arg(0) + "#" + arg(1)
	case RemoveLabel:
		return "the label " + arg(2) + " on " + arg(0) + "#" + arg(1)
	case Probe:
		return "what the token may do in " + arg(0)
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
	case Duplicate:
		typ, reason = problem.TypeRefused, ReasonDuplicate
		detail = what + ": it is already there" + said(f.Said)
	case Kept:
		var p *problem.Problem
		if f.Cause != nil && errors.As(f.Cause, &p) {
			return &Failure{Problem: p}
		}
		detail = what + ": " + f.Said
	default:
		typ = problem.TypeNotFound
		notFound := what + " was not found"
		if lists[f.Call] {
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

// at is a ref as What names it; "" is the default branch.
func at(ref string) string {
	if ref == "" {
		return "the default branch"
	}
	return ref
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

// Unsafe is a refused Failure when s, the argument name going into a GitHub path, is empty or has an empty, . or .. step, which would leave the path it is put in; nil when it is safe.
func Unsafe(name, s string) *Failure {
	for _, step := range strings.Split(s, "/") {
		if step == "" || step == "." || step == ".." {
			return &Failure{Problem: problem.Fail(problem.TypeRefused, "", "\""+s+"\" is not a "+name+" GitHub can be asked for; it has an empty, . or .. step")}
		}
	}
	return nil
}

// UnsafeName is Unsafe for a name that goes into a GitHub path as one escaped step, such as a label: refused only when it is empty, . or ..
func UnsafeName(name, s string) *Failure {
	if s == "" || s == "." || s == ".." {
		return &Failure{Problem: problem.Fail(problem.TypeRefused, "", "\""+s+"\" is not a "+name+" GitHub can be asked for")}
	}
	return nil
}
