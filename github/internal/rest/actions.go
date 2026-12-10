package rest

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// Run is a workflow run as the API answers it.
type Run struct {
	ID         int64     `json:"id"`
	WorkflowID int64     `json:"workflow_id"`
	Name       string    `json:"name"`
	Title      string    `json:"display_title"`
	Event      string    `json:"event"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	HTMLURL    string    `json:"html_url"`
	HeadSHA    string    `json:"head_sha"`
	HeadBranch string    `json:"head_branch"`
	Attempt    int       `json:"run_attempt"`
	Created    time.Time `json:"created_at"`
}

// RunFilter is which runs Runs lists.
type RunFilter struct {
	Branch, HeadSHA, Status, Event string
	Since                          time.Time
	Max                            int
}

// Job is a workflow job as the API answers it.
type Job struct {
	ID         int64      `json:"id"`
	RunID      int64      `json:"run_id"`
	Attempt    int        `json:"run_attempt"`
	Name       string     `json:"name"`
	HTMLURL    string     `json:"html_url"`
	Status     string     `json:"status"`
	Conclusion string     `json:"conclusion"`
	Labels     []string   `json:"labels"`
	Runner     string     `json:"runner_name"`
	Group      string     `json:"runner_group_name"`
	Created    *time.Time `json:"created_at"`
	Started    *time.Time `json:"started_at"`
	Completed  *time.Time `json:"completed_at"`
}

// CheckRun is a check run as the API answers it.
type CheckRun struct {
	Name       string     `json:"name"`
	Status     string     `json:"status"`
	Conclusion string     `json:"conclusion"`
	HTMLURL    string     `json:"html_url"`
	Started    *time.Time `json:"started_at"`
	Completed  *time.Time `json:"completed_at"`
	App        *struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// CombinedStatus is a commit's combined status as the API answers it.
type CombinedStatus struct {
	State    string `json:"state"`
	Statuses []struct {
		Context     string `json:"context"`
		State       string `json:"state"`
		TargetURL   string `json:"target_url"`
		Description string `json:"description"`
	} `json:"statuses"`
}

// Variable is an Actions variable as the API answers it.
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Runner is a self-hosted runner as the API answers it.
type Runner struct {
	Name   string                  `json:"name"`
	OS     string                  `json:"os"`
	Status string                  `json:"status"`
	Busy   bool                    `json:"busy"`
	Labels []struct{ Name string } `json:"labels"`
}

// Runs is repo's workflow runs f asks for, newest first; an answer with Since is never kept, as it is read once.
func (c *Client) Runs(ctx context.Context, repo string, f RunFilter) ([]Run, error) {
	v := url.Values{"per_page": {"100"}}
	for key, value := range map[string]string{"branch": f.Branch, "head_sha": f.HeadSHA, "status": f.Status, "event": f.Event} {
		if value != "" {
			v.Set(key, value)
		}
	}
	if !f.Since.IsZero() {
		v.Set("created", ">="+f.Since.UTC().Format("2006-01-02"))
	}
	return list[Run](ctx, c, repo, repoPath(repo)+"/actions/runs?"+v.Encode(), f.Since.IsZero(), f.Max, "workflow_runs")
}

// Jobs is every job of repo's run id, of its latest attempt alone when latest is set; never kept, as a run's jobs change until it ends and then are read once.
func (c *Client) Jobs(ctx context.Context, repo string, id int64, latest bool) ([]Job, error) {
	filter := "all"
	if latest {
		filter = "latest"
	}
	return list[Job](ctx, c, repo, repoPath(repo)+"/actions/runs/"+strconv.FormatInt(id, 10)+"/jobs?filter="+filter+"&per_page=100", false, 0, "jobs")
}

// CheckRuns is every check run of the commit sha of repo.
func (c *Client) CheckRuns(ctx context.Context, repo, sha string) ([]CheckRun, error) {
	return list[CheckRun](ctx, c, repo, repoPath(repo)+"/commits/"+url.PathEscape(sha)+"/check-runs?per_page=100", true, 0, "check_runs")
}

// Status is the combined status of the commit sha of repo, with up to 100 of its statuses.
func (c *Client) Status(ctx context.Context, repo, sha string) (CombinedStatus, error) {
	var out CombinedStatus
	return out, c.read(ctx, repo, repoPath(repo)+"/commits/"+url.PathEscape(sha)+"/status?per_page=100", true, &out)
}

// Variable is repo's Actions variable name; never kept.
func (c *Client) Variable(ctx context.Context, repo, name string) (Variable, error) {
	var out Variable
	return out, c.read(ctx, repo, repoPath(repo)+"/actions/variables/"+url.PathEscape(name), false, &out)
}

// OrgVariables is every organization variable repo sees, read 30 to a page as GitHub allows; never kept.
func (c *Client) OrgVariables(ctx context.Context, repo string) ([]Variable, error) {
	return list[Variable](ctx, c, repo, repoPath(repo)+"/actions/organization-variables?per_page=30", false, 0, "variables")
}

// Runners is every self-hosted runner of org; never kept, as their status is the point.
func (c *Client) Runners(ctx context.Context, org string) ([]Runner, error) {
	return list[Runner](ctx, c, "", "/orgs/"+url.PathEscape(org)+"/actions/runners?per_page=100", false, 0, "runners")
}
