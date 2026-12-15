package githubtest

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/problem"
)

const (
	org      = "nayweelabs"
	readOnly = "github_pat_read"
	writer   = "github_pat_write"
)

func strp(s string) *string { return &s }

// work is world with a repository's pull requests, labels, git and Actions, and a read-only and a write token.
func work() *Fake {
	f := world()
	f.AddAccount(readOnly, github.Account{Login: "reader", FineGrained: true})
	f.AddAccount(writer, github.Account{Login: "elderlygate-ai", FineGrained: true})
	f.ReadOnly(readOnly)
	f.PutLabel(pub, github.Label{Name: "epic:port", Description: "the port", Color: "0e8a16"})
	f.PutLabel(pub, github.Label{Name: "feature:pulls", Color: "1d76db"})
	f.AddPull(pub, github.Pull{Title: "first", Author: "owner", Head: "feat/one", HeadSHA: "a1", Base: "main", State: "closed",
		MergedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), MergeSHA: "m1", Labels: []string{"epic:port"}, Updated: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)})
	f.AddPull(pub, github.Pull{Title: "second", Author: "elderlygate-ai", Head: "feat/two", HeadSHA: "b2", Base: "main", Draft: true,
		Labels: []string{"epic:port", "feature:pulls"}, Files: 3, Additions: 40, Deletions: 2, Mergeable: "clean", Updated: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)})
	f.AddPull(pub, github.Pull{Title: "third", Author: "owner", Head: "fix/three", HeadSHA: "c3", Base: "epic/port", Updated: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)})
	f.AddReview(pub, 2, github.Review{Author: "owner", State: "CHANGES_REQUESTED", Submitted: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)})
	f.AddReview(pub, 2, github.Review{Author: "owner", State: "APPROVED", Submitted: time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)})
	return f
}

func orgRepos(t *testing.T, h Harness) {
	f := world()
	for i := range 150 {
		f.AddRepo(github.RepoInfo{Name: github.Repo(fmt.Sprintf("%s/r%03d", org, i)), DefaultBranch: "main", Archived: i == 7})
	}
	f.Hidden("nayweelabs/r001", classic)
	got, err := h.open(t, f, withToken(classic), nil).OrgRepos(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	names := map[github.Repo]github.RepoInfo{}
	for _, r := range got {
		names[r.Name] = r
	}
	if len(got) != 151 || names[priv].DefaultBranch != "trunk" || !names[priv].Private || !names["nayweelabs/r007"].Archived {
		t.Fatalf("OrgRepos read %d; want all 152 but the one hidden, private ones with them", len(got))
	}
	if _, ok := names["nayweelabs/r001"]; ok {
		t.Error("OrgRepos listed a repository hidden from the token")
	}
	without, err := h.open(t, f, nil, nil).OrgRepos(ctx, org)
	if err != nil || len(without) != 151 || slices.ContainsFunc(without, func(r github.RepoInfo) bool { return r.Private }) {
		t.Fatalf("OrgRepos without a token = %d, %v; want the 151 public ones", len(without), err)
	}
	_, err = h.open(t, f, withToken(classic), nil).OrgRepos(ctx, "nowhere")
	failure(t, err, problem.TypeNotFound, "", "the repositories of nowhere were not found with the token; check what it can see: "+fixWords)
	_, err = h.open(t, f, withToken(classic), nil).OrgRepos(ctx, "a/b")
	failure(t, err, problem.TypeRefused, "", "without a slash")
}

func numbers(ps []github.Pull) []int {
	out := []int{}
	for _, p := range ps {
		out = append(out, p.Number)
	}
	return out
}

func pulls(t *testing.T, h Harness) {
	g := h.open(t, work(), withToken(classic), nil)
	cases := []struct {
		f    github.PullFilter
		want []int
	}{
		{github.PullFilter{}, []int{3, 2}},
		{github.PullFilter{State: "closed"}, []int{1}},
		{github.PullFilter{State: "all"}, []int{3, 2, 1}},
		{github.PullFilter{State: "all", Head: "feat/two"}, []int{2}},
		{github.PullFilter{State: "all", Base: "main"}, []int{2, 1}},
		{github.PullFilter{State: "all", Since: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC)}, []int{3, 2}},
		{github.PullFilter{State: "all", Max: 1}, []int{3}},
	}
	for _, c := range cases {
		got, err := g.Pulls(ctx, pub, c.f)
		if err != nil || !slices.Equal(numbers(got), c.want) {
			t.Errorf("Pulls(%+v) = %v, %v; want %v", c.f, numbers(got), err, c.want)
		}
	}
	all, _ := g.Pulls(ctx, pub, github.PullFilter{State: "all"})
	first := all[2]
	if first.Repo != pub || first.Title != "first" || first.Author != "owner" || !first.Merged || first.MergeSHA != "m1" || first.Head != "feat/one" || first.HeadSHA != "a1" ||
		first.HeadRepo != pub || first.Base != "main" || first.URL == "" || !slices.Equal(first.Labels, []string{"epic:port"}) || first.Created.IsZero() {
		t.Errorf("listed pull = %+v; lost a field", first)
	}
	if all[1].Files != 0 || all[1].Mergeable != "" {
		t.Errorf("a listed pull has size %d, mergeable %q; GitHub reckons those for one alone", all[1].Files, all[1].Mergeable)
	}
	one, err := g.Pull(ctx, pub, 2)
	if err != nil || !one.Draft || one.Files != 3 || one.Additions != 40 || one.Deletions != 2 || one.Mergeable != "clean" || len(one.Labels) != 2 {
		t.Fatalf("Pull(2) = %+v, %v; want its size and mergeability", one, err)
	}
	_, err = g.Pull(ctx, pub, 99)
	failure(t, err, problem.TypeNotFound, "", "pull request "+string(pub)+"#99 was not found with the token; check what it can see: "+fixWords)
	const old, now = github.Repo("nayweelabs/was"), github.Repo("nayweelabs/is")
	f := work()
	f.AddPull(old, github.Pull{Title: "moved", Head: "x"})
	f.Moved(old, now)
	var told []github.Repo
	moved, err := h.open(t, f, withToken(classic), func(o, n github.Repo) { told = append(told, n) }).Pulls(ctx, old, github.PullFilter{})
	if err != nil || len(moved) != 1 || moved[0].Repo != now || len(told) == 0 || told[0] != now {
		t.Fatalf("Pulls of a renamed repository = %+v, %v, told %v; want it under %s, told", moved, err, told, now)
	}
}

func reviews(t *testing.T, h Harness) {
	g := h.open(t, work(), withToken(classic), nil)
	got, err := g.Reviews(ctx, pub, 2)
	if err != nil || len(got) != 2 || got[1] != (github.Review{Author: "owner", State: "APPROVED", Submitted: time.Date(2026, 4, 3, 0, 0, 0, 0, time.UTC)}) {
		t.Fatalf("Reviews = %+v, %v", got, err)
	}
	if none, err := g.Reviews(ctx, pub, 3); err != nil || len(none) != 0 {
		t.Fatalf("Reviews of one with none = %+v, %v", none, err)
	}
	_, err = g.Reviews(ctx, pub, 99)
	failure(t, err, problem.TypeNotFound, "", "the reviews of "+string(pub)+"#99 were not found with the token; check what it can see: "+fixWords)
}

func search(t *testing.T, h Harness) {
	f := work()
	f.AddPull(priv, github.Pull{Title: "secret", Author: "owner", Labels: []string{"epic:port"}, Created: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), Updated: time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)})
	g := h.open(t, f, withToken(classic), nil)
	cases := []struct {
		q    string
		want []string
	}{
		{"org:nayweelabs label:epic:port", []string{"secret", "second", "first"}},
		{"repo:nayweelabs/public is:merged", []string{"first"}},
		{"org:nayweelabs is:open author:owner", []string{"secret", "third"}},
		{`org:nayweelabs label:"feature:pulls","epic:none"`, []string{"second"}},
		{"org:nayweelabs is:draft", []string{"second"}},
		{"org:nayweelabs thi", []string{"third"}},
	}
	for _, c := range cases {
		found, err := g.SearchPulls(ctx, github.PullSearch{Q: c.q})
		var titles []string
		for _, p := range found.Pulls {
			titles = append(titles, p.Title)
		}
		if err != nil || !slices.Equal(titles, c.want) || found.Total != len(c.want) {
			t.Errorf("SearchPulls(%q) = %v of %d, %v; want %v", c.q, titles, found.Total, err, c.want)
		}
	}
	found, err := g.SearchPulls(ctx, github.PullSearch{Q: "repo:nayweelabs/public is:merged"})
	if err != nil || len(found.Pulls) != 1 || found.Pulls[0].Repo != pub || found.Pulls[0].Number != 1 || !found.Pulls[0].Merged || found.Pulls[0].MergedAt.IsZero() {
		t.Fatalf("a found pull = %+v, %v; want its repository, number and merge", found.Pulls, err)
	}
	two, err := g.SearchPulls(ctx, github.PullSearch{Q: "org:nayweelabs", Max: 2})
	if err != nil || len(two.Pulls) != 2 || two.Total != 4 {
		t.Fatalf("SearchPulls max 2 = %d of %d, %v; want 2 of 4", len(two.Pulls), two.Total, err)
	}
	sorted := []struct {
		s    github.PullSearch
		want []string
	}{
		{github.PullSearch{Q: "org:nayweelabs", Sort: "updated", Max: 2}, []string{"third", "second"}},
		{github.PullSearch{Q: "org:nayweelabs", Sort: "updated", Order: "asc"}, []string{"secret", "first", "second", "third"}},
	}
	for _, c := range sorted {
		found, err := g.SearchPulls(ctx, c.s)
		var titles []string
		for _, p := range found.Pulls {
			titles = append(titles, p.Title)
		}
		if err != nil || !slices.Equal(titles, c.want) || found.Total != 4 {
			t.Errorf("SearchPulls(%+v) = %v of %d, %v; want %v of 4", c.s, titles, found.Total, err, c.want)
		}
	}
	var search github.Limit
	for _, l := range g.Limits() {
		if l.Resource == "search" {
			search = l
		}
	}
	if search.Remaining != 30-10 || search.Reset.IsZero() {
		t.Errorf("Limits = %+v; want search with 20 of 30 left after 10 searches", g.Limits())
	}
	hidden, err := h.open(t, f, nil, nil).SearchPulls(ctx, github.PullSearch{Q: "label:epic:port"})
	if err != nil || hidden.Total != 2 {
		t.Fatalf("SearchPulls without a token found %d, %v; want the 2 public ones", hidden.Total, err)
	}
}

func searchLimited(t *testing.T, h Harness) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	f := work()
	f.SearchLimited(until)
	g := h.open(t, f, withToken(classic), nil)
	for range 2 {
		_, err := g.SearchPulls(ctx, github.PullSearch{Q: "org:nayweelabs"})
		got := failure(t, err, problem.TypeRefused, github.ReasonRateLimited, "asked again after "+until.Local().Format("15:04:05"))
		if !got.Until.Equal(until) {
			t.Fatalf("Until = %v; want %v", got.Until, until)
		}
	}
	if _, err := g.Pulls(ctx, pub, github.PullFilter{}); err != nil {
		t.Fatalf("Pulls while search is spent = %v; want it answered", err)
	}
}

func code(t *testing.T, h Harness) {
	f := world()
	f.AddBranch(priv, "trunk", "t1")
	f.AddBranch(priv, "feat/x", "x1")
	f.AddTag(priv, "v0.1.0", "v1")
	day := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		f.AddCommit(priv, "trunk", github.Commit{SHA: fmt.Sprintf("c%d", i), Tree: fmt.Sprintf("tree%d", i), Date: day.Add(time.Duration(i) * time.Hour)})
	}
	f.AddCommit(priv, "feat/x", github.Commit{SHA: "x1", Tree: "treex", Date: day})
	var shas []string
	for i := range 150 {
		shas = append(shas, fmt.Sprintf("s%03d", i))
	}
	f.SetCompare(priv, "trunk", "feat/x", github.Comparison{Status: "ahead", AheadBy: 150, Total: 150, Commits: shas})
	g := h.open(t, f, withToken(classic), nil)
	branches, err := g.Branches(ctx, priv)
	if err != nil || !slices.Equal(branches, []github.Branch{{Name: "trunk", SHA: "t1"}, {Name: "feat/x", SHA: "x1"}}) {
		t.Fatalf("Branches = %+v, %v", branches, err)
	}
	commits, err := g.Commits(ctx, priv, "", 0)
	if err != nil || len(commits) != 3 || commits[0] != (github.Commit{SHA: "c2", Tree: "tree2", Date: day.Add(2 * time.Hour)}) {
		t.Fatalf("Commits of the default branch = %+v, %v; want newest first", commits, err)
	}
	if two, err := g.Commits(ctx, priv, "trunk", 2); err != nil || len(two) != 2 || two[1].SHA != "c1" {
		t.Fatalf("Commits max 2 = %+v, %v", two, err)
	}
	if one, err := g.Commit(ctx, priv, "x1"); err != nil || one != (github.Commit{SHA: "x1", Tree: "treex", Date: day}) {
		t.Fatalf("Commit = %+v, %v", one, err)
	}
	_, err = g.Commit(ctx, priv, "nope")
	failure(t, err, problem.TypeNotFound, "", "commit nope of "+string(priv)+" was not found with the token; check what it can see: "+fixWords)
	cmp, err := g.Compare(ctx, priv, "trunk", "feat/x", 0)
	if err != nil || cmp.Status != "ahead" || cmp.AheadBy != 150 || cmp.Total != 150 || !slices.Equal(cmp.Commits, shas) {
		t.Fatalf("Compare = %s ahead %d of %d with %d commits, %v; want all 150 across pages", cmp.Status, cmp.AheadBy, cmp.Total, len(cmp.Commits), err)
	}
	if one, err := g.Compare(ctx, priv, "trunk", "feat/x", 1); err != nil || len(one.Commits) != 1 || one.AheadBy != 150 {
		t.Fatalf("Compare max 1 = %+v, %v", one, err)
	}
	_, err = g.Compare(ctx, priv, "trunk", "nowhere", 0)
	failure(t, err, problem.TypeNotFound, "", "trunk...nowhere in "+string(priv)+" was not found with the token; check what it can see: "+fixWords)
	for ref, want := range map[string]string{"heads/trunk": "t1", "heads/feat/x": "x1", "tags/v0.1.0": "v1"} {
		if sha, err := g.Ref(ctx, priv, ref); err != nil || sha != want {
			t.Errorf("Ref(%s) = %q, %v; want %s", ref, sha, err, want)
		}
	}
	_, err = g.Ref(ctx, priv, "heads/gone")
	failure(t, err, problem.TypeNotFound, "", "heads/gone of "+string(priv)+" was not found with the token; check what it can see: "+fixWords)
}

func contents(t *testing.T, h Harness) {
	f := world()
	f.AddFile(priv, "", "go.mod", []byte("module x\n"))
	f.AddFile(priv, "", ".github/workflows/ci.yml", []byte("on: push\n"))
	f.AddFile(priv, "", ".github/workflows/sub/x.yml", []byte("x"))
	f.AddFile(priv, "v0.1.0", "package.json", []byte(`{"name":"x"}`))
	g := h.open(t, f, withToken(classic), nil)
	if body, err := g.Contents(ctx, priv, "go.mod", ""); err != nil || string(body) != "module x\n" {
		t.Fatalf("Contents(go.mod) = %q, %v", body, err)
	}
	if body, err := g.Contents(ctx, priv, "package.json", "v0.1.0"); err != nil || string(body) != `{"name":"x"}` {
		t.Fatalf("Contents(package.json at v0.1.0) = %q, %v", body, err)
	}
	_, err := g.Contents(ctx, priv, "package.json", "")
	failure(t, err, problem.TypeNotFound, "", "package.json of "+string(priv)+" at the default branch was not found with the token; check what it can see: "+fixWords)
	_, err = g.Contents(ctx, priv, ".github/workflows", "")
	failure(t, err, problem.TypeFailed, github.ReasonFailed, "try again later")
	entries, err := g.Dir(ctx, priv, ".github/workflows", "")
	want := []github.Entry{{Name: "ci.yml", Path: ".github/workflows/ci.yml", Type: "file"}, {Name: "sub", Path: ".github/workflows/sub", Type: "dir"}}
	if err != nil || !slices.Equal(entries, want) {
		t.Fatalf("Dir = %+v, %v; want %+v", entries, err, want)
	}
	_, err = g.Dir(ctx, priv, "docs", "")
	failure(t, err, problem.TypeNotFound, "", "the folder docs of "+string(priv)+" at the default branch was not found with the token; check what it can see: "+fixWords)
}

func unsafeArgs(t *testing.T, h Harness) {
	g := h.open(t, work(), withToken(classic), nil)
	for _, bad := range []string{"", "..", "a/../b", "/x", "a//b"} {
		calls := map[string]error{}
		_, calls["Contents"] = g.Contents(ctx, pub, bad, "")
		_, calls["Dir"] = g.Dir(ctx, pub, bad, "")
		_, calls["Ref"] = g.Ref(ctx, pub, bad)
		_, calls["Compare"] = g.Compare(ctx, pub, "main", bad, 0)
		_, calls["Commit"] = g.Commit(ctx, pub, bad)
		_, calls["CheckRuns"] = g.CheckRuns(ctx, pub, bad)
		_, calls["Status"] = g.Status(ctx, pub, bad)
		for name, err := range calls {
			if err == nil {
				t.Fatalf("%s(%q) was asked; want it refused", name, bad)
			}
			failure(t, err, problem.TypeRefused, "", "it has an empty, . or .. step")
		}
	}
	for _, bad := range []string{"", ".", ".."} {
		_, err := g.Label(ctx, pub, bad)
		failure(t, err, problem.TypeRefused, "", "is not a label GitHub can be asked for")
		_, err = g.Variable(ctx, pub, bad)
		failure(t, err, problem.TypeRefused, "", "is not a variable GitHub can be asked for")
		failure(t, g.AddLabel(ctx, pub, 1, bad), problem.TypeRefused, "", "is not a label GitHub can be asked for")
	}
	if l := g.Limits(); len(l) != 0 {
		t.Errorf("a refused argument asked GitHub (limits %+v)", l)
	}
}

func runs(t *testing.T, h Harness) {
	f := world()
	f.AddRun(priv, github.Run{ID: 10, WorkflowID: 1, Name: "ci", Event: "push", Branch: "trunk", HeadSHA: "t1", Status: "completed", Conclusion: "success", Created: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)})
	f.AddRun(priv, github.Run{ID: 11, WorkflowID: 1, Name: "ci", Event: "pull_request", Branch: "feat/x", HeadSHA: "x1", Status: "completed", Conclusion: "failure", Attempt: 2, Created: time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)})
	f.AddRun(priv, github.Run{ID: 12, WorkflowID: 2, Name: "release", Event: "push", Branch: "trunk", HeadSHA: "t2", Status: "queued", Created: time.Date(2026, 6, 3, 10, 0, 0, 0, time.UTC)})
	started := time.Date(2026, 6, 2, 10, 1, 0, 0, time.UTC)
	f.AddJob(priv, github.Job{RunID: 11, Attempt: 1, Name: "test", Status: "completed", Conclusion: "failure", Labels: []string{"eg-linux"}, Runner: "vm1", Group: "Default", Started: started, Completed: started.Add(4 * time.Minute)})
	f.AddJob(priv, github.Job{RunID: 11, Attempt: 2, Name: "test", Status: "completed", Conclusion: "failure", Labels: []string{"eg-linux"}, Runner: "vm1", Started: started.Add(time.Hour), Completed: started.Add(time.Hour + 3*time.Minute)})
	f.AddJob(priv, github.Job{RunID: 12, Name: "build", Status: "queued", Labels: []string{"macos"}, Created: started})
	g := h.open(t, f, withToken(classic), nil)
	ids := func(rs []github.Run) []int64 {
		out := []int64{}
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	cases := []struct {
		f    github.RunFilter
		want []int64
	}{
		{github.RunFilter{}, []int64{12, 11, 10}},
		{github.RunFilter{Branch: "trunk"}, []int64{12, 10}},
		{github.RunFilter{HeadSHA: "x1"}, []int64{11}},
		{github.RunFilter{Status: "queued"}, []int64{12}},
		{github.RunFilter{Status: "failure"}, []int64{11}},
		{github.RunFilter{Event: "push", Max: 1}, []int64{12}},
		{github.RunFilter{Since: time.Date(2026, 6, 2, 23, 0, 0, 0, time.UTC)}, []int64{12, 11}},
	}
	for _, c := range cases {
		got, err := g.Runs(ctx, priv, c.f)
		if err != nil || !slices.Equal(ids(got), c.want) {
			t.Errorf("Runs(%+v) = %v, %v; want %v", c.f, ids(got), err, c.want)
		}
	}
	all, _ := g.Runs(ctx, priv, github.RunFilter{HeadSHA: "x1"})
	if r := all[0]; r.WorkflowID != 1 || r.Name != "ci" || r.Event != "pull_request" || r.Branch != "feat/x" || r.Conclusion != "failure" || r.Attempt != 2 || !r.Created.Equal(time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("run = %+v; lost a field", r)
	}
	latest, err := g.Jobs(ctx, priv, 11, true)
	if err != nil || len(latest) != 1 || latest[0].Attempt != 2 || latest[0].Completed.Sub(latest[0].Started) != 3*time.Minute {
		t.Fatalf("Jobs latest = %+v, %v; want the second attempt's one", latest, err)
	}
	every, err := g.Jobs(ctx, priv, 11, false)
	if err != nil || len(every) != 2 || every[0].Runner != "vm1" || every[0].Group != "Default" || !slices.Equal(every[0].Labels, []string{"eg-linux"}) || every[0].RunID != 11 {
		t.Fatalf("Jobs all = %+v, %v; want both attempts' jobs", every, err)
	}
	queued, err := g.Jobs(ctx, priv, 12, true)
	if err != nil || len(queued) != 1 || queued[0].Status != "queued" || !queued[0].Created.Equal(started) || !queued[0].Started.IsZero() {
		t.Fatalf("Jobs of a queued run = %+v, %v", queued, err)
	}
	_, err = g.Jobs(ctx, priv, 99, true)
	failure(t, err, problem.TypeNotFound, "", "the jobs of run 99 in "+string(priv)+" were not found with the token; check what it can see: "+fixWords)
}

func checks(t *testing.T, h Harness) {
	f := world()
	at := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	f.AddCheckRun(priv, "t1", github.CheckRun{Name: "test", App: "github-actions", Status: "completed", Conclusion: "success", URL: "https://github.com/x/runs/1", Started: at, Completed: at.Add(time.Minute)})
	f.AddStatus(priv, "t1", github.CommitStatus{Context: "ci/a", State: "success", URL: "https://ci.example/a", Description: "fine"})
	f.AddStatus(priv, "t2", github.CommitStatus{Context: "ci/a", State: "success"})
	f.AddStatus(priv, "t2", github.CommitStatus{Context: "ci/b", State: "failure"})
	g := h.open(t, f, withToken(classic), nil)
	got, err := g.CheckRuns(ctx, priv, "t1")
	if err != nil || len(got) != 1 || got[0] != (github.CheckRun{Name: "test", App: "github-actions", Status: "completed", Conclusion: "success", URL: "https://github.com/x/runs/1", Started: at, Completed: at.Add(time.Minute)}) {
		t.Fatalf("CheckRuns = %+v, %v", got, err)
	}
	if none, err := g.CheckRuns(ctx, priv, "t9"); err != nil || len(none) != 0 {
		t.Fatalf("CheckRuns of a commit with none = %+v, %v", none, err)
	}
	for sha, want := range map[string]string{"t1": "success", "t2": "failure", "t9": "pending"} {
		st, err := g.Status(ctx, priv, sha)
		if err != nil || st.State != want {
			t.Errorf("Status(%s) = %+v, %v; want %s", sha, st, err, want)
		}
	}
	st, _ := g.Status(ctx, priv, "t1")
	if len(st.Statuses) != 1 || st.Statuses[0] != (github.CommitStatus{Context: "ci/a", State: "success", URL: "https://ci.example/a", Description: "fine"}) {
		t.Errorf("statuses = %+v", st.Statuses)
	}
}

func variables(t *testing.T, h Harness) {
	f := world()
	f.SetVariable(priv, "RELEASE", "on")
	for i := range 40 {
		f.AddOrgVariable(org, fmt.Sprintf("V%02d", i), fmt.Sprint(i))
	}
	g := h.open(t, f, withToken(classic), nil)
	if v, err := g.Variable(ctx, priv, "RELEASE"); err != nil || v != "on" {
		t.Fatalf("Variable = %q, %v", v, err)
	}
	_, err := g.Variable(ctx, priv, "MISSING")
	failure(t, err, problem.TypeNotFound, "", "the variable MISSING of "+string(priv)+" was not found with the token; check what it can see: "+fixWords)
	vars, err := g.OrgVariables(ctx, priv)
	if err != nil || len(vars) != 40 || vars[39] != (github.Variable{Name: "V39", Value: "39"}) {
		t.Fatalf("OrgVariables read %d, %v; want all 40, past GitHub's 30 a page", len(vars), err)
	}
}

func runners(t *testing.T, h Harness) {
	f := world()
	f.AddRunner(org, github.Runner{Name: "vm1", OS: "Linux", Status: "online", Busy: true, Labels: []string{"self-hosted", "eg-linux"}})
	f.AddRunner(org, github.Runner{Name: "mac1", OS: "macOS", Status: "offline", Labels: []string{"self-hosted"}})
	got, err := h.open(t, f, withToken(classic), nil).Runners(ctx, org)
	if err != nil || len(got) != 2 || got[0].Name != "vm1" || !got[0].Busy || got[0].OS != "Linux" || !slices.Equal(got[0].Labels, []string{"self-hosted", "eg-linux"}) || got[1].Status != "offline" {
		t.Fatalf("Runners = %+v, %v", got, err)
	}
	f.NotAllowed("organization_self_hosted_runners=read")
	_, err = h.open(t, f, withToken(fine), nil).Runners(ctx, org)
	got2 := failure(t, err, problem.TypeRefused, github.ReasonNotAllowed, "it needs organization_self_hosted_runners=read; "+fixWords)
	if !slices.Equal(got2.Need, []string{"organization_self_hosted_runners=read"}) {
		t.Errorf("Need = %v", got2.Need)
	}
}

func labels(t *testing.T, h Harness) {
	f := work()
	g := h.open(t, f, withToken(writer), nil)
	all, err := g.RepoLabels(ctx, pub)
	if err != nil || len(all) != 2 || all[0] != (github.Label{Name: "epic:port", Description: "the port", Color: "0e8a16"}) {
		t.Fatalf("RepoLabels = %+v, %v", all, err)
	}
	if l, err := g.Label(ctx, pub, "feature:pulls"); err != nil || l.Color != "1d76db" {
		t.Fatalf("Label = %+v, %v", l, err)
	}
	_, err = g.Label(ctx, pub, "nope")
	failure(t, err, problem.TypeNotFound, "", "the label nope of "+string(pub)+" was not found with the token; check what it can see: "+fixWords)
	if err := g.CreateLabel(ctx, pub, github.Label{Name: "epic:new", Description: "new", Color: "ffffff"}); err != nil {
		t.Fatal(err)
	}
	failure(t, g.CreateLabel(ctx, pub, github.Label{Name: "epic:new", Color: "000000"}), problem.TypeRefused, github.ReasonDuplicate, "the new label epic:new in "+string(pub)+": it is already there")
	if err := g.EditLabel(ctx, pub, "epic:new", github.LabelEdit{Description: strp("changed")}); err != nil {
		t.Fatal(err)
	}
	if l, err := g.Label(ctx, pub, "epic:new"); err != nil || l != (github.Label{Name: "epic:new", Description: "changed", Color: "ffffff"}) {
		t.Fatalf("after EditLabel = %+v, %v; want the description changed alone", l, err)
	}
	if err := g.AddLabel(ctx, pub, 3, "epic:new"); err != nil {
		t.Fatal(err)
	}
	if err := g.AddLabel(ctx, pub, 3, "expedite"); err != nil {
		t.Fatal(err)
	}
	if got, err := g.PullLabels(ctx, pub, 3); err != nil || !slices.Equal(got, []string{"epic:new", "expedite"}) {
		t.Fatalf("PullLabels after AddLabel = %v, %v", got, err)
	}
	if _, err := g.Label(ctx, pub, "expedite"); err != nil {
		t.Fatalf("AddLabel of a label the repository lacked did not make it: %v", err)
	}
	if err := g.EditLabel(ctx, pub, "epic:new", github.LabelEdit{Name: strp("epic:renamed"), Color: strp("123456")}); err != nil {
		t.Fatal(err)
	}
	if got, _ := g.PullLabels(ctx, pub, 3); !slices.Equal(got, []string{"epic:renamed", "expedite"}) {
		t.Fatalf("PullLabels after a rename = %v; want the new name on the pull request", got)
	}
	if err := g.RemoveLabel(ctx, pub, 3, "expedite"); err != nil {
		t.Fatal(err)
	}
	if got, _ := g.PullLabels(ctx, pub, 3); !slices.Equal(got, []string{"epic:renamed"}) {
		t.Fatalf("PullLabels after RemoveLabel = %v", got)
	}
	failure(t, g.RemoveLabel(ctx, pub, 3, "expedite"), problem.TypeNotFound, "", "the label expedite on "+string(pub)+"#3 was not found with the token; check what it can see: "+fixWords)
	failure(t, g.EditLabel(ctx, pub, "gone", github.LabelEdit{Color: strp("000000")}), problem.TypeNotFound, "", "the label gone of "+string(pub)+" was not found with the token; check what it can see: "+fixWords)
	failure(t, g.AddLabel(ctx, pub, 99, "epic:port"), problem.TypeNotFound, "", "the label epic:port for "+string(pub)+"#99 was not found with the token; check what it can see: "+fixWords)
	_, err = g.PullLabels(ctx, pub, 99)
	failure(t, err, problem.TypeNotFound, "", "the labels of "+string(pub)+"#99 were not found with the token; check what it can see: "+fixWords)
	for _, name := range []string{"needs review", "ü-ok", "area/ui"} {
		if err := g.CreateLabel(ctx, pub, github.Label{Name: name, Color: "000000"}); err != nil {
			t.Fatalf("CreateLabel(%q) = %v", name, err)
		}
		if err := g.EditLabel(ctx, pub, name, github.LabelEdit{Description: strp("odd")}); err != nil {
			t.Fatalf("EditLabel(%q) = %v", name, err)
		}
		if l, err := g.Label(ctx, pub, name); err != nil || l != (github.Label{Name: name, Description: "odd", Color: "000000"}) {
			t.Fatalf("Label(%q) = %+v, %v", name, l, err)
		}
		if err := g.AddLabel(ctx, pub, 2, name); err != nil {
			t.Fatalf("AddLabel(%q) = %v", name, err)
		}
		if err := g.RemoveLabel(ctx, pub, 2, name); err != nil {
			t.Fatalf("RemoveLabel(%q) = %v", name, err)
		}
		if got, err := g.PullLabels(ctx, pub, 2); err != nil || slices.Contains(got, name) {
			t.Fatalf("PullLabels after RemoveLabel(%q) = %v, %v; want it gone", name, got, err)
		}
	}
}

func movedWrite(t *testing.T, h Harness) {
	const old, now = github.Repo("nayweelabs/was"), github.Repo("nayweelabs/is")
	f := work()
	f.AddPull(old, github.Pull{Title: "moved"})
	f.Moved(old, now)
	var told []github.Repo
	g := h.open(t, f, withToken(writer), func(o, n github.Repo) { told = append(told, n) })
	writes := map[string]error{
		"CreateLabel": g.CreateLabel(ctx, old, github.Label{Name: "x", Color: "000000"}),
		"AddLabel":    g.AddLabel(ctx, old, 1, "x"),
		"RemoveLabel": g.RemoveLabel(ctx, old, 1, "x"),
		"EditLabel":   g.EditLabel(ctx, old, "x", github.LabelEdit{Color: strp("111111")}),
	}
	for name, err := range writes {
		got := failure(t, err, problem.TypeNotFound, github.ReasonMoved, "the repository is now "+string(now)+"; change its name where it is set")
		if github.Repo(got.NewName) != now {
			t.Errorf("%s: NewName = %q; want %s", name, got.NewName, now)
		}
	}
	if l, err := g.RepoLabels(ctx, now); err != nil || len(l) != 0 {
		t.Fatalf("labels after moved writes = %+v, %v; want none made", l, err)
	}
	if len(told) != 0 {
		t.Errorf("OnMoved told %v; want nothing, as a write is not followed", told)
	}
}

func writeNoToken(t *testing.T, h Harness) {
	g := h.open(t, work(), TokenOf("", fixWords), nil)
	failure(t, g.AddLabel(ctx, pub, 1, "epic:port"), problem.TypeRefused, github.ReasonToken, "the label epic:port for "+string(pub)+"#1: no GitHub token is set; "+fixWords)
	if l := g.Limits(); len(l) != 0 {
		t.Errorf("a write without a token asked GitHub (limits %+v)", l)
	}
}

func writeTokenApart(t *testing.T, h Harness) {
	f := work()
	g := h.open(t, f, withToken(readOnly), nil)
	err := g.AddLabel(ctx, pub, 3, "epic:port")
	got := failure(t, err, problem.TypeRefused, github.ReasonNotAllowed, "it needs issues=write, pull_requests=write; "+fixWords)
	if !slices.Equal(got.Need, writeNeeds) {
		t.Errorf("Need = %v", got.Need)
	}
	f.WriteToken = TokenOf(writer, "connect the write token")
	g = h.open(t, f, withToken(readOnly), nil)
	if err := g.AddLabel(ctx, pub, 3, "epic:port"); err != nil {
		t.Fatalf("AddLabel with the write token = %v", err)
	}
	if labels, err := g.PullLabels(ctx, pub, 3); err != nil || !slices.Equal(labels, []string{"epic:port"}) {
		t.Fatalf("PullLabels with the read token = %v, %v", labels, err)
	}
	f.WriteToken = TokenOf(readOnly, "connect the write token")
	err = h.open(t, f, withToken(writer), nil).RemoveLabel(ctx, pub, 3, "epic:port")
	failure(t, err, problem.TypeRefused, github.ReasonNotAllowed, "; connect the write token")
}

func probe(t *testing.T, h Harness) {
	f := work()
	want := func(write, asked bool) []github.Access {
		return []github.Access{{Permission: "Contents", Read: true, Write: write, WriteAsked: asked}, {Permission: "Pull requests", Read: true, Write: write, WriteAsked: asked},
			{Permission: "Issues", Read: true, Write: write, WriteAsked: asked}, {Permission: "Actions", Read: true}, {Permission: "Variables", Read: true}}
	}
	got, err := h.open(t, f, nil, nil).Probe(ctx, pub)
	if err != nil || !slices.Equal(got, want(false, false)) {
		t.Fatalf("Probe without a token = %+v, %v; want reads, and no write asked", got, err)
	}
	got, err = h.open(t, f, withToken(readOnly), nil).Probe(ctx, pub)
	if err != nil || !slices.Equal(got, want(false, true)) {
		t.Fatalf("Probe of a read-only token = %+v, %v; want reads alone", got, err)
	}
	got, err = h.open(t, f, withToken(writer), nil).Probe(ctx, pub)
	if err != nil || !slices.Equal(got, want(true, true)) {
		t.Fatalf("Probe of a write token = %+v, %v; want reads and writes", got, err)
	}
	f.WriteToken = TokenOf(writer, fixWords)
	got, err = h.open(t, f, withToken(readOnly), nil).Probe(ctx, pub)
	if err != nil || !slices.Equal(got, want(true, true)) {
		t.Fatalf("Probe with a write token beside a read-only one = %+v, %v; want its writes", got, err)
	}
	if l, _ := h.open(t, f, withToken(writer), nil).RepoLabels(ctx, pub); len(l) != 2 {
		t.Fatalf("labels after probes = %+v; want them unchanged", l)
	}
	if ps, _ := h.open(t, f, withToken(writer), nil).Pulls(ctx, pub, github.PullFilter{State: "all"}); len(ps) != 3 {
		t.Fatalf("pull requests after probes = %d; want them unchanged", len(ps))
	}
	f.Hidden(priv, writer)
	_, err = h.open(t, f, withToken(writer), nil).Probe(ctx, priv)
	failure(t, err, problem.TypeNotFound, "", "check what it can see: "+fixWords)
}

func freshRead(t *testing.T, h Harness) {
	g := h.open(t, work(), withToken(classic), nil)
	first, err := g.Pull(ctx, pub, 2)
	if err != nil {
		t.Fatal(err)
	}
	again, err := g.Pull(github.Fresh(ctx), pub, 2)
	if err != nil || again.Title != first.Title || again.Files != first.Files {
		t.Fatalf("a fresh Pull = %+v, %v; want %+v", again, err, first)
	}
}
