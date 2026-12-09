package github

import (
	"context"
	"strconv"
	"time"

	"go.naywee.com/mankit/v5/github/internal/fault"
	"go.naywee.com/mankit/v5/github/internal/rest"
)

// Actions reads GitHub Actions: workflow runs and their jobs, a commit's checks and status, variables, and an organization's self-hosted runners.
type Actions interface {
	// Runs is r's workflow runs f asks for, newest first, up to the page cap (1000); queued runs are RunFilter{Status: "queued"}; runs asked with Since are never kept.
	Runs(ctx context.Context, r Repo, f RunFilter) ([]Run, error)
	// Jobs is every job of r's run, of its latest attempt alone when latest is set; jobs are never kept. A job's minutes are its Completed less its Started.
	Jobs(ctx context.Context, r Repo, run int64, latest bool) ([]Job, error)
	// CheckRuns is every check run of the commit sha, up to the page cap.
	CheckRuns(ctx context.Context, r Repo, sha string) ([]CheckRun, error)
	// Status is the combined status of the commit sha, with up to 100 of its statuses.
	Status(ctx context.Context, r Repo, sha string) (CombinedStatus, error)
	// Variable is the value of r's Actions variable name; never kept.
	Variable(ctx context.Context, r Repo, name string) (string, error)
	// OrgVariables is every organization variable r sees, read across every page up to the page cap (300, as GitHub gives 30 a page); never kept.
	OrgVariables(ctx context.Context, r Repo) ([]Variable, error)
	// Runners is every self-hosted runner of org; never kept. GitHub lists them to the organization's owners alone, so another token is refused/github_not_allowed, naming the permission.
	Runners(ctx context.Context, org string) ([]Runner, error)
}

// RunFilter is which workflow runs Runs lists; its zero value is every run.
type RunFilter struct {
	Branch  string
	HeadSHA string
	Status  string    // GitHub's status or conclusion, such as queued, in_progress, completed or failure
	Event   string    // such as push or pull_request
	Since   time.Time // only those created on its day or later, as GitHub reckons in UTC days
	Max     int       // at most this many; 0 or less is the page cap
}

// Run is one workflow run.
type Run struct {
	ID         int64
	WorkflowID int64
	Name       string
	Title      string
	Event      string
	Status     string
	Conclusion string
	URL        string // its page on the web site
	HeadSHA    string
	Branch     string
	Attempt    int
	Created    time.Time
}

// Job is one job of a workflow run, and the runner that took it.
type Job struct {
	ID         int64
	RunID      int64
	Attempt    int
	Name       string
	URL        string // its log on the web site
	Status     string
	Conclusion string
	Labels     []string // the labels it asks a runner for
	Runner     string
	Group      string
	Created    time.Time
	Started    time.Time
	Completed  time.Time
}

// CheckRun is one check run of a commit.
type CheckRun struct {
	Name       string
	App        string // the app that made it, such as github-actions
	Status     string
	Conclusion string
	URL        string
	Started    time.Time
	Completed  time.Time
}

// CombinedStatus is a commit's statuses and GitHub's State over them: success, failure or pending.
type CombinedStatus struct {
	State    string
	Statuses []CommitStatus
}

// CommitStatus is one status a service set on a commit.
type CommitStatus struct {
	Context     string
	State       string // error, failure, pending or success
	URL         string
	Description string
}

// Variable is one Actions variable.
type Variable struct {
	Name  string
	Value string
}

// Runner is one self-hosted runner.
type Runner struct {
	Name   string
	OS     string
	Status string // online or offline
	Busy   bool
	Labels []string
}

// Runs is r's workflow runs f asks for, newest first.
func (c *Client) Runs(ctx context.Context, r Repo, f RunFilter) ([]Run, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Runs(ctx, string(r), rest.RunFilter{Branch: f.Branch, HeadSHA: f.HeadSHA, Status: f.Status, Event: f.Event, Since: f.Since, Max: f.Max})
	if err != nil {
		return nil, c.fail(err, fault.Runs, string(r))
	}
	out := make([]Run, len(got))
	for i, v := range got {
		out[i] = Run{ID: v.ID, WorkflowID: v.WorkflowID, Name: v.Name, Title: v.Title, Event: v.Event, Status: v.Status, Conclusion: v.Conclusion,
			URL: v.HTMLURL, HeadSHA: v.HeadSHA, Branch: v.HeadBranch, Attempt: v.Attempt, Created: v.Created}
	}
	return out, nil
}

// Jobs is every job of r's run, of its latest attempt alone when latest is set.
func (c *Client) Jobs(ctx context.Context, r Repo, run int64, latest bool) ([]Job, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.Jobs(ctx, string(r), run, latest)
	if err != nil {
		return nil, c.fail(err, fault.Jobs, string(r), strconv.FormatInt(run, 10))
	}
	out := make([]Job, len(got))
	for i, j := range got {
		out[i] = Job{ID: j.ID, RunID: j.RunID, Attempt: j.Attempt, Name: j.Name, URL: j.HTMLURL, Status: j.Status, Conclusion: j.Conclusion,
			Labels: j.Labels, Runner: j.Runner, Group: j.Group, Created: deref(j.Created), Started: deref(j.Started), Completed: deref(j.Completed)}
	}
	return out, nil
}

// CheckRuns is every check run of the commit sha.
func (c *Client) CheckRuns(ctx context.Context, r Repo, sha string) ([]CheckRun, error) {
	if err := checked(r, "commit", sha); err != nil {
		return nil, err
	}
	got, err := c.rest.CheckRuns(ctx, string(r), sha)
	if err != nil {
		return nil, c.fail(err, fault.CheckRuns, string(r), sha)
	}
	out := make([]CheckRun, len(got))
	for i, v := range got {
		out[i] = CheckRun{Name: v.Name, Status: v.Status, Conclusion: v.Conclusion, URL: v.HTMLURL, Started: deref(v.Started), Completed: deref(v.Completed)}
		if v.App != nil {
			out[i].App = v.App.Slug
		}
	}
	return out, nil
}

// Status is the combined status of the commit sha.
func (c *Client) Status(ctx context.Context, r Repo, sha string) (CombinedStatus, error) {
	if err := checked(r, "commit", sha); err != nil {
		return CombinedStatus{}, err
	}
	got, err := c.rest.Status(ctx, string(r), sha)
	if err != nil {
		return CombinedStatus{}, c.fail(err, fault.Status, string(r), sha)
	}
	out := CombinedStatus{State: got.State, Statuses: []CommitStatus{}}
	for _, s := range got.Statuses {
		out.Statuses = append(out.Statuses, CommitStatus{Context: s.Context, State: s.State, URL: s.TargetURL, Description: s.Description})
	}
	return out, nil
}

// Variable is the value of r's Actions variable name.
func (c *Client) Variable(ctx context.Context, r Repo, name string) (string, error) {
	if err := checkedName(r, "variable", name); err != nil {
		return "", err
	}
	got, err := c.rest.Variable(ctx, string(r), name)
	if err != nil {
		return "", c.fail(err, fault.Variable, string(r), name)
	}
	return got.Value, nil
}

// OrgVariables is every organization variable r sees.
func (c *Client) OrgVariables(ctx context.Context, r Repo) ([]Variable, error) {
	if _, err := ParseRepo(string(r)); err != nil {
		return nil, err
	}
	got, err := c.rest.OrgVariables(ctx, string(r))
	if err != nil {
		return nil, c.fail(err, fault.OrgVariables, string(r))
	}
	out := make([]Variable, len(got))
	for i, v := range got {
		out[i] = Variable(v)
	}
	return out, nil
}

// Runners is every self-hosted runner of org.
func (c *Client) Runners(ctx context.Context, org string) ([]Runner, error) {
	if _, err := ParseOrg(org); err != nil {
		return nil, err
	}
	got, err := c.rest.Runners(ctx, org)
	if err != nil {
		return nil, c.fail(err, fault.Runners, org)
	}
	out := make([]Runner, len(got))
	for i, v := range got {
		out[i] = Runner{Name: v.Name, OS: v.OS, Status: v.Status, Busy: v.Busy, Labels: []string{}}
		for _, l := range v.Labels {
			out[i].Labels = append(out[i].Labels, l.Name)
		}
	}
	return out, nil
}

func deref(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
