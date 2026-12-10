package githubtest

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/internal/fault"
)

// varCap is how many organization variables a list reads: GitHub gives 30 a page, and the adapter reads ten pages.
const varCap = 300

// created is when the first pull request or run was made; each later one an hour after.
var created = time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)

// pull is one pull request a Fake holds, with its reviews.
type pull struct {
	p       github.Pull
	reviews []github.Review
}

// AddPull adds p to r as its newest pull request, adding a public r when it is not there; its Number, when 0, is the next, its Repo is r, HeadRepo r when empty, URL its page, Created an hour after the one before from 2026-02-01, and Updated its Created.
func (f *Fake) AddPull(r github.Repo, p github.Pull) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	if p.Number == 0 {
		p.Number = len(rp.pulls) + 1
	}
	p.Repo = rp.info.Name
	if p.HeadRepo == "" {
		p.HeadRepo = rp.info.Name
	}
	if p.State == "" {
		p.State = "open"
	}
	p.URL = fmt.Sprintf("https://github.com/%s/pull/%d", rp.info.Name, p.Number)
	if p.Created.IsZero() {
		p.Created = created.Add(time.Duration(len(rp.pulls)) * time.Hour)
	}
	if p.Updated.IsZero() {
		p.Updated = p.Created
	}
	p.Merged = !p.MergedAt.IsZero()
	p.Labels = slices.Clone(p.Labels)
	rp.pulls = append(rp.pulls, &pull{p: p})
}

// AddReview adds v to r's pull request n, which must be there.
func (f *Fake) AddReview(r github.Repo, n int, v github.Review) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p := f.repoLocked(r).pull(n); p != nil {
		p.reviews = append(p.reviews, v)
	}
}

// PutLabel adds l to r's labels, adding a public r when it is not there.
func (f *Fake) PutLabel(r github.Repo, l github.Label) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	rp.labels = append(rp.labels, l)
}

// AddBranch adds the branch name at sha to r, adding a public r when it is not there; Ref answers heads/name with sha.
func (f *Fake) AddBranch(r github.Repo, name, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	rp.branches = append(rp.branches, github.Branch{Name: name, SHA: sha})
}

// AddCommit adds c as the newest commit reachable from ref of r, adding a public r when it is not there; Commit finds it by its SHA.
func (f *Fake) AddCommit(r github.Repo, ref string, c github.Commit) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	rp.commits[ref] = append([]github.Commit{c}, rp.commits[ref]...)
}

// SetCompare makes c what Compare answers for base...head of r, adding a public r when it is not there.
func (f *Fake) SetCompare(r github.Repo, base, head string, c github.Comparison) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c.Commits = slices.Clone(c.Commits)
	f.repoLocked(r).compares[base+"..."+head] = c
}

// AddFile puts body at path on ref of r, adding a public r when it is not there; ref "" is r's default branch as it is when the file is read.
func (f *Fake) AddFile(r github.Repo, ref, path string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	if rp.files[ref] == nil {
		rp.files[ref] = map[string][]byte{}
	}
	rp.files[ref][path] = slices.Clone(body)
}

// AddRun adds run to r as its newest workflow run, adding a public r when it is not there; its ID, when 0, is the next, Attempt 1 when 0, and Created an hour after the one before from 2026-02-01.
func (f *Fake) AddRun(r github.Repo, run github.Run) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	if run.ID == 0 {
		f.nextID++
		run.ID = int64(f.nextID)
	}
	if run.Attempt == 0 {
		run.Attempt = 1
	}
	if run.Created.IsZero() {
		run.Created = created.Add(time.Duration(len(rp.runs)) * time.Hour)
	}
	rp.runs = append(rp.runs, run)
}

// AddJob adds j, a job of the run j.RunID, to r, adding a public r when it is not there; its ID, when 0, is the next, and Attempt 1 when 0.
func (f *Fake) AddJob(r github.Repo, j github.Job) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	if j.ID == 0 {
		f.nextID++
		j.ID = int64(f.nextID)
	}
	if j.Attempt == 0 {
		j.Attempt = 1
	}
	j.Labels = slices.Clone(j.Labels)
	rp.jobs = append(rp.jobs, j)
}

// AddCheckRun adds c to the commit sha of r, adding a public r when it is not there.
func (f *Fake) AddCheckRun(r github.Repo, sha string, c github.CheckRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	rp.checks[sha] = append(rp.checks[sha], c)
}

// AddStatus adds s to the commit sha of r, adding a public r when it is not there; the combined State is GitHub's over every status.
func (f *Fake) AddStatus(r github.Repo, sha string, s github.CommitStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	rp.statuses[sha] = append(rp.statuses[sha], s)
}

// SetVariable sets r's Actions variable name to value, adding a public r when it is not there.
func (f *Fake) SetVariable(r github.Repo, name, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repoLocked(r).vars[name] = value
}

// AddOrgVariable adds the organization variable name, which every repository of org sees.
func (f *Fake) AddOrgVariable(org, name, value string) {
	f.set(func() { f.orgVars[org] = append(f.orgVars[org], github.Variable{Name: name, Value: value}) })
}

// AddRunner adds the self-hosted runner r to org.
func (f *Fake) AddRunner(org string, r github.Runner) {
	r.Labels = slices.Clone(r.Labels)
	f.set(func() { f.runners[org] = append(f.runners[org], r) })
}

// ReadOnly makes token, a token GitHub takes, one that reads and is refused every write a permission.
func (f *Fake) ReadOnly(token string) { f.set(func() { f.readOnly[token] = true }) }

// SearchLimited spends the search budget until until: searches are refused for their rate limit, other calls answer.
func (f *Fake) SearchLimited(until time.Time) {
	f.set(func() { f.searchUntil, f.searchRemaining = until, 0 })
}

// writeNeeds is what GitHub names a read-only token's write lacks.
var writeNeeds = []string{"issues=write", "pull_requests=write"}

// searchReset is when the search budget resets: a minute from its first use, as GitHub's does, unless it was spent until later.
func (f *Fake) searchReset() time.Time {
	if !f.searchUntil.IsZero() {
		return f.searchUntil
	}
	return limitReset
}

// gateSearch is how the API answers a search with token before it looks at the words: as gate, but counted against the search budget, not the core one.
func (f *Fake) gateSearch(token string) outcome {
	switch {
	case f.offline:
		return outcome{kind: fault.Offline, said: "the network is down"}
	case token != "" && (f.refused || !f.known(token)):
		return outcome{kind: fault.Token, said: "401 Unauthorized: Bad credentials"}
	}
	f.searched = true
	if f.searchRemaining == 0 {
		return outcome{kind: fault.RateLimited, until: f.searchReset()}
	}
	f.searchRemaining--
	switch {
	case f.need != nil:
		return outcome{kind: fault.NotAllowed, said: "403 Forbidden: Resource not accessible by personal access token", need: f.need}
	case f.broken:
		return outcome{kind: fault.Failed, said: "500 Internal Server Error"}
	}
	return outcome{}
}

// writable is how the API answers a write with token to the repository name, once the call was let through: moved, never followed, when it was renamed; not found as access says; not allowed for a read-only token.
func (f *Fake) writable(name github.Repo, token string) (*repo, outcome) {
	if to, ok := f.moved[name]; ok {
		return nil, outcome{kind: fault.Moved, newName: to}
	}
	r := f.repos[name]
	if o := f.access(name, r, token); o.failed() {
		return nil, o
	}
	if f.readOnly[token] {
		return nil, outcome{kind: fault.NotAllowed, said: "403 Forbidden: Resource not accessible by personal access token", need: writeNeeds}
	}
	return r, outcome{}
}

func (r *repo) pull(n int) *pull {
	for _, p := range r.pulls {
		if p.p.Number == n {
			return p
		}
	}
	return nil
}

func (r *repo) label(name string) int {
	return slices.IndexFunc(r.labels, func(l github.Label) bool { return strings.EqualFold(l.Name, name) })
}

// now is p under its repository's name now, after a rename.
func (r *repo) now(p *pull) github.Pull {
	out := p.p
	out.Repo = r.info.Name
	out.Labels = slices.Clone(out.Labels)
	return out
}

// listed is p as a list answers it: GitHub reckons size and mergeability for one pull request alone.
func listed(p github.Pull) github.Pull {
	p.Labels = slices.Clone(p.Labels)
	p.Files, p.Additions, p.Deletions, p.Mergeable = 0, 0, 0, ""
	return p
}

// searchedPull is p as a search answers it: no branches, merge commit, size or mergeability.
func searchedPull(p github.Pull) github.Pull {
	p = listed(p)
	p.Head, p.HeadSHA, p.HeadRepo, p.Base, p.MergeSHA = "", "", "", "", ""
	return p
}

// pullsOf is r's pull requests flt asks for, newest first, as many as a list reads.
func (r *repo) pullsOf(flt github.PullFilter) []github.Pull {
	all := slices.Clone(r.pulls)
	byUpdated := !flt.Since.IsZero()
	slices.SortStableFunc(all, func(a, b *pull) int {
		if byUpdated {
			return b.p.Updated.Compare(a.p.Updated)
		}
		return b.p.Created.Compare(a.p.Created)
	})
	owner, _, _ := strings.Cut(string(r.info.Name), "/")
	max := flt.Max
	if max <= 0 {
		max = pageCap
	}
	out := []github.Pull{}
	for _, p := range all {
		switch {
		case byUpdated && p.p.Updated.Before(flt.Since):
			return out
		case len(out) == max:
			return out
		case flt.State != "all" && p.p.State != cmpOr(flt.State, "open"),
			flt.Head != "" && (p.p.Head != flt.Head || !strings.HasPrefix(string(p.p.HeadRepo), owner+"/")),
			flt.Base != "" && p.p.Base != flt.Base:
			continue
		}
		out = append(out, listed(r.now(p)))
	}
	return out
}

func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// search is every pull request of the repositories token sees that s's words find, newest created first, or by s's sort: created or updated, desc or asc.
// It knows is:pr, is:open, is:closed, is:merged, is:unmerged, is:draft, repo:, org:, user:, label: (a,b for either; quoted), author:, head:, base: and draft:; any other word must be in the title.
func (f *Fake) search(s github.PullSearch, token string) []github.Pull {
	var all []github.Pull
	for name, rp := range f.repos {
		if f.access(name, rp, token).kind == fault.NotFound {
			continue
		}
		for _, p := range rp.pulls {
			if matches(rp.now(p), s.Q) {
				all = append(all, searchedPull(rp.now(p)))
			}
		}
	}
	when := func(p github.Pull) time.Time { return p.Created }
	if s.Sort == "updated" {
		when = func(p github.Pull) time.Time { return p.Updated }
	}
	slices.SortStableFunc(all, func(a, b github.Pull) int {
		if c := when(b).Compare(when(a)); c != 0 {
			if s.Sort != "" && s.Order == "asc" {
				return -c
			}
			return c
		}
		if c := strings.Compare(string(a.Repo), string(b.Repo)); c != 0 {
			return c
		}
		return b.Number - a.Number
	})
	return all
}

func matches(p github.Pull, q string) bool {
	for _, word := range words(q) {
		key, value, qualified := strings.Cut(word, ":")
		value = strings.Trim(value, `"`)
		owner, _, _ := strings.Cut(string(p.Repo), "/")
		ok := true
		switch {
		case !qualified:
			ok = strings.Contains(strings.ToLower(p.Title), strings.ToLower(strings.Trim(word, `"`)))
		case key == "is":
			ok = map[string]bool{"pr": true, "open": p.State == "open", "closed": p.State == "closed", "merged": p.Merged, "unmerged": !p.Merged && p.State == "closed", "draft": p.Draft}[value]
		case key == "repo":
			ok = strings.EqualFold(string(p.Repo), value)
		case key == "org" || key == "user":
			ok = strings.EqualFold(owner, value)
		case key == "label":
			ok = slices.ContainsFunc(strings.Split(value, ","), func(l string) bool {
				l = strings.Trim(l, `"`)
				return slices.ContainsFunc(p.Labels, func(have string) bool { return strings.EqualFold(have, l) })
			})
		case key == "author":
			ok = strings.EqualFold(p.Author, value)
		case key == "head":
			ok = p.Head == value
		case key == "base":
			ok = p.Base == value
		case key == "draft":
			ok = strconv.FormatBool(p.Draft) == value
		default:
			ok = strings.Contains(strings.ToLower(p.Title), strings.ToLower(word))
		}
		if !ok {
			return false
		}
	}
	return true
}

// words is q split at spaces outside quotes.
func words(q string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	for _, r := range q {
		switch {
		case r == '"':
			quoted = !quoted
			b.WriteRune(r)
		case r == ' ' && !quoted:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(r)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

// orgRepos is every repository of org token sees, by name; not found when org has none at all.
func (f *Fake) orgRepos(org, token string) ([]github.RepoInfo, outcome) {
	out := []github.RepoInfo{}
	known := false
	for name, rp := range f.repos {
		owner, _, _ := strings.Cut(string(name), "/")
		if !strings.EqualFold(owner, org) {
			continue
		}
		known = true
		if f.access(name, rp, token).kind != fault.NotFound {
			out = append(out, rp.info)
		}
	}
	if !known {
		return nil, outcome{kind: fault.NotFound}
	}
	slices.SortFunc(out, func(a, b github.RepoInfo) int { return strings.Compare(string(a.Name), string(b.Name)) })
	return out[:min(len(out), pageCap)], outcome{}
}

// ref is the commit a git ref names: heads/ a branch, tags/ a tag.
func (r *repo) ref(ref string) (string, bool) {
	if name, ok := strings.CutPrefix(ref, "heads/"); ok {
		if i := slices.IndexFunc(r.branches, func(b github.Branch) bool { return b.Name == name }); i >= 0 {
			return r.branches[i].SHA, true
		}
	}
	if name, ok := strings.CutPrefix(ref, "tags/"); ok {
		if i := slices.IndexFunc(r.tags, func(t github.Tag) bool { return t.Name == name }); i >= 0 {
			return r.tags[i].SHA, true
		}
	}
	return "", false
}

// known is whether sha is a commit r holds: a branch's, a tag's, or one of its commits.
func (r *repo) known(sha string) bool {
	_, ok := r.commit(sha)
	return ok || slices.ContainsFunc(r.branches, func(b github.Branch) bool { return b.SHA == sha }) || slices.ContainsFunc(r.tags, func(t github.Tag) bool { return t.SHA == sha })
}

func (r *repo) commit(sha string) (github.Commit, bool) {
	for _, list := range r.commits {
		if i := slices.IndexFunc(list, func(c github.Commit) bool { return c.SHA == sha }); i >= 0 {
			return list[i], true
		}
	}
	return github.Commit{}, false
}

func (r *repo) filesAt(ref string) map[string][]byte {
	if ref == "" {
		ref = r.info.DefaultBranch
	}
	if files := r.files[ref]; files != nil {
		return files
	}
	if ref == r.info.DefaultBranch {
		return r.files[""]
	}
	return nil
}

// dir is what the folder path holds at ref, by name: files, and folders some file is under.
func (r *repo) dir(path, ref string) ([]github.Entry, bool) {
	seen := map[string]github.Entry{}
	for p := range r.filesAt(ref) {
		rest, ok := strings.CutPrefix(p, path+"/")
		if !ok {
			continue
		}
		name, _, deeper := strings.Cut(rest, "/")
		e := github.Entry{Name: name, Path: path + "/" + name, Type: "file"}
		if deeper {
			e.Type = "dir"
		}
		seen[name] = e
	}
	if len(seen) == 0 {
		return nil, false
	}
	out := make([]github.Entry, 0, len(seen))
	for _, e := range seen {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b github.Entry) int { return strings.Compare(a.Name, b.Name) })
	return out, true
}

// runsOf is r's runs flt asks for, newest first, as many as a list reads.
func (r *repo) runsOf(flt github.RunFilter) []github.Run {
	max := flt.Max
	if max <= 0 {
		max = pageCap
	}
	since := flt.Since.UTC().Truncate(24 * time.Hour)
	out := []github.Run{}
	for i := len(r.runs) - 1; i >= 0 && len(out) < max; i-- {
		run := r.runs[i]
		switch {
		case flt.Branch != "" && run.Branch != flt.Branch,
			flt.HeadSHA != "" && run.HeadSHA != flt.HeadSHA,
			flt.Status != "" && run.Status != flt.Status && run.Conclusion != flt.Status,
			flt.Event != "" && run.Event != flt.Event,
			!flt.Since.IsZero() && run.Created.Before(since):
			continue
		}
		out = append(out, run)
	}
	return out
}

// jobsOf is the jobs of run, of its latest attempt alone when latest is set.
func (r *repo) jobsOf(run int64, latest bool) ([]github.Job, bool) {
	i := slices.IndexFunc(r.runs, func(v github.Run) bool { return v.ID == run })
	if i < 0 {
		return nil, false
	}
	out := []github.Job{}
	for _, j := range r.jobs {
		if j.RunID == run && (!latest || j.Attempt == r.runs[i].Attempt) {
			j.Labels = slices.Clone(j.Labels)
			out = append(out, j)
		}
	}
	return out[:min(len(out), pageCap)], true
}

// combined is the commit sha's statuses and GitHub's state over them: failure when one failed or erred, pending when one is pending or there are none, else success.
func (r *repo) combined(sha string) github.CombinedStatus {
	out := github.CombinedStatus{State: "success", Statuses: slices.Clone(r.statuses[sha])}
	if out.Statuses == nil {
		out.Statuses = []github.CommitStatus{}
	}
	if len(out.Statuses) == 0 {
		out.State = "pending"
	}
	for _, s := range out.Statuses {
		switch s.State {
		case "failure", "error":
			out.State = "failure"
			return out
		case "pending":
			out.State = "pending"
		}
	}
	return out
}

func (f *Fake) orgVarsOf(r github.Repo) []github.Variable {
	owner, _, _ := strings.Cut(string(r), "/")
	out := slices.Clone(f.orgVars[owner])
	if out == nil {
		out = []github.Variable{}
	}
	return out[:min(len(out), varCap)]
}

// onRepo is read's answer on the repository args[0] names, as the API answers the Fake's client: the call started, gated, the repository found, a rename told.
func onRepo[T any](ctx context.Context, f *Fake, call string, args []string, read func(*repo) (T, outcome)) (T, error) {
	var zero T
	if _, err := github.ParseRepo(args[0]); err != nil {
		return zero, err
	}
	token, fail, err := f.start(ctx, call, args...)
	if err != nil {
		return zero, err
	}
	f.mu.Lock()
	o := f.gate(token)
	var out T
	var rp *repo
	var renamed github.Repo
	if !o.failed() {
		rp, renamed, o = f.find(github.Repo(args[0]), token)
	}
	if !o.failed() {
		out, o = read(rp)
	}
	f.mu.Unlock()
	if o.failed() {
		return zero, fail(o)
	}
	f.tell(github.Repo(args[0]), renamed)
	return out, nil
}

// onOrg is read's answer on the organization org, as the API answers the Fake's client.
func onOrg[T any](ctx context.Context, f *Fake, call, org string, read func(token string) (T, outcome)) (T, error) {
	var zero T
	if _, err := github.ParseOrg(org); err != nil {
		return zero, err
	}
	token, fail, err := f.start(ctx, call, org)
	if err != nil {
		return zero, err
	}
	f.mu.Lock()
	o := f.gate(token)
	var out T
	if !o.failed() {
		out, o = read(token)
	}
	f.mu.Unlock()
	if o.failed() {
		return zero, fail(o)
	}
	return out, nil
}

// write is change made on the repository args[0] names, as the API answers a write of the Fake's client: refused without a token, without asking; moved, never followed.
func (f *Fake) write(ctx context.Context, call string, args []string, change func(*repo) outcome) error {
	if _, err := github.ParseRepo(args[0]); err != nil {
		return err
	}
	source := f.WriteToken
	if source == nil {
		source = f.Token
	}
	token, fail, err := f.startWith(ctx, source, call, args...)
	if err != nil {
		return err
	}
	if token == "" {
		return fail(outcome{kind: fault.Token})
	}
	f.mu.Lock()
	o := f.gate(token)
	var rp *repo
	if !o.failed() {
		rp, o = f.writable(github.Repo(args[0]), token)
	}
	if !o.failed() {
		o = change(rp)
	}
	f.mu.Unlock()
	if o.failed() {
		return fail(o)
	}
	return nil
}

func notFound() outcome { return outcome{kind: fault.NotFound} }

// unsafe is the refusal of the first of args, names going into a GitHub path as name, that would leave it.
func unsafe(name string, args ...string) error {
	for _, a := range args {
		if f := fault.Unsafe(name, a); f != nil {
			return f
		}
	}
	return nil
}

// OrgRepos is every repository of org the token sees.
func (f *Fake) OrgRepos(ctx context.Context, org string) ([]github.RepoInfo, error) {
	return onOrg(ctx, f, fault.OrgRepos, org, func(token string) ([]github.RepoInfo, outcome) { return f.orgRepos(org, token) })
}

// Pulls is r's pull requests flt asks for, newest first.
func (f *Fake) Pulls(ctx context.Context, r github.Repo, flt github.PullFilter) ([]github.Pull, error) {
	return onRepo(ctx, f, fault.Pulls, []string{string(r)}, func(rp *repo) ([]github.Pull, outcome) { return rp.pullsOf(flt), outcome{} })
}

// Pull is r's pull request n, with its size and mergeability.
func (f *Fake) Pull(ctx context.Context, r github.Repo, n int) (github.Pull, error) {
	return onRepo(ctx, f, fault.Pull, []string{string(r), strconv.Itoa(n)}, func(rp *repo) (github.Pull, outcome) {
		if p := rp.pull(n); p != nil {
			return rp.now(p), outcome{}
		}
		return github.Pull{}, notFound()
	})
}

// Reviews is every review of r's pull request n, oldest first.
func (f *Fake) Reviews(ctx context.Context, r github.Repo, n int) ([]github.Review, error) {
	return onRepo(ctx, f, fault.Reviews, []string{string(r), strconv.Itoa(n)}, func(rp *repo) ([]github.Review, outcome) {
		if p := rp.pull(n); p != nil {
			return append([]github.Review{}, p.reviews[:min(len(p.reviews), pageCap)]...), outcome{}
		}
		return nil, notFound()
	})
}

// SearchPulls is the pull requests s finds, as search says.
func (f *Fake) SearchPulls(ctx context.Context, s github.PullSearch) (github.Found, error) {
	token, fail, err := f.start(ctx, fault.SearchPulls, s.Q)
	if err != nil {
		return github.Found{}, err
	}
	max := s.Max
	if max <= 0 {
		max = pageCap
	}
	f.mu.Lock()
	o := f.gateSearch(token)
	var all []github.Pull
	if !o.failed() {
		all = f.search(s, token)
	}
	f.mu.Unlock()
	if o.failed() {
		return github.Found{}, fail(o)
	}
	return github.Found{Pulls: append([]github.Pull{}, all[:min(len(all), max, pageCap)]...), Total: len(all)}, nil
}

// Branches is every branch of r.
func (f *Fake) Branches(ctx context.Context, r github.Repo) ([]github.Branch, error) {
	return onRepo(ctx, f, fault.Branches, []string{string(r)}, func(rp *repo) ([]github.Branch, outcome) {
		return append([]github.Branch{}, rp.branches[:min(len(rp.branches), pageCap)]...), outcome{}
	})
}

// Commits is at most max commits reachable from ref, newest first.
func (f *Fake) Commits(ctx context.Context, r github.Repo, ref string, max int) ([]github.Commit, error) {
	if max <= 0 {
		max = pageCap
	}
	return onRepo(ctx, f, fault.Commits, []string{string(r), ref}, func(rp *repo) ([]github.Commit, outcome) {
		list, ok := rp.commits[cmpOr(ref, rp.info.DefaultBranch)]
		if !ok {
			return nil, notFound()
		}
		return append([]github.Commit{}, list[:min(len(list), max, pageCap)]...), outcome{}
	})
}

// Commit is the git commit sha.
func (f *Fake) Commit(ctx context.Context, r github.Repo, sha string) (github.Commit, error) {
	if err := f.checked(r, "commit", sha); err != nil {
		return github.Commit{}, err
	}
	return onRepo(ctx, f, fault.Commit, []string{string(r), sha}, func(rp *repo) (github.Commit, outcome) {
		if c, ok := rp.commit(sha); ok {
			return c, outcome{}
		}
		return github.Commit{}, notFound()
	})
}

// Compare is base...head with at most max of its commits.
func (f *Fake) Compare(ctx context.Context, r github.Repo, base, head string, max int) (github.Comparison, error) {
	if err := f.checked(r, "branch, tag or commit", base, head); err != nil {
		return github.Comparison{}, err
	}
	if max <= 0 {
		max = pageCap
	}
	return onRepo(ctx, f, fault.Compare, []string{string(r), base, head}, func(rp *repo) (github.Comparison, outcome) {
		c, ok := rp.compares[base+"..."+head]
		if !ok {
			return github.Comparison{}, notFound()
		}
		c.Commits = append([]string{}, c.Commits[:min(len(c.Commits), max, pageCap)]...)
		return c, outcome{}
	})
}

// Ref is the commit the git ref names.
func (f *Fake) Ref(ctx context.Context, r github.Repo, ref string) (string, error) {
	if err := f.checked(r, "git ref", ref); err != nil {
		return "", err
	}
	return onRepo(ctx, f, fault.Ref, []string{string(r), ref}, func(rp *repo) (string, outcome) {
		if sha, ok := rp.ref(ref); ok {
			return sha, outcome{}
		}
		return "", notFound()
	})
}

// Contents is the file path at ref.
func (f *Fake) Contents(ctx context.Context, r github.Repo, path, ref string) ([]byte, error) {
	if err := f.checked(r, "path", path); err != nil {
		return nil, err
	}
	return onRepo(ctx, f, fault.Contents, []string{string(r), path, ref}, func(rp *repo) ([]byte, outcome) {
		if body, ok := rp.filesAt(ref)[path]; ok {
			return slices.Clone(body), outcome{}
		}
		if _, ok := rp.dir(path, ref); ok {
			return nil, outcome{kind: fault.Failed, said: path + ": it is a dir given as \"\", not a file in base64"}
		}
		return nil, notFound()
	})
}

// Dir is what the folder path holds at ref.
func (f *Fake) Dir(ctx context.Context, r github.Repo, path, ref string) ([]github.Entry, error) {
	if err := f.checked(r, "path", path); err != nil {
		return nil, err
	}
	return onRepo(ctx, f, fault.Dir, []string{string(r), path, ref}, func(rp *repo) ([]github.Entry, outcome) {
		if entries, ok := rp.dir(path, ref); ok {
			return entries, outcome{}
		}
		return nil, notFound()
	})
}

// Runs is r's workflow runs flt asks for, newest first.
func (f *Fake) Runs(ctx context.Context, r github.Repo, flt github.RunFilter) ([]github.Run, error) {
	return onRepo(ctx, f, fault.Runs, []string{string(r)}, func(rp *repo) ([]github.Run, outcome) { return rp.runsOf(flt), outcome{} })
}

// Jobs is every job of r's run, of its latest attempt alone when latest is set.
func (f *Fake) Jobs(ctx context.Context, r github.Repo, run int64, latest bool) ([]github.Job, error) {
	return onRepo(ctx, f, fault.Jobs, []string{string(r), strconv.FormatInt(run, 10)}, func(rp *repo) ([]github.Job, outcome) {
		if jobs, ok := rp.jobsOf(run, latest); ok {
			return jobs, outcome{}
		}
		return nil, notFound()
	})
}

// CheckRuns is every check run of the commit sha.
func (f *Fake) CheckRuns(ctx context.Context, r github.Repo, sha string) ([]github.CheckRun, error) {
	if err := f.checked(r, "commit", sha); err != nil {
		return nil, err
	}
	return onRepo(ctx, f, fault.CheckRuns, []string{string(r), sha}, func(rp *repo) ([]github.CheckRun, outcome) {
		return append([]github.CheckRun{}, rp.checks[sha][:min(len(rp.checks[sha]), pageCap)]...), outcome{}
	})
}

// Status is the combined status of the commit sha.
func (f *Fake) Status(ctx context.Context, r github.Repo, sha string) (github.CombinedStatus, error) {
	if err := f.checked(r, "commit", sha); err != nil {
		return github.CombinedStatus{}, err
	}
	return onRepo(ctx, f, fault.Status, []string{string(r), sha}, func(rp *repo) (github.CombinedStatus, outcome) { return rp.combined(sha), outcome{} })
}

// Variable is the value of r's Actions variable name.
func (f *Fake) Variable(ctx context.Context, r github.Repo, name string) (string, error) {
	if err := f.checkedName(r, "variable", name); err != nil {
		return "", err
	}
	return onRepo(ctx, f, fault.Variable, []string{string(r), name}, func(rp *repo) (string, outcome) {
		if v, ok := rp.vars[name]; ok {
			return v, outcome{}
		}
		return "", notFound()
	})
}

// OrgVariables is every organization variable r sees.
func (f *Fake) OrgVariables(ctx context.Context, r github.Repo) ([]github.Variable, error) {
	return onRepo(ctx, f, fault.OrgVariables, []string{string(r)}, func(rp *repo) ([]github.Variable, outcome) { return f.orgVarsOf(rp.info.Name), outcome{} })
}

// Runners is every self-hosted runner of org.
func (f *Fake) Runners(ctx context.Context, org string) ([]github.Runner, error) {
	return onOrg(ctx, f, fault.Runners, org, func(string) ([]github.Runner, outcome) { return f.runnersOf(org), outcome{} })
}

func (f *Fake) runnersOf(org string) []github.Runner {
	out := []github.Runner{}
	for _, r := range f.runners[org][:min(len(f.runners[org]), pageCap)] {
		r.Labels = append([]string{}, r.Labels...)
		out = append(out, r)
	}
	return out
}

// RepoLabels is every label of r.
func (f *Fake) RepoLabels(ctx context.Context, r github.Repo) ([]github.Label, error) {
	return onRepo(ctx, f, fault.RepoLabels, []string{string(r)}, func(rp *repo) ([]github.Label, outcome) {
		return append([]github.Label{}, rp.labels[:min(len(rp.labels), pageCap)]...), outcome{}
	})
}

// Label is r's label name.
func (f *Fake) Label(ctx context.Context, r github.Repo, name string) (github.Label, error) {
	if err := f.checkedName(r, "label", name); err != nil {
		return github.Label{}, err
	}
	return onRepo(ctx, f, fault.Label, []string{string(r), name}, func(rp *repo) (github.Label, outcome) {
		if i := rp.label(name); i >= 0 {
			return rp.labels[i], outcome{}
		}
		return github.Label{}, notFound()
	})
}

// PullLabels is the names of the labels on r's pull request n.
func (f *Fake) PullLabels(ctx context.Context, r github.Repo, n int) ([]string, error) {
	return onRepo(ctx, f, fault.PullLabels, []string{string(r), strconv.Itoa(n)}, func(rp *repo) ([]string, outcome) {
		if p := rp.pull(n); p != nil {
			return append([]string{}, p.p.Labels...), outcome{}
		}
		return nil, notFound()
	})
}

// CreateLabel makes l in r.
func (f *Fake) CreateLabel(ctx context.Context, r github.Repo, l github.Label) error {
	if err := f.checkedName(r, "label", l.Name); err != nil {
		return err
	}
	return f.write(ctx, fault.CreateLabel, []string{string(r), l.Name}, func(rp *repo) outcome { return rp.create(l) })
}

func (r *repo) create(l github.Label) outcome {
	if r.label(l.Name) >= 0 {
		return outcome{kind: fault.Duplicate}
	}
	r.labels = append(r.labels, l)
	return outcome{}
}

// EditLabel changes r's label name as e says.
func (f *Fake) EditLabel(ctx context.Context, r github.Repo, name string, e github.LabelEdit) error {
	if err := f.checkedName(r, "label", name); err != nil {
		return err
	}
	return f.write(ctx, fault.EditLabel, []string{string(r), name}, func(rp *repo) outcome { return rp.edit(name, e) })
}

func (r *repo) edit(name string, e github.LabelEdit) outcome {
	i := r.label(name)
	if i < 0 {
		return notFound()
	}
	l := &r.labels[i]
	if e.Name != nil && !strings.EqualFold(*e.Name, l.Name) {
		if r.label(*e.Name) >= 0 {
			return outcome{kind: fault.Duplicate}
		}
		for _, p := range r.pulls {
			if j := slices.IndexFunc(p.p.Labels, func(have string) bool { return strings.EqualFold(have, l.Name) }); j >= 0 {
				p.p.Labels[j] = *e.Name
			}
		}
		l.Name = *e.Name
	}
	if e.Description != nil {
		l.Description = *e.Description
	}
	if e.Color != nil {
		l.Color = *e.Color
	}
	return outcome{}
}

// AddLabel puts the label name on r's pull request n, making it in r first, as GitHub does, when r has none by that name.
func (f *Fake) AddLabel(ctx context.Context, r github.Repo, n int, name string) error {
	if err := f.checkedName(r, "label", name); err != nil {
		return err
	}
	return f.write(ctx, fault.AddLabel, []string{string(r), strconv.Itoa(n), name}, func(rp *repo) outcome { return rp.add(n, name) })
}

func (r *repo) add(n int, name string) outcome {
	p := r.pull(n)
	if p == nil {
		return notFound()
	}
	i := r.label(name)
	if i < 0 {
		r.labels = append(r.labels, github.Label{Name: name, Color: "ededed"})
		i = len(r.labels) - 1
	}
	if !slices.ContainsFunc(p.p.Labels, func(have string) bool { return strings.EqualFold(have, name) }) {
		p.p.Labels = append(p.p.Labels, r.labels[i].Name)
	}
	return outcome{}
}

// RemoveLabel takes the label name off r's pull request n.
func (f *Fake) RemoveLabel(ctx context.Context, r github.Repo, n int, name string) error {
	if err := f.checkedName(r, "label", name); err != nil {
		return err
	}
	return f.write(ctx, fault.RemoveLabel, []string{string(r), strconv.Itoa(n), name}, func(rp *repo) outcome { return rp.remove(n, name) })
}

func (r *repo) remove(n int, name string) outcome {
	p := r.pull(n)
	if p == nil {
		return notFound()
	}
	j := slices.IndexFunc(p.p.Labels, func(have string) bool { return strings.EqualFold(have, name) })
	if j < 0 {
		return notFound()
	}
	p.p.Labels = slices.Delete(p.p.Labels, j, j+1)
	return outcome{}
}

// probed are the permissions Probe answers, in GitHub's token-page words, and whether a write of each is asked.
var probed = []struct {
	permission string
	write      bool
}{{"Contents", true}, {"Pull requests", true}, {"Issues", true}, {"Actions", false}, {"Variables", false}}

// Probe is what the Fake's client may read and write in r: every read of a repository it sees, and the writes its write token is not read-only for.
func (f *Fake) Probe(ctx context.Context, r github.Repo) ([]github.Access, error) {
	source := f.WriteToken
	if source == nil {
		source = f.Token
	}
	write := ""
	if source != nil {
		var err error
		if write, err = source.Token(ctx); err != nil {
			write = ""
		}
	}
	return onRepo(ctx, f, fault.Probe, []string{string(r)}, func(rp *repo) ([]github.Access, outcome) {
		out := make([]github.Access, len(probed))
		for i, p := range probed {
			asked := p.write && write != ""
			out[i] = github.Access{Permission: p.permission, Read: true, Write: asked && f.known(write) && !f.refused && !f.readOnly[write], WriteAsked: asked}
		}
		return out, outcome{}
	})
}

// checked refuses r unless it is owner/name, and each of args, a name going into a GitHub path, when it would leave it, as the port does.
func (f *Fake) checked(r github.Repo, name string, args ...string) error {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return err
	}
	return unsafe(name, args...)
}

// checkedName is checked for a name that goes into a GitHub path as one step.
func (f *Fake) checkedName(r github.Repo, name, arg string) error {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return err
	}
	if refused := fault.UnsafeName(name, arg); refused != nil {
		return refused
	}
	return nil
}
