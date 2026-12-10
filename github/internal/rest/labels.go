package rest

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"go.naywee.com/mankit/v5/github/internal/fault"
)

// Label is a label as the API answers it.
type Label struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Color       string `json:"color"`
}

// LabelEdit is what EditLabel changes; nil leaves a field as it is.
type LabelEdit struct {
	NewName     *string `json:"new_name,omitempty"`
	Description *string `json:"description,omitempty"`
	Color       *string `json:"color,omitempty"`
}

func labelPath(repo, name string) string { return repoPath(repo) + "/labels/" + url.PathEscape(name) }

func issuePath(repo string, n int) string { return repoPath(repo) + "/issues/" + strconv.Itoa(n) }

// RepoLabels is every label of repo, up to the page cap.
func (c *Client) RepoLabels(ctx context.Context, repo string) ([]Label, error) {
	return list[Label](ctx, c, repo, repoPath(repo)+"/labels?per_page=100", true, 0, "")
}

// Label is repo's label name; never kept, as a write reads it just before.
func (c *Client) Label(ctx context.Context, repo, name string) (Label, error) {
	var out Label
	return out, c.read(ctx, repo, labelPath(repo, name), false, &out)
}

// PullLabels is every label on repo's issue or pull request n; never kept, as writes change it.
func (c *Client) PullLabels(ctx context.Context, repo string, n int) ([]Label, error) {
	return list[Label](ctx, c, repo, issuePath(repo, n)+"/labels?per_page=100", false, 0, "")
}

// CreateLabel makes l in repo.
func (c *Client) CreateLabel(ctx context.Context, repo string, l Label) error {
	_, err := c.send(ctx, http.MethodPost, repoPath(repo)+"/labels", l)
	return err
}

// EditLabel changes repo's label name as e says.
func (c *Client) EditLabel(ctx context.Context, repo, name string, e LabelEdit) error {
	_, err := c.send(ctx, http.MethodPatch, labelPath(repo, name), e)
	return err
}

// AddLabel puts the label name on repo's issue or pull request n.
func (c *Client) AddLabel(ctx context.Context, repo string, n int, name string) error {
	_, err := c.send(ctx, http.MethodPost, issuePath(repo, n)+"/labels", map[string][]string{"labels": {name}})
	return err
}

// RemoveLabel takes the label name off repo's issue or pull request n.
func (c *Client) RemoveLabel(ctx context.Context, repo string, n int, name string) error {
	_, err := c.send(ctx, http.MethodDelete, issuePath(repo, n)+"/labels/"+url.PathEscape(name), nil)
	return err
}

// Access is what a Client may do with one permission of a repository, by the name GitHub's token page gives it.
type Access struct {
	Permission              string
	Read, Write, WriteAsked bool
}

// probe is how one permission is asked: a GET that needs it to read, and a POST with a body GitHub must reject that needs it to write.
type probe struct {
	permission  string
	read, write string
	body        string
}

// probes are the permissions Probe asks, in GitHub's token-page words; a write probe's body is invalid, so an allowed write is a 422 and nothing changes.
var probes = []probe{
	{"Contents", "commits?per_page=1", "git/refs", `{"ref":"refs/heads/mankit-probe","sha":"0000000000000000000000000000000000000000"}`},
	{"Pull requests", "pulls?per_page=1", "pulls", `{}`},
	{"Issues", "issues?per_page=1", "issues", `{}`},
	{"Actions", "actions/runs?per_page=1", "", ""},
	{"Variables", "actions/variables?per_page=1", "", ""},
}

// Probe is what the Client may read, with the read token, and write, with the write token, in repo, asked without changing anything; repo is found first, following a rename.
func (c *Client) Probe(ctx context.Context, repo string) ([]Access, error) {
	r, err := c.Repo(ctx, repo)
	if err != nil {
		return nil, err
	}
	read, err := c.tokenOf(ctx)
	if err != nil {
		return nil, err
	}
	write, err := c.writeTokenOf(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Access, 0, len(probes))
	for _, p := range probes {
		a := Access{Permission: p.permission}
		if a.Read, err = c.allows(ctx, read, http.MethodGet, repoPath(r.FullName)+"/"+p.read, nil); err != nil {
			return nil, err
		}
		if a.WriteAsked = p.write != "" && write != ""; a.WriteAsked {
			if a.Write, err = c.allows(ctx, write, http.MethodPost, repoPath(r.FullName)+"/"+p.write, []byte(p.body)); err != nil {
				return nil, err
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// allows is whether GitHub lets token make the request: a 200, 409 (an empty repository) or 422 (an invalid body, past the permission check) is yes; 403, 404 or 410 no; any other answer is said.
func (c *Client) allows(ctx context.Context, token, method, path string, body []byte) (bool, error) {
	h := http.Header{}
	h.Set("Accept", "application/vnd.github+json")
	h.Set("X-GitHub-Api-Version", apiVersion)
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		h.Set("Content-Type", "application/json")
	}
	resp, answer, err := c.do(ctx, method, c.api.String()+path, h, body, &call{noFollow: true}, apiTimeout)
	if err != nil {
		return false, err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusConflict, http.StatusUnprocessableEntity:
		return true, nil
	case http.StatusNotFound, http.StatusGone:
		return false, nil
	}
	e := c.fault(resp, answer, token != "", method+" "+path)
	if e.Kind == fault.NotAllowed {
		return false, nil
	}
	return false, e
}
