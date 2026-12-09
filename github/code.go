package github

import (
	"context"
	"time"

	"go.naywee.com/mankit/v5/github/internal/fault"
)

// Orgs reads what an organization holds.
type Orgs interface {
	// OrgRepos is every repository of org the token sees, of every type, read across every page up to the page cap (1000).
	OrgRepos(ctx context.Context, org string) ([]RepoInfo, error)
}

// Code reads a repository's git: branches, commits, refs, comparisons and files.
type Code interface {
	// Branches is every branch of r, up to the page cap (1000).
	Branches(ctx context.Context, r Repo) ([]Branch, error)
	// Commits is at most max commits reachable from ref, newest first; ref "" is the default branch, and max 0 or less the page cap.
	Commits(ctx context.Context, r Repo, ref string, max int) ([]Commit, error)
	// Commit is the git commit sha.
	Commit(ctx context.Context, r Repo, sha string) (Commit, error)
	// Compare is base...head with at most max of its commits, read across pages; max 0 or less is the page cap. A comparison is never kept.
	Compare(ctx context.Context, r Repo, base, head string, max int) (Comparison, error)
	// Ref is the commit a git ref names, such as heads/main or tags/v1.0.0.
	Ref(ctx context.Context, r Repo, ref string) (string, error)
	// Contents is the file path at ref, such as go.mod; ref "" is the default branch.
	Contents(ctx context.Context, r Repo, path, ref string) ([]byte, error)
	// Dir is what the folder path holds at ref, such as .github/workflows; ref "" is the default branch.
	Dir(ctx context.Context, r Repo, path, ref string) ([]Entry, error)
}

// Branch is one branch and the commit at its head.
type Branch struct {
	Name string
	SHA  string
}

// Commit is one commit: its tree, and when it was committed.
type Commit struct {
	SHA  string
	Tree string
	Date time.Time
}

// Comparison is how head stands to base: GitHub's Status (ahead, behind, identical or diverged), the commits each side lacks, and the commits read of Total.
type Comparison struct {
	Status   string
	AheadBy  int
	BehindBy int
	Total    int
	Commits  []string
}

// Entry is one thing a folder holds.
type Entry struct {
	Name string
	Path string
	Type string // file, dir, symlink or submodule
}

// OrgRepos is every repository of org the token sees.
func (c *Client) OrgRepos(ctx context.Context, org string) ([]RepoInfo, error) {
	if _, err := ParseOrg(org); err != nil {
		return nil, err
	}
	got, err := c.rest.OrgRepos(ctx, org)
	if err != nil {
		return nil, c.fail(err, fault.OrgRepos, org)
	}
	out := make([]RepoInfo, len(got))
	for i, r := range got {
		out[i] = RepoInfo{Name: Repo(r.FullName), DefaultBranch: r.DefaultBranch, Private: r.Private, Archived: r.Archived}
	}
	return out, nil
}

// Branches is every branch of r.
func (c *Client) Branches(ctx context.Context, r Repo) ([]Branch, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Branches(ctx, string(r))
	if err != nil {
		return nil, c.fail(err, fault.Branches, string(r))
	}
	out := make([]Branch, len(got))
	for i, b := range got {
		out[i] = Branch{Name: b.Name, SHA: b.Commit.SHA}
	}
	return out, nil
}

// Commits is at most max commits reachable from ref, newest first.
func (c *Client) Commits(ctx context.Context, r Repo, ref string, max int) ([]Commit, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Commits(ctx, string(r), ref, max)
	if err != nil {
		return nil, c.fail(err, fault.Commits, string(r), ref)
	}
	out := make([]Commit, len(got))
	for i, cm := range got {
		out[i] = Commit{SHA: cm.SHA}
		if cm.Commit != nil {
			out[i].Tree, out[i].Date = cm.Commit.Tree.SHA, cm.Commit.Committer.Date
		}
	}
	return out, nil
}

// Commit is the git commit sha.
func (c *Client) Commit(ctx context.Context, r Repo, sha string) (Commit, error) {
	if err := checked(r, "commit", sha); err != nil {
		return Commit{}, err
	}
	got, err := c.rest.Commit(ctx, string(r), sha)
	if err != nil {
		return Commit{}, c.fail(err, fault.Commit, string(r), sha)
	}
	return Commit{SHA: got.SHA, Tree: got.Tree.SHA, Date: got.Committer.Date}, nil
}

// Compare is base...head with at most max of its commits.
func (c *Client) Compare(ctx context.Context, r Repo, base, head string, max int) (Comparison, error) {
	if err := checked(r, "branch, tag or commit", base, head); err != nil {
		return Comparison{}, err
	}
	got, err := c.rest.Compare(ctx, string(r), base, head, max)
	if err != nil {
		return Comparison{}, c.fail(err, fault.Compare, string(r), base, head)
	}
	out := Comparison{Status: got.Status, AheadBy: got.AheadBy, BehindBy: got.BehindBy, Total: got.Total, Commits: []string{}}
	for _, cm := range got.Commits {
		out.Commits = append(out.Commits, cm.SHA)
	}
	return out, nil
}

// Ref is the commit the git ref names.
func (c *Client) Ref(ctx context.Context, r Repo, ref string) (string, error) {
	if err := checked(r, "git ref", ref); err != nil {
		return "", err
	}
	sha, err := c.rest.Ref(ctx, string(r), ref)
	if err != nil {
		return "", c.fail(err, fault.Ref, string(r), ref)
	}
	return sha, nil
}

// Contents is the file path at ref.
func (c *Client) Contents(ctx context.Context, r Repo, path, ref string) ([]byte, error) {
	if err := checked(r, "path", path); err != nil {
		return nil, err
	}
	body, err := c.rest.Contents(ctx, string(r), path, ref)
	if err != nil {
		return nil, c.fail(err, fault.Contents, string(r), path, ref)
	}
	return body, nil
}

// Dir is what the folder path holds at ref.
func (c *Client) Dir(ctx context.Context, r Repo, path, ref string) ([]Entry, error) {
	if err := checked(r, "path", path); err != nil {
		return nil, err
	}
	got, err := c.rest.Dir(ctx, string(r), path, ref)
	if err != nil {
		return nil, c.fail(err, fault.Dir, string(r), path, ref)
	}
	out := make([]Entry, len(got))
	for i, e := range got {
		out[i] = Entry(e)
	}
	return out, nil
}

// checked refuses r unless it is owner/name, and each of args, a name going into a GitHub path, when it would leave it.
func checked(r Repo, name string, args ...string) error {
	if _, err := ParseRepo(string(r)); err != nil {
		return err
	}
	for _, a := range args {
		if f := fault.Unsafe(name, a); f != nil {
			return f
		}
	}
	return nil
}

// checkedName refuses r unless it is owner/name, and arg, a name going into a GitHub path as one step, when it would leave it.
func checkedName(r Repo, name, arg string) error {
	if _, err := ParseRepo(string(r)); err != nil {
		return err
	}
	if f := fault.UnsafeName(name, arg); f != nil {
		return f
	}
	return nil
}
