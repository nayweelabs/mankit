package github_test

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/githubtest"
	"go.naywee.com/mankit/v5/problem"
)

const (
	reader = "github_pat_read"
	writer = "github_pat_write"
)

// busy is fake with a pull request, a run with a job, a label, a variable, a runner, a file, a branch and a comparison, and a read-only and a write token.
func busy() *githubtest.Fake {
	f := fake()
	f.AddAccount(reader, github.Account{Login: "reader", FineGrained: true})
	f.AddAccount(writer, github.Account{Login: "writer", FineGrained: true})
	f.ReadOnly(reader)
	f.AddPull(priv, github.Pull{Title: "one", Head: "feat/x", Base: "main", Labels: []string{"epic:a"}})
	f.PutLabel(priv, github.Label{Name: "epic:a", Color: "000000"})
	f.AddRun(priv, github.Run{ID: 7, Name: "ci", Status: "completed"})
	f.AddJob(priv, github.Job{RunID: 7, Name: "test"})
	f.SetVariable(priv, "V", "1")
	f.AddOrgVariable("nayweelabs", "O", "2")
	f.AddRunner("nayweelabs", github.Runner{Name: "vm1"})
	f.AddFile(priv, "", "go.mod", []byte("module x"))
	f.AddBranch(priv, "main", "m1")
	f.AddStatus(priv, "m1", github.CommitStatus{Context: "c", State: "success"})
	f.AddCheckRun(priv, "m1", github.CheckRun{Name: "test"})
	f.SetCompare(priv, "main", "feat/x", github.Comparison{Status: "ahead", AheadBy: 1, Total: 1, Commits: []string{"x1"}})
	return f
}

func TestAFreshReadSendsNoETagAndKeepsTheNewAnswer(t *testing.T) {
	srv := githubtest.NewServer(t, busy())
	s := cache(t)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, ""), Cache: s})
	for _, c := range []struct {
		fresh     bool
		wantETag  bool
		wantState int
	}{{false, false, http.StatusOK}, {false, true, http.StatusNotModified}, {true, false, http.StatusOK}, {false, true, http.StatusNotModified}} {
		call := ctx
		if c.fresh {
			call = github.Fresh(ctx)
		}
		if _, err := g.Pull(call, priv, 1); err != nil {
			t.Fatal(err)
		}
		reqs := srv.Requests()
		last := reqs[len(reqs)-1]
		if (last.IfNoneMatch != "") != c.wantETag || last.Status != c.wantState {
			t.Fatalf("request %+v; want ETag sent %v, answered %d", last, c.wantETag, c.wantState)
		}
	}
}

func TestASpentSearchBudgetIsRefusedWithoutAsking(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	f := busy()
	f.SearchLimited(until)
	srv := githubtest.NewServer(t, f)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, "")})
	for range 3 {
		_, err := g.SearchPulls(ctx, github.PullSearch{Q: "org:nayweelabs"})
		if got := want(t, err, problem.TypeRefused, github.ReasonRateLimited); !got.Until.Equal(until) {
			t.Fatalf("Until = %v; want %v", got.Until, until)
		}
	}
	asked := 0
	for _, r := range srv.Requests() {
		if strings.HasPrefix(r.Path, "/search/") {
			asked++
		}
	}
	if asked != 1 {
		t.Fatalf("GitHub was asked %d searches; want one, the rest refused at home", asked)
	}
}

func TestASearchAsksGitHubAgainOnceItsBudgetResets(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	f := busy()
	f.SearchLimited(until)
	srv := githubtest.NewServer(t, f)
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, ""), Now: func() time.Time { return time.Unix(0, now.Load()) }})
	asked := func() int {
		n := 0
		for _, r := range srv.Requests() {
			if strings.HasPrefix(r.Path, "/search/") {
				n++
			}
		}
		return n
	}
	for range 2 {
		g.SearchPulls(ctx, github.PullSearch{Q: "org:nayweelabs"})
	}
	if asked() != 1 {
		t.Fatalf("GitHub was asked %d searches while the budget was spent; want one", asked())
	}
	now.Store(until.Add(time.Second).UnixNano())
	g.SearchPulls(ctx, github.PullSearch{Q: "org:nayweelabs"})
	if asked() != 2 {
		t.Fatalf("GitHub was asked %d searches after the budget reset; want the next one asked", asked())
	}
}

func TestWritesSendTheWriteTokenAndReadsTheReadToken(t *testing.T) {
	srv := githubtest.NewServer(t, busy())
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(reader, ""), WriteToken: githubtest.TokenOf(writer, "")})
	if err := g.AddLabel(ctx, priv, 1, "epic:b"); err != nil {
		t.Fatal(err)
	}
	if err := g.EditLabel(ctx, priv, "epic:b", github.LabelEdit{Color: strp("ffffff")}); err != nil {
		t.Fatal(err)
	}
	if err := g.RemoveLabel(ctx, priv, 1, "epic:b"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.PullLabels(ctx, priv, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Probe(ctx, priv); err != nil {
		t.Fatal(err)
	}
	writes := 0
	for _, r := range srv.Requests() {
		token := "Bearer " + reader
		if r.Method != http.MethodGet {
			token, writes = "Bearer "+writer, writes+1
		}
		if r.Authorization != token {
			t.Errorf("%s %s sent %q; want %q", r.Method, r.Path, r.Authorization, token)
		}
	}
	if writes != 6 {
		t.Fatalf("%d writes reached GitHub; want 3 label writes and 3 write probes", writes)
	}
}

func strp(s string) *string { return &s }

func TestAProbeSendsOnlyBodiesGitHubRejects(t *testing.T) {
	srv := githubtest.NewServer(t, busy())
	for _, token := range []string{reader, writer} {
		g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(token, "")})
		if _, err := g.Probe(ctx, priv); err != nil {
			t.Fatal(err)
		}
	}
	posts := 0
	for _, r := range srv.Requests() {
		if r.Method == http.MethodPost {
			posts++
			if r.Status != http.StatusUnprocessableEntity && r.Status != http.StatusForbidden {
				t.Errorf("probe %s %s was answered %d; want 422 or 403, so nothing was made", r.Method, r.Path, r.Status)
			}
		}
	}
	if posts != 6 {
		t.Fatalf("%d write probes reached GitHub; want 3 for each token", posts)
	}
	for path, body := range map[string]string{"git/refs": `{"ref":"refs/heads/x","sha":"m1"}`, "pulls": `{"title":"x","head":"feat/x","base":"main"}`, "issues": `{"title":"x"}`} {
		req, _ := http.NewRequest(http.MethodPost, srv.API()+"/repos/"+string(priv)+"/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+writer)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Errorf("POST %s with a body GitHub takes was answered %d; want 201, so the check above can fail", path, resp.StatusCode)
		}
	}
}

func TestAWriteToARenamedRepositoryIsNotFollowed(t *testing.T) {
	f := busy()
	f.Moved(priv, "nayweelabs/renamed")
	srv := githubtest.NewServer(t, f)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, "")})
	err := g.AddLabel(ctx, priv, 1, "epic:a")
	if got := want(t, err, problem.TypeNotFound, github.ReasonMoved); got.NewName != "nayweelabs/renamed" {
		t.Fatalf("NewName = %q", got.NewName)
	}
	for _, r := range srv.Requests() {
		if r.Method != http.MethodGet && strings.HasPrefix(r.Path, "/repositories/") {
			t.Fatalf("the write was followed to %s", r.Path)
		}
	}
}

// TestWhichAnswersAreKept holds the design's list: a comparison, a search, runs since a day, jobs, one label, a pull request's labels, variables and runners are never kept; the rest are, by their ETag.
func TestWhichAnswersAreKept(t *testing.T) {
	srv := githubtest.NewServer(t, busy())
	s := cache(t)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, ""), Cache: s})
	never := map[string]func() error{
		"Compare":      func() error { _, err := g.Compare(ctx, priv, "main", "feat/x", 0); return err },
		"SearchPulls":  func() error { _, err := g.SearchPulls(ctx, github.PullSearch{Q: "org:nayweelabs"}); return err },
		"Runs since":   func() error { _, err := g.Runs(ctx, priv, github.RunFilter{Since: time.Now()}); return err },
		"Jobs":         func() error { _, err := g.Jobs(ctx, priv, 7, true); return err },
		"Label":        func() error { _, err := g.Label(ctx, priv, "epic:a"); return err },
		"PullLabels":   func() error { _, err := g.PullLabels(ctx, priv, 1); return err },
		"Variable":     func() error { _, err := g.Variable(ctx, priv, "V"); return err },
		"OrgVariables": func() error { _, err := g.OrgVariables(ctx, priv); return err },
		"Runners":      func() error { _, err := g.Runners(ctx, "nayweelabs"); return err },
	}
	for name, call := range never {
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if keys, err := s.List("github"); err != nil || len(keys) != 0 {
		t.Fatalf("kept %d answers of calls never kept, %v", len(keys), err)
	}
	kept := map[string]func() error{
		"OrgRepos":   func() error { _, err := g.OrgRepos(ctx, "nayweelabs"); return err },
		"Pulls":      func() error { _, err := g.Pulls(ctx, priv, github.PullFilter{}); return err },
		"Pull":       func() error { _, err := g.Pull(ctx, priv, 1); return err },
		"Reviews":    func() error { _, err := g.Reviews(ctx, priv, 1); return err },
		"Branches":   func() error { _, err := g.Branches(ctx, priv); return err },
		"Ref":        func() error { _, err := g.Ref(ctx, priv, "heads/main"); return err },
		"Contents":   func() error { _, err := g.Contents(ctx, priv, "go.mod", ""); return err },
		"Runs":       func() error { _, err := g.Runs(ctx, priv, github.RunFilter{}); return err },
		"CheckRuns":  func() error { _, err := g.CheckRuns(ctx, priv, "m1"); return err },
		"Status":     func() error { _, err := g.Status(ctx, priv, "m1"); return err },
		"RepoLabels": func() error { _, err := g.RepoLabels(ctx, priv); return err },
	}
	for name, call := range kept {
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := call(); err != nil {
			t.Fatalf("%s again: %v", name, err)
		}
		reqs := srv.Requests()
		if last := reqs[len(reqs)-1]; last.Status != http.StatusNotModified {
			t.Errorf("%s asked again was answered %d; want 304 from its kept ETag", name, last.Status)
		}
	}
	if !slices.ContainsFunc(srv.Requests(), func(r githubtest.Request) bool { return r.Status == http.StatusNotModified }) {
		t.Fatal("nothing was answered from the cache, so nothing was proved")
	}
}
