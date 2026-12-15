package rest

import (
	"go.naywee.com/mankit/v5/github/internal/fault"

	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// pageCap bounds how many pages of 100 a list reads.
const pageCap = 10

// Release is a release as the API answers it.
type Release struct {
	Tag        string    `json:"tag_name"`
	URL        string    `json:"html_url"`
	Published  time.Time `json:"published_at"`
	Prerelease bool      `json:"prerelease"`
	Draft      bool      `json:"draft"`
	Assets     []Asset   `json:"assets"`
}

// Asset is a release's file as the API answers it.
type Asset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"url"`
}

// Repo is a repository as the API answers it.
type Repo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Archived      bool   `json:"archived"`
}

// Tag is a tag as the API answers it.
type Tag struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// User is whose the token is.
type User struct {
	Login       string
	Scopes      []string
	Expires     time.Time
	FineGrained bool
}

func repoPath(repo string) string { return "/repos/" + repo }

// Latest is repo's latest release: without a token from the web site's redirect first, which has no rate limit, then from the API.
func (c *Client) Latest(ctx context.Context, repo string) (Release, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return Release{}, err
	}
	if token == "" {
		if tag, ok := c.latestWeb(ctx, repo); ok {
			return Release{Tag: tag}, nil
		}
	}
	var r Release
	path := repoPath(repo) + "/releases/latest"
	a, err := c.get(ctx, token, path, true)
	if err != nil {
		return Release{}, err
	}
	if err := decode(a.body, &r, path); err != nil {
		return Release{}, err
	}
	if r.Tag == "" || strings.Contains(r.Tag, "/") {
		return Release{}, &Error{Kind: fault.Failed, Said: "an odd tag " + jsonQuote(r.Tag)}
	}
	c.told(ctx, token, repo, a.moved)
	return r, nil
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// latestWeb is the tag the web site's releases/latest redirects to; any failure is left to the API.
func (c *Client) latestWeb(ctx context.Context, repo string) (string, bool) {
	resp, done, err := c.open(ctx, http.MethodGet, c.web.String()+"/"+repo+"/releases/latest", http.Header{}, nil, &call{noFollow: true}, apiTimeout, true)
	if err != nil {
		return "", false
	}
	defer done()
	loc, err := resp.Location()
	if err != nil {
		return "", false
	}
	before, tag, ok := strings.Cut(loc.Path, "/releases/tag/")
	if !ok || before == "" || tag == "" || strings.Contains(tag, "/") {
		return "", false
	}
	return tag, true
}

// Releases is at most max of repo's releases, newest first, drafts left out; max 0 or less is all the page cap reads.
func (c *Client) Releases(ctx context.Context, repo string, max int) ([]Release, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return nil, err
	}
	if max <= 0 {
		max = pageCap * 100
	}
	var out []Release
	path := repoPath(repo) + "/releases?per_page=100"
	moved, err := c.pages(ctx, token, path, pageCap, true, func(body []byte) (bool, error) {
		var page []Release
		if err := decode(body, &page, path); err != nil {
			return false, err
		}
		for _, r := range page {
			if !r.Draft && r.Tag != "" && len(out) < max {
				out = append(out, r)
			}
		}
		return len(out) < max, nil
	})
	if err != nil {
		return nil, err
	}
	c.told(ctx, token, repo, moved)
	return out, nil
}

// ReleaseByTag is repo's release tagged tag.
func (c *Client) ReleaseByTag(ctx context.Context, repo, tag string) (Release, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return Release{}, err
	}
	return c.releaseByTag(ctx, token, repo, tag)
}

func (c *Client) releaseByTag(ctx context.Context, token, repo, tag string) (Release, error) {
	var r Release
	path := repoPath(repo) + "/releases/tags/" + url.PathEscape(tag)
	a, err := c.get(ctx, token, path, true)
	if err != nil {
		return Release{}, err
	}
	if err := decode(a.body, &r, path); err != nil {
		return Release{}, err
	}
	c.told(ctx, token, repo, a.moved)
	return r, nil
}

// Download writes the file name of repo's release tag to w: without a token from the web site, with one through the API, which serves private repositories too.
func (c *Client) Download(ctx context.Context, repo, tag, name string, w io.Writer) error {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return err
	}
	if token == "" {
		return c.stream(ctx, c.web.String()+"/"+repo+"/releases/download/"+url.PathEscape(tag)+"/"+url.PathEscape(name), http.Header{}, w, false)
	}
	rel, err := c.releaseByTag(ctx, token, repo, tag)
	if err != nil {
		return err
	}
	for _, a := range rel.Assets {
		if a.Name != name {
			continue
		}
		if !strings.HasPrefix(a.URL, c.api.String()+"/") {
			return &Error{Kind: fault.Failed, Said: "an asset URL off the API, " + redacted(a.URL), Token: true}
		}
		h := http.Header{}
		h.Set("Accept", "application/octet-stream")
		h.Set("X-GitHub-Api-Version", apiVersion)
		h.Set("Authorization", "Bearer "+token)
		return c.stream(ctx, a.URL, h, w, true)
	}
	return &Error{Kind: fault.NotFound, Token: true, Seen: true}
}

// stream copies rawURL's body to w, bounded by ctx alone and outside the MaxInFlight slots, so a long download holds up no API call.
func (c *Client) stream(ctx context.Context, rawURL string, h http.Header, w io.Writer, token bool) error {
	resp, done, err := c.open(ctx, http.MethodGet, rawURL, h, nil, &call{}, 0, false)
	if err != nil {
		return err
	}
	defer done()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBody))
		return c.fault(resp, body, token, redacted(rawURL))
	}
	if _, err := io.Copy(w, resp.Body); err != nil {
		return c.netErr(ctx, err)
	}
	return nil
}

// Repo is what repo is.
func (c *Client) Repo(ctx context.Context, repo string) (Repo, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return Repo{}, err
	}
	var r Repo
	path := repoPath(repo)
	a, err := c.get(ctx, token, path, true)
	if err != nil {
		return Repo{}, err
	}
	if err := decode(a.body, &r, path); err != nil {
		return Repo{}, err
	}
	if a.moved != "" && c.onMoved != nil && r.FullName != "" && r.FullName != repo {
		c.onMoved(repo, r.FullName)
	}
	return r, nil
}

// Tags is every tag of repo, up to the page cap.
func (c *Client) Tags(ctx context.Context, repo string) ([]Tag, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return nil, err
	}
	var out []Tag
	path := repoPath(repo) + "/tags?per_page=100"
	moved, err := c.pages(ctx, token, path, pageCap, true, func(body []byte) (bool, error) {
		var page []Tag
		if err := decode(body, &page, path); err != nil {
			return false, err
		}
		out = append(out, page...)
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	c.told(ctx, token, repo, moved)
	return out, nil
}

// User is whose the token is, refused without asking GitHub when there is none: its login, a classic token's scopes, when it expires, and whether it is fine-grained. Never kept: its headers are the answer.
func (c *Client) User(ctx context.Context) (User, error) {
	token, err := c.tokenOf(ctx)
	if err != nil {
		return User{}, err
	}
	if token == "" {
		return User{}, &Error{Kind: fault.Token} // no token is set: GitHub would only refuse it
	}
	a, err := c.get(ctx, token, "/user", false)
	if err != nil {
		return User{}, err
	}
	var body struct {
		Login string `json:"login"`
	}
	if err := decode(a.body, &body, "/user"); err != nil {
		return User{}, err
	}
	u := User{Login: body.Login}
	scopes, classic := a.header["X-Oauth-Scopes"]
	for _, s := range strings.Split(strings.Join(scopes, ","), ",") {
		if s = strings.TrimSpace(s); s != "" {
			u.Scopes = append(u.Scopes, s)
		}
	}
	u.FineGrained = !classic && !strings.HasPrefix(token, "ghp_")
	// GitHub writes it as "2026-12-31 23:59:59 UTC".
	if exp := a.header.Get("GitHub-Authentication-Token-Expiration"); exp != "" {
		u.Expires, _ = time.Parse("2006-01-02 15:04:05 MST", exp)
	}
	return u, nil
}
