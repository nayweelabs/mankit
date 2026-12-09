// Package github is the one GitHub port every app reads GitHub through: small area interfaces, one *Client that implements them all, and one REST adapter behind it that alone knows GitHub's paths, headers, pages and statuses.
//
// The rules the adapter keeps:
//   - It speaks https only, to github.com, api.github.com, objects.githubusercontent.com, release-assets.githubusercontent.com and the hosts of Config.API and Config.Web; plain http only to a loopback API or Web host, as tests use.
//   - The token goes to the API host only: never to the web site, never to an asset host, and it is dropped on any redirect that leaves the API host.
//   - Without a token it takes the paths that need none: the latest release from the web site's redirect, which has no rate limit, and public assets from the web site.
//   - An API call times out after 20 seconds; a download runs as long as the caller's context allows. An API answer is read up to 16 MiB.
//   - Lists follow GitHub's Link pages, up to a page cap of ten pages per call: 1000 entries at 100 a page, 300 where GitHub gives 30 a page.
//   - At most Config.MaxInFlight API calls (8 by default) are in flight at once, across the whole Client; a download is not counted, so a long one holds up no call.
//   - A rate limit is said as a Failure with the time it lifts, never waited out; only a secondary limit that asks for 10 seconds or less is tried once more.
//   - Answers are kept by their ETag in the store scope the app hands in (Config.Cache), and a 304 is answered from there; callers never see one.
//   - A read of a renamed repository follows GitHub's redirect and tells the app the new name through Config.OnMoved; a write to one is never followed and fails as moved, with the new name.
//   - Writes send Config.WriteToken, reads Config.Token, so a read-only token and a write token stay apart; a write without a token is refused without asking GitHub.
//   - Fresh(ctx) reads past the kept answers: GitHub is asked without the ETag, and its answer kept anew.
//   - Searches have their own budget: once GitHub says none is left, a search is refused until it resets, without asking.
//   - Every failure is a *Failure: a *problem.Problem a program decides by (type and reason), whose detail ends with the fix.
//
// The port never stores a token: the app hands in its own TokenSource.
package github

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/github/internal/rest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

// Repo names a repository as owner/name; ParseRepo makes one.
type Repo string

var repoForm = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

var orgForm = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ParseOrg is s as an organization's (or user's) name, refusing anything with a slash, and . or .., which would leave the path it is put in.
func ParseOrg(s string) (string, error) {
	if !orgForm.MatchString(s) || s == "." || s == ".." {
		return "", &Failure{Problem: problem.Fail(problem.TypeRefused, "", "\""+s+"\" is not a GitHub organization; name it as it is on GitHub, without a slash")}
	}
	return s, nil
}

// ParseRepo is s as a Repo, refusing anything but owner/name, and a . or .. step, which would leave the path it is put in.
func ParseRepo(s string) (Repo, error) {
	owner, name, _ := strings.Cut(s, "/")
	if !repoForm.MatchString(s) || owner == "." || owner == ".." || name == "." || name == ".." {
		return "", &Failure{Problem: problem.Fail(problem.TypeRefused, "", "\""+s+"\" is not a GitHub repository; name it as owner/name")}
	}
	return Repo(s), nil
}

// TokenSource is the app's own token lookup; the port asks it on every call and never keeps the token.
type TokenSource interface {
	// Token is the token to send, or "" to call GitHub without one.
	Token(ctx context.Context) (string, error)
	// Fix is what a person does to give GitHub a token that works, in the app's own words, such as "nw-hubman token set".
	Fix() string
}

// Config is how Open makes a Client; its zero value reads public GitHub without a token and keeps nothing.
type Config struct {
	API string // https://api.github.com when empty
	Web string // https://github.com when empty
	// Token is nil for no token.
	Token TokenSource
	// WriteToken is the token writes send, so a read-only Token stays apart from it; nil writes with Token.
	WriteToken TokenSource
	// HTTP is the client calls go through; nil is the adapter's own. Its redirect check is always the adapter's.
	HTTP *http.Client
	// Cache is where answers are kept by their ETag; nil keeps nothing.
	// Keeping an answer takes the turn of the store thing CachePrefix starts with, so calls that keep answers write one at a time.
	Cache *store.Scope
	// CachePrefix is the key the kept answers sit under inside Cache; "github" when empty.
	CachePrefix store.Key
	// MaxInFlight is how many API calls may be in flight at once; 0 is 8. Downloads are not counted.
	MaxInFlight int
	// Now is the clock rate limits are reckoned by; nil is time.Now.
	Now func() time.Time
	// OnMoved hears that a read of old found the repository renamed to new, so the app can say where to change the name; nil hears nothing.
	OnMoved func(old, new Repo)
}

// Fresh is ctx whose reads ask GitHub past the kept answers: without the ETag, so the answer comes whole, and is kept anew.
func Fresh(ctx context.Context) context.Context { return rest.Fresh(ctx) }

// Releases reads a repository's releases and their files.
type Releases interface {
	// LatestRelease is the newest release that is neither a draft nor a prerelease; without a token only its Tag is filled when the web site answers.
	LatestRelease(ctx context.Context, r Repo) (Release, error)
	// Releases is at most max releases, newest first, drafts left out; max 0 or less is as many as the page cap reads.
	Releases(ctx context.Context, r Repo, max int) ([]Release, error)
	// ReleaseByTag is the release tagged tag, with its Assets.
	ReleaseByTag(ctx context.Context, r Repo, tag string) (Release, error)
	// DownloadAsset writes the file name of release tag to w.
	// When it fails, w may hold part of the file: write to a temporary file and rename it into place once whole (G-CODE-5).
	DownloadAsset(ctx context.Context, r Repo, tag, name string, w io.Writer) error
}

// Repos reads what a repository is.
type Repos interface {
	// Repo is what r is; it is also how an app asks whether its token can see r.
	Repo(ctx context.Context, r Repo) (RepoInfo, error)
	// Tags is every tag of r, up to the page cap.
	Tags(ctx context.Context, r Repo) ([]Tag, error)
}

// Accounts reads whose the token is.
type Accounts interface {
	// WhoAmI is the account the token belongs to; without a token it is refused/github_token, without asking GitHub.
	WhoAmI(ctx context.Context) (Account, error)
}

// Release is one published release.
type Release struct {
	Tag        string
	URL        string // its page on the web site
	Published  time.Time
	Prerelease bool
	Assets     []Asset
}

// Asset is one file of a release.
type Asset struct {
	Name string
	Size int64
}

// RepoInfo is what a repository is.
type RepoInfo struct {
	Name          Repo // its name now, which differs from the one asked for when it was renamed
	DefaultBranch string
	Private       bool
	Archived      bool
}

// Tag is one git tag and the commit it points at.
type Tag struct {
	Name string
	SHA  string
}

// Account is whose a token is.
type Account struct {
	Login       string
	Scopes      []string  // a classic token's scopes; a fine-grained token has none
	Expires     time.Time // zero when the token does not expire or GitHub does not say
	FineGrained bool
}

// Limit is GitHub's rate limit for one resource (core, search), as its last answer said.
type Limit struct {
	Resource  string
	Remaining int
	Reset     time.Time
}
