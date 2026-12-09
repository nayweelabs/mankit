package github

import (
	"context"
	"errors"
	"io"

	"go.naywee.com/mankit/v5/github/internal/rest"
	"go.naywee.com/mankit/v5/problem"
)

// Client is the port over GitHub's REST API; it implements every area interface.
type Client struct {
	rest  *rest.Client
	token TokenSource
}

var (
	_ Releases = (*Client)(nil)
	_ Repos    = (*Client)(nil)
	_ Accounts = (*Client)(nil)
)

// Open is a Client for c; a base URL that is neither https nor plain http to this machine is refused.
func Open(c Config) (*Client, error) {
	rc := rest.Config{API: c.API, Web: c.Web, HTTP: c.HTTP, Cache: c.Cache, CachePrefix: c.CachePrefix, MaxInFlight: c.MaxInFlight, Now: c.Now}
	if c.Token != nil {
		rc.Token = c.Token.Token
	}
	if c.OnMoved != nil {
		rc.OnMoved = func(old, new string) { c.OnMoved(Repo(old), Repo(new)) }
	}
	r, err := rest.New(rc)
	if err != nil {
		var p *problem.Problem
		if errors.As(err, &p) {
			return nil, &Failure{Problem: p}
		}
		return nil, &Failure{Problem: problem.Fail(problem.TypeRefused, "", "GitHub cannot be opened: "+err.Error())}
	}
	return &Client{rest: r, token: c.Token}, nil
}

// LatestRelease is the newest release that is neither a draft nor a prerelease.
func (c *Client) LatestRelease(ctx context.Context, r Repo) (Release, error) {
	rel, err := c.rest.Latest(ctx, string(r))
	if err != nil {
		return Release{}, c.fail(err, "the latest release of "+string(r))
	}
	return release(rel), nil
}

// Releases is at most max releases, newest first, drafts left out.
func (c *Client) Releases(ctx context.Context, r Repo, max int) ([]Release, error) {
	rels, err := c.rest.Releases(ctx, string(r), max)
	if err != nil {
		return nil, c.fail(err, "the releases of "+string(r))
	}
	out := make([]Release, len(rels))
	for i, rel := range rels {
		out[i] = release(rel)
	}
	return out, nil
}

// ReleaseByTag is the release tagged tag, with its Assets.
func (c *Client) ReleaseByTag(ctx context.Context, r Repo, tag string) (Release, error) {
	rel, err := c.rest.ReleaseByTag(ctx, string(r), tag)
	if err != nil {
		return Release{}, c.fail(err, "the release "+tag+" of "+string(r))
	}
	return release(rel), nil
}

// DownloadAsset writes the file name of release tag to w.
func (c *Client) DownloadAsset(ctx context.Context, r Repo, tag, name string, w io.Writer) error {
	if err := c.rest.Download(ctx, string(r), tag, name, w); err != nil {
		return c.fail(err, name+" in "+string(r)+" "+tag)
	}
	return nil
}

// Repo is what r is.
func (c *Client) Repo(ctx context.Context, r Repo) (RepoInfo, error) {
	got, err := c.rest.Repo(ctx, string(r))
	if err != nil {
		return RepoInfo{}, c.fail(err, string(r))
	}
	return RepoInfo{Name: Repo(got.FullName), DefaultBranch: got.DefaultBranch, Private: got.Private, Archived: got.Archived}, nil
}

// Tags is every tag of r, up to the page cap.
func (c *Client) Tags(ctx context.Context, r Repo) ([]Tag, error) {
	tags, err := c.rest.Tags(ctx, string(r))
	if err != nil {
		return nil, c.fail(err, "the tags of "+string(r))
	}
	out := make([]Tag, len(tags))
	for i, t := range tags {
		out[i] = Tag{Name: t.Name, SHA: t.Commit.SHA}
	}
	return out, nil
}

// WhoAmI is the account the token belongs to.
func (c *Client) WhoAmI(ctx context.Context) (Account, error) {
	u, err := c.rest.User(ctx)
	if err != nil {
		return Account{}, c.fail(err, "the token's account")
	}
	return Account(u), nil
}

// Limits is the rate limit GitHub last said for each resource, by name.
func (c *Client) Limits() []Limit {
	got := c.rest.Limits()
	out := make([]Limit, len(got))
	for i, l := range got {
		out[i] = Limit(l)
	}
	return out
}

func release(r rest.Release) Release {
	out := Release{Tag: r.Tag, URL: r.URL, Published: r.Published, Prerelease: r.Prerelease}
	for _, a := range r.Assets {
		out.Assets = append(out.Assets, Asset{Name: a.Name, Size: a.Size})
	}
	return out
}

// fail is the adapter's error as a Failure about what.
func (c *Client) fail(err error, what string) *Failure {
	var e *rest.Error
	if !errors.As(err, &e) {
		return Fault{Reason: ReasonFailed, What: what, Said: err.Error()}.Failure("")
	}
	switch e.Kind {
	case rest.Kept:
		var p *problem.Problem
		if errors.As(e.Cause, &p) {
			return &Failure{Problem: p}
		}
		return &Failure{Problem: problem.Fail(problem.TypeFailed, "", what+": "+e.Said)}
	case rest.Stopped:
		return &Failure{Problem: problem.Fail(problem.TypeFailed, "", what+": the call was stopped ("+e.Said+")")}
	}
	reasons := map[rest.Kind]string{
		rest.NotFound:    "",
		rest.Token:       ReasonToken,
		rest.NotAllowed:  ReasonNotAllowed,
		rest.RateLimited: ReasonRateLimited,
		rest.Offline:     ReasonOffline,
		rest.Failed:      ReasonFailed,
	}
	fix := ""
	if c.token != nil {
		fix = c.token.Fix()
	}
	return Fault{Reason: reasons[e.Kind], What: what, Said: e.Said, Until: e.Until, Need: e.Need, Token: e.Token, Seen: e.Seen}.Failure(fix)
}
