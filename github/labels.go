package github

import (
	"context"
	"strconv"

	"go.naywee.com/mankit/v5/github/internal/fault"
	"go.naywee.com/mankit/v5/github/internal/rest"
)

// Labels reads and writes labels: a repository's, and those on its issues and pull requests.
// Writes send Config.WriteToken; one to a renamed repository is not_found/moved with Failure.NewName, never followed.
type Labels interface {
	// RepoLabels is every label of r, up to the page cap (1000).
	RepoLabels(ctx context.Context, r Repo) ([]Label, error)
	// Label is r's label name; never kept.
	Label(ctx context.Context, r Repo, name string) (Label, error)
	// PullLabels is the names of the labels on r's issue or pull request n; never kept.
	PullLabels(ctx context.Context, r Repo, n int) ([]string, error)
	// CreateLabel makes l in r; one already there is refused/duplicate.
	CreateLabel(ctx context.Context, r Repo, l Label) error
	// EditLabel changes r's label name as e says.
	EditLabel(ctx context.Context, r Repo, name string, e LabelEdit) error
	// AddLabel puts the label name on r's issue or pull request n; GitHub makes it in r first when r has none by that name.
	AddLabel(ctx context.Context, r Repo, n int, name string) error
	// RemoveLabel takes the label name off r's issue or pull request n; one not on it is not found.
	RemoveLabel(ctx context.Context, r Repo, n int, name string) error
}

// Permissions asks what a Client may do in a repository.
type Permissions interface {
	// Probe is what the Client may read, with Config.Token, and write, with Config.WriteToken, in r, asked without changing anything:
	// a write is asked with a body GitHub must reject, so an allowed one is refused as invalid. Write is asked for Contents, Pull requests and Issues, and only when a write token is set.
	Probe(ctx context.Context, r Repo) ([]Access, error)
}

// Label is one label.
type Label struct {
	Name        string
	Description string
	Color       string // hex, without #
}

// LabelEdit is what EditLabel changes; nil leaves a field as it is.
type LabelEdit struct {
	Name        *string
	Description *string
	Color       *string
}

// Access is what a Client may do with one permission of a repository, by the name GitHub's token page gives it, such as Contents or Pull requests.
type Access struct {
	Permission string
	Read       bool
	Write      bool
	WriteAsked bool // false when Write was not asked, as no write token is set or the permission's write is not probed: Write is then false and says nothing
}

// RepoLabels is every label of r.
func (c *Client) RepoLabels(ctx context.Context, r Repo) ([]Label, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.RepoLabels(ctx, string(r))
	if err != nil {
		return nil, c.fail(err, fault.RepoLabels, string(r))
	}
	out := make([]Label, len(got))
	for i, l := range got {
		out[i] = Label(l)
	}
	return out, nil
}

// Label is r's label name.
func (c *Client) Label(ctx context.Context, r Repo, name string) (Label, error) {
	if err := checkedName(r, "label", name); err != nil {
		return Label{}, err
	}
	got, err := c.rest.Label(ctx, string(r), name)
	if err != nil {
		return Label{}, c.fail(err, fault.Label, string(r), name)
	}
	return Label(got), nil
}

// PullLabels is the names of the labels on r's issue or pull request n.
func (c *Client) PullLabels(ctx context.Context, r Repo, n int) ([]string, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.PullLabels(ctx, string(r), n)
	if err != nil {
		return nil, c.fail(err, fault.PullLabels, string(r), strconv.Itoa(n))
	}
	out := make([]string, len(got))
	for i, l := range got {
		out[i] = l.Name
	}
	return out, nil
}

// CreateLabel makes l in r.
func (c *Client) CreateLabel(ctx context.Context, r Repo, l Label) error {
	if err := checkedName(r, "label", l.Name); err != nil {
		return err
	}
	if err := c.rest.CreateLabel(ctx, string(r), rest.Label(l)); err != nil {
		return c.failWrite(err, fault.CreateLabel, string(r), l.Name)
	}
	return nil
}

// EditLabel changes r's label name as e says.
func (c *Client) EditLabel(ctx context.Context, r Repo, name string, e LabelEdit) error {
	if err := checkedName(r, "label", name); err != nil {
		return err
	}
	if err := c.rest.EditLabel(ctx, string(r), name, rest.LabelEdit{NewName: e.Name, Description: e.Description, Color: e.Color}); err != nil {
		return c.failWrite(err, fault.EditLabel, string(r), name)
	}
	return nil
}

// AddLabel puts the label name on r's issue or pull request n.
func (c *Client) AddLabel(ctx context.Context, r Repo, n int, name string) error {
	if err := checkedName(r, "label", name); err != nil {
		return err
	}
	if err := c.rest.AddLabel(ctx, string(r), n, name); err != nil {
		return c.failWrite(err, fault.AddLabel, string(r), strconv.Itoa(n), name)
	}
	return nil
}

// RemoveLabel takes the label name off r's issue or pull request n.
func (c *Client) RemoveLabel(ctx context.Context, r Repo, n int, name string) error {
	if err := checkedName(r, "label", name); err != nil {
		return err
	}
	if err := c.rest.RemoveLabel(ctx, string(r), n, name); err != nil {
		return c.failWrite(err, fault.RemoveLabel, string(r), strconv.Itoa(n), name)
	}
	return nil
}

// Probe is what the Client may read and write in r.
func (c *Client) Probe(ctx context.Context, r Repo) ([]Access, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Probe(ctx, string(r))
	if err != nil {
		return nil, c.fail(err, fault.Probe, string(r))
	}
	out := make([]Access, len(got))
	for i, a := range got {
		out[i] = Access(a)
	}
	return out, nil
}
