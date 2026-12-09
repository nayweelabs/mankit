package rest

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Pull is a pull request as the API answers it, in a list, alone, or as a search item.
type Pull struct {
	Number         int                     `json:"number"`
	Title          string                  `json:"title"`
	Body           string                  `json:"body"`
	HTMLURL        string                  `json:"html_url"`
	State          string                  `json:"state"`
	Draft          bool                    `json:"draft"`
	Created        time.Time               `json:"created_at"`
	Updated        time.Time               `json:"updated_at"`
	Closed         *time.Time              `json:"closed_at"`
	Merged         *time.Time              `json:"merged_at"`
	MergeSHA       string                  `json:"merge_commit_sha"`
	User           struct{ Login string }  `json:"user"`
	Labels         []struct{ Name string } `json:"labels"`
	Head           PullEnd                 `json:"head"`
	Base           PullEnd                 `json:"base"`
	ChangedFiles   int                     `json:"changed_files"`
	Additions      int                     `json:"additions"`
	Deletions      int                     `json:"deletions"`
	MergeableState string                  `json:"mergeable_state"`
	RepositoryURL  string                  `json:"repository_url"` // a search item's repository
	PullRequest    *struct {
		Merged *time.Time `json:"merged_at"`
	} `json:"pull_request"` // a search item's pull request part
}

// PullEnd is a pull request's head or base.
type PullEnd struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repo"`
}

// PullFilter is which pull requests Pulls lists.
type PullFilter struct {
	State, Head, Base string
	Since             time.Time
	Max               int
}

// Review is a pull request review as the API answers it.
type Review struct {
	State     string                 `json:"state"`
	User      struct{ Login string } `json:"user"`
	Submitted time.Time              `json:"submitted_at"`
}

// Search is what a search asks.
type Search struct {
	Q, Sort, Order string
	Max            int
}

// Found is a search's answer.
type Found struct {
	Total      int
	Incomplete bool
	Pulls      []Pull
}

// Pulls is repo's pull requests f asks for, newest first; with Since newest updated first, stopping at the first updated before it.
func (c *Client) Pulls(ctx context.Context, repo string, f PullFilter) ([]Pull, error) {
	v := url.Values{"state": {f.State}, "per_page": {"100"}}
	if f.State == "" {
		v.Set("state", "open")
	}
	if f.Head != "" {
		owner, _, _ := strings.Cut(repo, "/")
		v.Set("head", owner+":"+f.Head)
	}
	if f.Base != "" {
		v.Set("base", f.Base)
	}
	if !f.Since.IsZero() {
		v.Set("sort", "updated")
		v.Set("direction", "desc")
	}
	token, err := c.tokenOf(ctx)
	if err != nil {
		return nil, err
	}
	max := f.Max
	if max <= 0 {
		max = pageCap * 100
	}
	out := []Pull{}
	path := repoPath(repo) + "/pulls?" + v.Encode()
	moved, err := c.pages(ctx, token, path, pageCap, true, func(body []byte) (bool, error) {
		page, err := entries[Pull](body, "", path)
		if err != nil {
			return false, err
		}
		for _, p := range page {
			if !f.Since.IsZero() && p.Updated.Before(f.Since) {
				return false, nil
			}
			if len(out) == max {
				return false, nil
			}
			out = append(out, p)
		}
		return len(page) > 0, nil
	})
	if err != nil {
		return nil, err
	}
	c.told(ctx, token, repo, moved)
	return out, nil
}

// Pull is repo's pull request n, with its size and mergeability.
func (c *Client) Pull(ctx context.Context, repo string, n int) (Pull, error) {
	var p Pull
	return p, c.read(ctx, repo, repoPath(repo)+"/pulls/"+strconv.Itoa(n), true, &p)
}

// Reviews is every review of repo's pull request n, oldest first.
func (c *Client) Reviews(ctx context.Context, repo string, n int) ([]Review, error) {
	return list[Review](ctx, c, repo, repoPath(repo)+"/pulls/"+strconv.Itoa(n)+"/reviews?per_page=100", true, 0, "")
}

// Search is at most s.Max pull requests s.Q finds, in s's order, never kept; refused without asking while the search budget is spent.
func (c *Client) Search(ctx context.Context, s Search) (Found, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return Found{}, err
	}
	max := s.Max
	if max <= 0 {
		max = pageCap * 100
	}
	v := url.Values{"q": {s.Q + " is:pr"}, "per_page": {"100"}}
	if s.Sort != "" {
		v.Set("sort", s.Sort)
		v.Set("order", cmp.Or(s.Order, "desc"))
	}
	out := Found{Pulls: []Pull{}}
	path := "/search/issues?" + v.Encode()
	for page := 0; page < pageCap && path != ""; page++ {
		if err := c.searchSpent(); err != nil {
			return Found{}, err
		}
		a, err := c.get(ctx, token, path, false)
		if err != nil {
			return Found{}, err
		}
		var body struct {
			Total      int    `json:"total_count"`
			Incomplete bool   `json:"incomplete_results"`
			Items      []Pull `json:"items"`
		}
		if err := decode(a.body, &body, path); err != nil {
			return Found{}, err
		}
		out.Total, out.Incomplete = body.Total, out.Incomplete || body.Incomplete
		out.Pulls = append(out.Pulls, body.Items[:min(len(body.Items), max-len(out.Pulls))]...)
		if len(out.Pulls) >= max || len(body.Items) == 0 {
			break
		}
		if path, err = c.next(a.header); err != nil {
			return Found{}, err
		}
	}
	return out, nil
}
