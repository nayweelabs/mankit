package github

import "go.naywee.com/mankit/v5/github/internal/fault"

// The reasons of the port's Problems; what each word means lives once, in contracts problem/v2's reason description.
const (
	ReasonToken       = fault.ReasonToken
	ReasonNotAllowed  = fault.ReasonNotAllowed
	ReasonRateLimited = fault.ReasonRateLimited
	ReasonMoved       = fault.ReasonMoved
	ReasonOffline     = fault.ReasonOffline
	ReasonFailed      = fault.ReasonFailed
	ReasonDuplicate   = fault.ReasonDuplicate
)

// Failure is every error the port gives: a *problem.Problem a program decides by (type and reason), whose detail ends with the fix, and the facts a program needs beyond it (Until, NewName, Need), never serialized.
// Its home is the port's internal fault package, so the REST adapter and githubtest's Fake say failures in one set of words.
// Its fields beyond the Problem:
//   - Until time.Time: rate_limited, when the limit lifts.
//   - NewName string: moved, the repository's new name as owner/name; github.Repo(f.NewName) is it as a Repo.
//   - Need []string: github_not_allowed, the permissions GitHub named, such as contents=read.
type Failure = fault.Failure
