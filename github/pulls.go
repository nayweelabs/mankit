package github

import (
	"context"
	"strconv"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/github/internal/fault"
	"go.naywee.com/mankit/v5/github/internal/rest"
)

// Pulls reads pull requests: a repository's, one with its reviews, and those a search finds.
type Pulls interface {
	// Pulls is r's pull requests f asks for, newest first, up to the page cap (1000).
	Pulls(ctx context.Context, r Repo, f PullFilter) ([]Pull, error)
	// Pull is r's pull request n, with what GitHub reckons for one pull request alone: its size and mergeability.
	Pull(ctx context.Context, r Repo, n int) (Pull, error)
	// Reviews is every review of r's pull request n, oldest first.
	Reviews(ctx context.Context, r Repo, n int) ([]Review, error)
	// SearchPulls is the pull requests s finds, in its order; never kept.
	// Searches have their own rate limit: once GitHub says none is left, it is refused/rate_limited until it resets, without asking.
	SearchPulls(ctx context.Context, s PullSearch) (Found, error)
}

// PullSearch is what SearchPulls asks GitHub's search.
type PullSearch struct {
	Q     string // GitHub's search words; is:pr is added
	Sort  string // GitHub's sort word, such as created or updated; empty is GitHub's best match
	Order string // desc when empty, or asc; GitHub reads it only with Sort
	Max   int    // at most this many; 0 or less is all GitHub gives, up to the page cap
}

// PullFilter is which pull requests Pulls lists; its zero value is every open one.
type PullFilter struct {
	State string    // open when empty, closed or all
	Head  string    // only those whose head is this branch, in the repository's owner's account
	Base  string    // only those that merge into this branch
	Since time.Time // only those updated since: the list is read newest updated first and stops at the first older one
	Max   int       // at most this many; 0 or less is the page cap
}

// Pull is one pull request; Files, Additions, Deletions and Mergeable are filled by Pull alone.
type Pull struct {
	Repo      Repo // its repository's name now, which differs from the one asked for when it was renamed
	Number    int
	Title     string
	Body      string
	URL       string // its page on the web site
	Author    string
	State     string // open or closed
	Draft     bool
	Merged    bool
	Labels    []string
	Head      string // its branch; empty from a search
	HeadSHA   string
	HeadRepo  Repo // the repository its branch is in, which differs for a fork
	Base      string
	Created   time.Time
	Updated   time.Time
	Closed    time.Time
	MergedAt  time.Time
	MergeSHA  string
	Files     int
	Additions int
	Deletions int
	Mergeable string // GitHub's mergeable_state, such as clean, dirty, blocked, behind, unstable or unknown
}

// Review is one review of a pull request.
type Review struct {
	Author    string
	State     string // GitHub's word, such as APPROVED, CHANGES_REQUESTED, COMMENTED or DISMISSED
	Submitted time.Time
}

// Found is what a search found: at most the pull requests asked for, of Total; Incomplete when GitHub says it stopped short.
type Found struct {
	Pulls      []Pull
	Total      int
	Incomplete bool
}

// Pulls is r's pull requests f asks for, newest first.
func (c *Client) Pulls(ctx context.Context, r Repo, f PullFilter) ([]Pull, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Pulls(ctx, string(r), rest.PullFilter(f))
	if err != nil {
		return nil, c.fail(err, fault.Pulls, string(r))
	}
	out := make([]Pull, len(got))
	for i, p := range got {
		out[i] = pull(r, p)
	}
	return out, nil
}

// Pull is r's pull request n, with its size and mergeability.
func (c *Client) Pull(ctx context.Context, r Repo, n int) (Pull, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return Pull{}, err
	}
	got, err := c.rest.Pull(ctx, string(r), n)
	if err != nil {
		return Pull{}, c.fail(err, fault.Pull, string(r), strconv.Itoa(n))
	}
	return pull(r, got), nil
}

// Reviews is every review of r's pull request n, oldest first.
func (c *Client) Reviews(ctx context.Context, r Repo, n int) ([]Review, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Reviews(ctx, string(r), n)
	if err != nil {
		return nil, c.fail(err, fault.Reviews, string(r), strconv.Itoa(n))
	}
	out := make([]Review, len(got))
	for i, v := range got {
		out[i] = Review{Author: v.User.Login, State: v.State, Submitted: v.Submitted}
	}
	return out, nil
}

// SearchPulls is the pull requests s finds, in its order.
func (c *Client) SearchPulls(ctx context.Context, s PullSearch) (Found, error) {
	got, err := c.rest.Search(ctx, rest.Search(s))
	if err != nil {
		return Found{}, c.fail(err, fault.SearchPulls, s.Q)
	}
	out := Found{Pulls: make([]Pull, len(got.Pulls)), Total: got.Total, Incomplete: got.Incomplete}
	for i, p := range got.Pulls {
		_, repo, _ := strings.Cut(p.RepositoryURL, "/repos/")
		out.Pulls[i] = pull(Repo(repo), p)
	}
	return out, nil
}

// pull is p of r as the port says it.
func pull(r Repo, p rest.Pull) Pull {
	out := Pull{Repo: r, Number: p.Number, Title: p.Title, Body: p.Body, URL: p.HTMLURL, Author: p.User.Login, State: p.State, Draft: p.Draft,
		Head: p.Head.Ref, HeadSHA: p.Head.SHA, Base: p.Base.Ref, Created: p.Created, Updated: p.Updated, MergeSHA: p.MergeSHA,
		Files: p.ChangedFiles, Additions: p.Additions, Deletions: p.Deletions, Mergeable: p.MergeableState}
	if p.Head.Repo != nil {
		out.HeadRepo = Repo(p.Head.Repo.FullName)
	}
	if p.Base.Repo != nil && p.Base.Repo.FullName != "" {
		out.Repo = Repo(p.Base.Repo.FullName) // its name now, after a rename
	}
	for _, l := range p.Labels {
		out.Labels = append(out.Labels, l.Name)
	}
	merged := p.Merged
	if p.PullRequest != nil {
		merged = p.PullRequest.Merged
	}
	if merged != nil {
		out.Merged, out.MergedAt = true, *merged
	}
	if p.Closed != nil {
		out.Closed = *p.Closed
	}
	return out
}
