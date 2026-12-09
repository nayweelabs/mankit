package rest

import (
	"context"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/github/internal/fault"
)

// Branch is a branch as the API answers it.
type Branch struct {
	Name   string               `json:"name"`
	Commit struct{ SHA string } `json:"commit"`
}

// Commit is a commit as the API answers it, in a list (its git part under commit) or alone from git/commits.
type Commit struct {
	SHA       string    `json:"sha"`
	Tree      sha       `json:"tree"`
	Committer committer `json:"committer"`
	Commit    *struct {
		Tree      sha       `json:"tree"`
		Committer committer `json:"committer"`
	} `json:"commit"`
}

type sha struct {
	SHA string `json:"sha"`
}

type committer struct {
	Date time.Time `json:"date"`
}

// Comparison is base...head as the API answers it, with the commits read.
type Comparison struct {
	Status   string `json:"status"`
	AheadBy  int    `json:"ahead_by"`
	BehindBy int    `json:"behind_by"`
	Total    int    `json:"total_commits"`
	Commits  []sha  `json:"commits"`
}

// Entry is one file or folder of a folder's listing.
type Entry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
}

// escapePath is p with each of its steps escaped, its slashes kept.
func escapePath(p string) string {
	steps := strings.Split(p, "/")
	for i, s := range steps {
		steps[i] = url.PathEscape(s)
	}
	return strings.Join(steps, "/")
}

// OrgRepos is every repository of org the token sees, of every type.
func (c *Client) OrgRepos(ctx context.Context, org string) ([]Repo, error) {
	return list[Repo](ctx, c, "", "/orgs/"+url.PathEscape(org)+"/repos?type=all&per_page=100", true, 0, "")
}

// Branches is every branch of repo, up to the page cap.
func (c *Client) Branches(ctx context.Context, repo string) ([]Branch, error) {
	return list[Branch](ctx, c, repo, repoPath(repo)+"/branches?per_page=100", true, 0, "")
}

// Commits is at most max commits of repo reachable from ref, newest first; ref "" is the default branch.
func (c *Client) Commits(ctx context.Context, repo, ref string, max int) ([]Commit, error) {
	v := url.Values{"per_page": {"100"}}
	if ref != "" {
		v.Set("sha", ref)
	}
	return list[Commit](ctx, c, repo, repoPath(repo)+"/commits?"+v.Encode(), true, max, "")
}

// Commit is repo's git commit sha.
func (c *Client) Commit(ctx context.Context, repo, sha string) (Commit, error) {
	var out Commit
	return out, c.read(ctx, repo, repoPath(repo)+"/git/commits/"+url.PathEscape(sha), true, &out)
}

// Compare is base...head in repo with at most max of its commits, never kept: each pair is its own answer.
func (c *Client) Compare(ctx context.Context, repo, base, head string, max int) (Comparison, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return Comparison{}, err
	}
	if max <= 0 {
		max = pageCap * 100
	}
	var out Comparison
	path := repoPath(repo) + "/compare/" + escapePath(base) + "..." + escapePath(head) + "?per_page=" + strconv.Itoa(min(max, 100))
	moved, err := c.pages(ctx, token, path, pageCap, false, func(body []byte) (bool, error) {
		var page Comparison
		if err := decode(body, &page, path); err != nil {
			return false, err
		}
		commits := append(out.Commits, page.Commits[:min(len(page.Commits), max-len(out.Commits))]...)
		out = page
		out.Commits = commits
		return len(out.Commits) < max && len(page.Commits) > 0, nil
	})
	if err != nil {
		return Comparison{}, err
	}
	c.told(ctx, token, repo, moved)
	return out, nil
}

// Ref is the commit repo's git ref names, such as heads/main.
func (c *Client) Ref(ctx context.Context, repo, ref string) (string, error) {
	var out struct {
		Object sha `json:"object"`
	}
	if err := c.read(ctx, repo, repoPath(repo)+"/git/ref/"+escapePath(ref), true, &out); err != nil {
		return "", err
	}
	return out.Object.SHA, nil
}

// Contents is the file path of repo at ref; ref "" is the default branch.
func (c *Client) Contents(ctx context.Context, repo, path, ref string) ([]byte, error) {
	var f struct {
		Type     string `json:"type"`
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	where := contentsPath(repo, path, ref)
	if err := c.read(ctx, repo, where, true, &f); err != nil {
		return nil, err
	}
	if f.Type != "file" || f.Encoding != "base64" {
		return nil, &Error{Kind: fault.Failed, Said: where + ": it is a " + f.Type + " given as \"" + f.Encoding + "\", not a file in base64"}
	}
	body, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
	if err != nil {
		return nil, &Error{Kind: fault.Failed, Said: where + ": its content is not base64: " + err.Error()}
	}
	return body, nil
}

// Dir is what the folder path of repo at ref holds; ref "" is the default branch.
func (c *Client) Dir(ctx context.Context, repo, path, ref string) ([]Entry, error) {
	var out []Entry
	where := contentsPath(repo, path, ref)
	if err := c.read(ctx, repo, where, true, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func contentsPath(repo, path, ref string) string {
	p := repoPath(repo) + "/contents/" + escapePath(path)
	if ref != "" {
		p += "?" + url.Values{"ref": {ref}}.Encode()
	}
	return p
}
