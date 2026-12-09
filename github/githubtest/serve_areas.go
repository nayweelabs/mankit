package githubtest

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/internal/fault"
)

// search answers /search/issues as GitHub does, counted against the search budget, with the search resource's rate-limit headers.
func (s *Server) search(w http.ResponseWriter, r *http.Request, token string) {
	f := s.fake
	f.mu.Lock()
	o := f.gateSearch(token)
	remaining, reset := f.searchRemaining, f.searchReset()
	var found []github.Pull
	if !o.failed() {
		q := r.URL.Query()
		found = f.search(github.PullSearch{Q: strings.TrimSuffix(q.Get("q"), " is:pr"), Sort: q.Get("sort"), Order: q.Get("order")}, token)
	}
	f.mu.Unlock()
	if o.kind == fault.Offline {
		hangUp(w)
		return
	}
	w.Header().Set("X-RateLimit-Resource", "search")
	w.Header().Set("X-RateLimit-Limit", "30")
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	if o.failed() {
		s.refuse(w, o)
		return
	}
	all := make([]any, len(found))
	for i, p := range found {
		all[i] = s.pullJSON(p, "search")
	}
	page := s.pageOf(w, r, all)
	s.json(w, r, map[string]any{"total_count": len(all), "incomplete_results": false, "items": page})
}

// org answers what /orgs/{org} holds: its repositories and self-hosted runners.
func (s *Server) org(w http.ResponseWriter, r *http.Request, org, rest, token string) {
	f := s.fake
	f.mu.Lock()
	defer f.mu.Unlock()
	switch rest {
	case "/repos":
		repos, o := f.orgRepos(org, token)
		if o.failed() {
			s.refuse(w, o)
			return
		}
		var all []any
		for _, info := range repos {
			all = append(all, map[string]any{"full_name": info.Name, "default_branch": info.DefaultBranch, "private": info.Private, "archived": info.Archived})
		}
		s.page(w, r, all)
	case "/actions/runners":
		var all []any
		for _, rn := range f.runnersOf(org) {
			labels := []any{}
			for _, l := range rn.Labels {
				labels = append(labels, map[string]string{"name": l})
			}
			all = append(all, map[string]any{"name": rn.Name, "os": rn.OS, "status": rn.Status, "busy": rn.Busy, "labels": labels})
		}
		s.pageIn(w, r, "runners", all)
	default:
		s.refuse(w, outcome{kind: fault.NotFound})
	}
}

// read answers the GETs under a repository the release reads leave: pull requests, code, Actions and labels.
func (s *Server) read(w http.ResponseWriter, r *http.Request, rp *repo, rest string) {
	f := s.fake
	q := r.URL.Query()
	parts := steps(rest)
	switch {
	case rest == "/pulls" || rest == "/issues":
		flt := github.PullFilter{State: q.Get("state"), Base: q.Get("base")}
		if _, branch, ok := strings.Cut(q.Get("head"), ":"); ok {
			flt.Head = branch
		}
		if q.Get("sort") == "updated" {
			flt.Since = time.Unix(0, 1) // any Since lists newest updated first; the client stops at its own
		}
		var all []any
		for _, p := range rp.pullsOf(flt) {
			all = append(all, s.pullJSON(p, "list"))
		}
		s.page(w, r, all)
	case len(parts) == 2 && parts[0] == "pulls":
		if p := rp.pull(atoi(parts[1])); p != nil {
			s.json(w, r, s.pullJSON(rp.now(p), "one"))
			return
		}
		s.refuse(w, notFound())
	case len(parts) == 3 && parts[0] == "pulls" && parts[2] == "reviews":
		p := rp.pull(atoi(parts[1]))
		if p == nil {
			s.refuse(w, notFound())
			return
		}
		var all []any
		for _, v := range p.reviews {
			all = append(all, map[string]any{"state": v.State, "user": map[string]string{"login": v.Author}, "submitted_at": v.Submitted.Format(time.RFC3339)})
		}
		s.page(w, r, all)
	case rest == "/branches":
		var all []any
		for _, b := range rp.branches {
			all = append(all, map[string]any{"name": b.Name, "commit": map[string]string{"sha": b.SHA}})
		}
		s.page(w, r, all)
	case rest == "/commits":
		list, ok := rp.commits[cmpOr(q.Get("sha"), rp.info.DefaultBranch)]
		if !ok && q.Get("per_page") != "1" {
			s.refuse(w, notFound())
			return
		}
		var all []any
		for _, c := range list {
			all = append(all, map[string]any{"sha": c.SHA, "commit": map[string]any{"tree": map[string]string{"sha": c.Tree}, "committer": map[string]string{"date": c.Date.Format(time.RFC3339)}}})
		}
		s.page(w, r, all)
	case len(parts) == 3 && parts[0] == "git" && parts[1] == "commits":
		c, ok := rp.commit(parts[2])
		if !ok {
			s.refuse(w, notFound())
			return
		}
		s.json(w, r, map[string]any{"sha": c.SHA, "tree": map[string]string{"sha": c.Tree}, "committer": map[string]string{"date": c.Date.Format(time.RFC3339)}})
	case parts[0] == "compare" && len(parts) > 1:
		c, ok := rp.compares[strings.Join(parts[1:], "/")]
		if !ok {
			s.refuse(w, notFound())
			return
		}
		all := make([]any, len(c.Commits))
		for i, sha := range c.Commits {
			all[i] = map[string]string{"sha": sha}
		}
		page := s.pageOf(w, r, all)
		s.json(w, r, map[string]any{"status": c.Status, "ahead_by": c.AheadBy, "behind_by": c.BehindBy, "total_commits": c.Total, "commits": page})
	case len(parts) > 2 && parts[0] == "git" && parts[1] == "ref":
		sha, ok := rp.ref(strings.Join(parts[2:], "/"))
		if !ok {
			s.refuse(w, notFound())
			return
		}
		s.json(w, r, map[string]any{"ref": "refs/" + strings.Join(parts[2:], "/"), "object": map[string]string{"sha": sha, "type": "commit"}})
	case parts[0] == "contents" && len(parts) > 1:
		path := strings.Join(parts[1:], "/")
		if body, ok := rp.filesAt(q.Get("ref"))[path]; ok {
			s.json(w, r, map[string]any{"type": "file", "name": parts[len(parts)-1], "path": path, "encoding": "base64", "content": base64.StdEncoding.EncodeToString(body)})
			return
		}
		entries, ok := rp.dir(path, q.Get("ref"))
		if !ok {
			s.refuse(w, notFound())
			return
		}
		out := []any{}
		for _, e := range entries {
			out = append(out, map[string]string{"name": e.Name, "path": e.Path, "type": e.Type})
		}
		s.json(w, r, out)
	case rest == "/actions/runs":
		flt := github.RunFilter{Branch: q.Get("branch"), HeadSHA: q.Get("head_sha"), Status: q.Get("status"), Event: q.Get("event")}
		if day, ok := strings.CutPrefix(q.Get("created"), ">="); ok {
			flt.Since, _ = time.Parse("2006-01-02", day)
		}
		var all []any
		for _, run := range rp.runsOf(flt) {
			all = append(all, map[string]any{"id": run.ID, "workflow_id": run.WorkflowID, "name": run.Name, "display_title": run.Title, "event": run.Event, "status": run.Status,
				"conclusion": run.Conclusion, "html_url": run.URL, "head_sha": run.HeadSHA, "head_branch": run.Branch, "run_attempt": run.Attempt, "created_at": run.Created.Format(time.RFC3339)})
		}
		s.pageIn(w, r, "workflow_runs", all)
	case len(parts) == 4 && parts[0] == "actions" && parts[1] == "runs" && parts[3] == "jobs":
		id, _ := strconv.ParseInt(parts[2], 10, 64)
		jobs, ok := rp.jobsOf(id, q.Get("filter") != "all")
		if !ok {
			s.refuse(w, notFound())
			return
		}
		var all []any
		for _, j := range jobs {
			all = append(all, map[string]any{"id": j.ID, "run_id": j.RunID, "run_attempt": j.Attempt, "name": j.Name, "html_url": j.URL, "status": j.Status, "conclusion": j.Conclusion,
				"labels": j.Labels, "runner_name": j.Runner, "runner_group_name": j.Group, "created_at": stamp(j.Created), "started_at": stamp(j.Started), "completed_at": stamp(j.Completed)})
		}
		s.pageIn(w, r, "jobs", all)
	case len(parts) == 3 && parts[0] == "commits" && parts[2] == "check-runs":
		var all []any
		for _, c := range rp.checks[parts[1]] {
			all = append(all, map[string]any{"name": c.Name, "status": c.Status, "conclusion": c.Conclusion, "html_url": c.URL, "started_at": stamp(c.Started), "completed_at": stamp(c.Completed), "app": map[string]string{"slug": c.App}})
		}
		s.pageIn(w, r, "check_runs", all)
	case len(parts) == 3 && parts[0] == "commits" && parts[2] == "status":
		c := rp.combined(parts[1])
		statuses := []any{}
		for _, st := range c.Statuses {
			statuses = append(statuses, map[string]string{"context": st.Context, "state": st.State, "target_url": st.URL, "description": st.Description})
		}
		s.json(w, r, map[string]any{"state": c.State, "statuses": statuses})
	case rest == "/actions/variables":
		var all []any
		for name, value := range rp.vars {
			all = append(all, map[string]string{"name": name, "value": value})
		}
		s.pageIn(w, r, "variables", all)
	case len(parts) == 3 && parts[0] == "actions" && parts[1] == "variables":
		name := parts[2]
		if v, ok := rp.vars[name]; ok {
			s.json(w, r, map[string]string{"name": name, "value": v})
			return
		}
		s.refuse(w, notFound())
	case rest == "/actions/organization-variables":
		var all []any
		for _, v := range f.orgVarsOf(rp.info.Name) {
			all = append(all, map[string]string{"name": v.Name, "value": v.Value})
		}
		s.pageIn(w, r, "variables", all)
	case rest == "/labels":
		var all []any
		for _, l := range rp.labels {
			all = append(all, labelJSON(l))
		}
		s.page(w, r, all)
	case len(parts) == 2 && parts[0] == "labels":
		if i := rp.label(parts[1]); i >= 0 {
			s.json(w, r, labelJSON(rp.labels[i]))
			return
		}
		s.refuse(w, notFound())
	case len(parts) == 3 && parts[0] == "issues" && parts[2] == "labels":
		p := rp.pull(atoi(parts[1]))
		if p == nil {
			s.refuse(w, notFound())
			return
		}
		var all []any
		for _, name := range p.p.Labels {
			all = append(all, labelJSON(rp.labels[rp.label(name)]))
		}
		s.page(w, r, all)
	default:
		s.refuse(w, notFound())
	}
}

// write answers a write under a repository as GitHub does a token that may or may not write: label changes, and a ref, pull request or issue made, 201 for a body GitHub takes and 422 for one it refuses.
func (s *Server) write(w http.ResponseWriter, r *http.Request, rp *repo, rest, token string) {
	f := s.fake
	if f.readOnly[token] {
		s.refuse(w, outcome{kind: fault.NotAllowed, need: writeNeeds})
		return
	}
	var body struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Color       string   `json:"color"`
		NewName     *string  `json:"new_name"`
		Labels      []string `json:"labels"`
	}
	sent, _ := io.ReadAll(r.Body)
	json.Unmarshal(sent, &body)
	raw := map[string]json.RawMessage{} // which fields were sent, so an edit leaves the others
	json.Unmarshal(sent, &raw)
	parts := steps(rest)
	answer := func(o outcome, status int, v any) {
		if o.failed() {
			s.refuse(w, o)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	switch {
	case r.Method == http.MethodPost && rest == "/labels":
		l := github.Label{Name: body.Name, Description: body.Description, Color: body.Color}
		answer(rp.create(l), http.StatusCreated, labelJSON(l))
	case r.Method == http.MethodPatch && len(parts) == 2 && parts[0] == "labels":
		e := github.LabelEdit{Name: body.NewName}
		if _, ok := raw["description"]; ok {
			e.Description = &body.Description
		}
		if _, ok := raw["color"]; ok {
			e.Color = &body.Color
		}
		answer(rp.edit(parts[1], e), http.StatusOK, map[string]string{})
	case r.Method == http.MethodPost && len(parts) == 3 && parts[0] == "issues" && parts[2] == "labels":
		o := outcome{}
		for _, name := range body.Labels {
			if o = rp.add(atoi(parts[1]), name); o.failed() {
				break
			}
		}
		answer(o, http.StatusOK, []any{})
	case r.Method == http.MethodDelete && len(parts) == 4 && parts[0] == "issues" && parts[2] == "labels":
		answer(rp.remove(atoi(parts[1]), parts[3]), http.StatusOK, []any{})
	case r.Method == http.MethodPost && (rest == "/git/refs" || rest == "/pulls" || rest == "/issues"):
		var made struct{ Ref, SHA, Title, Head, Base string }
		json.Unmarshal(sent, &made)
		valid := map[string]bool{"/git/refs": made.Ref != "" && rp.known(made.SHA), "/pulls": made.Title != "" && made.Head != "" && made.Base != "", "/issues": made.Title != ""}[rest]
		if !valid {
			answer(outcome{}, http.StatusUnprocessableEntity, map[string]string{"message": "Validation Failed"}) // allowed, and the body refused as invalid
			return
		}
		answer(outcome{}, http.StatusCreated, map[string]string{}) // a body GitHub takes makes the thing: Requests holds the 201
	default:
		s.refuse(w, notFound())
	}
}

// pullJSON is p as GitHub's answer of kind has it: a list item, one pull request alone, or a search item.
func (s *Server) pullJSON(p github.Pull, kind string) map[string]any {
	labels := []any{}
	for _, l := range p.Labels {
		labels = append(labels, map[string]string{"name": l})
	}
	out := map[string]any{"number": p.Number, "title": p.Title, "body": p.Body, "html_url": p.URL, "state": p.State, "draft": p.Draft,
		"created_at": p.Created.Format(time.RFC3339), "updated_at": p.Updated.Format(time.RFC3339), "closed_at": stamp(p.Closed),
		"user": map[string]string{"login": p.Author}, "labels": labels}
	if kind == "search" {
		out["repository_url"] = s.api.URL + "/repos/" + string(p.Repo)
		out["pull_request"] = map[string]any{"merged_at": stamp(p.MergedAt)}
		return out
	}
	out["merged_at"] = stamp(p.MergedAt)
	out["merge_commit_sha"] = p.MergeSHA
	out["head"] = map[string]any{"ref": p.Head, "sha": p.HeadSHA, "repo": map[string]string{"full_name": string(p.HeadRepo)}}
	out["base"] = map[string]any{"ref": p.Base, "repo": map[string]string{"full_name": string(p.Repo)}}
	if kind == "one" {
		out["changed_files"], out["additions"], out["deletions"], out["mergeable_state"] = p.Files, p.Additions, p.Deletions, p.Mergeable
	}
	return out
}

func labelJSON(l github.Label) map[string]string {
	return map[string]string{"name": l.Name, "description": l.Description, "color": l.Color}
}

// stamp is t as GitHub writes a time that may be missing: null when it is zero.
func stamp(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Format(time.RFC3339)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// steps is the escaped path rest split at its slashes, each step unescaped, so a name holding an escaped slash stays one step.
func steps(rest string) []string {
	out := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	for i, s := range out {
		out[i] = unescape(s)
	}
	return out
}

func unescape(s string) string {
	out, _ := url.PathUnescape(s)
	return out
}
