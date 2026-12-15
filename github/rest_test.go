package github_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/githubtest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

var ctx = context.Background()

const (
	pub  = github.Repo("nayweelabs/public")
	priv = github.Repo("nayweelabs/private")
	tok  = "ghp_classic"
)

func fake() *githubtest.Fake {
	f := githubtest.NewFake()
	f.AddRelease(pub, githubtest.Rel{Tag: "v1.0.0", Assets: map[string][]byte{"a.tar.gz": []byte("one")}})
	f.AddRepo(github.RepoInfo{Name: priv, DefaultBranch: "main", Private: true})
	f.AddRelease(priv, githubtest.Rel{Tag: "v0.1.0", Assets: map[string][]byte{"p.zip": []byte("secret")}})
	f.AddAccount(tok, github.Account{Login: "owner"})
	return f
}

func open(t *testing.T, c github.Config) *github.Client {
	t.Helper()
	g, err := github.Open(c)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func want(t *testing.T, err error, typ, reason string) *github.Failure {
	t.Helper()
	f, ok := err.(*github.Failure)
	if !ok || !problem.Is(err, typ) || f.Reason != reason {
		t.Fatalf("err = %v (%T); want a %s/%s Failure", err, err, typ, reason)
	}
	return f
}

func TestTokenGoesToTheAPIHostOnly(t *testing.T) {
	srv := githubtest.NewServer(t, fake())
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, "")})
	var buf bytes.Buffer
	if err := g.DownloadAsset(ctx, priv, "v0.1.0", "p.zip", &buf); err != nil || buf.String() != "secret" {
		t.Fatalf("download = %q, %v", buf.String(), err)
	}
	web := 0
	for _, r := range srv.Requests() {
		if r.Host == "web" {
			web++
		}
		if r.Authorization != "" && r.Host != "api" {
			t.Errorf("the token went to the %s host: %s", r.Host, r.Path)
		}
	}
	if web == 0 {
		t.Fatal("the asset was not fetched from the asset host, so nothing was proved")
	}
}

func cache(t *testing.T) *store.Scope {
	t.Helper()
	root := t.TempDir()
	s, err := store.Served(store.App{ID: "githubtest"}, root, func(store.Key) string { return filepath.Join(root, "line") })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestAKeptAnswerServesA304(t *testing.T) {
	srv := githubtest.NewServer(t, fake())
	s := cache(t)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, ""), Cache: s, CachePrefix: "github/etags"})
	first, err := g.Repo(ctx, priv)
	if err != nil {
		t.Fatal(err)
	}
	second, err := g.Repo(ctx, priv)
	if err != nil || second != first {
		t.Fatalf("second Repo = %+v, %v; want %+v", second, err, first)
	}
	reqs := srv.Requests()
	if last := reqs[len(reqs)-1]; last.Status != http.StatusNotModified {
		t.Fatalf("the second call was answered %d; want 304", last.Status)
	}
	if keys, err := s.List("github/etags"); err != nil || len(keys) != 1 {
		t.Fatalf("kept %v, %v; want one answer", keys, err)
	}
}

func TestAKeptAnswerThatCannotBeReadIsSaid(t *testing.T) {
	srv := githubtest.NewServer(t, fake())
	s := cache(t)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: githubtest.TokenOf(tok, ""), Cache: s})
	if _, err := g.Repo(ctx, priv); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.List("github")
	if err := s.Change(ctx, "github", "break", func(tx store.Tx) error { return tx.Put(keys[0], []byte("not json"), store.Anything()) }); err != nil {
		t.Fatal(err)
	}
	_, err := g.Repo(ctx, priv)
	f := want(t, err, problem.TypeFailed, "")
	if want := "remove the file " + string(keys[0]) + " in the app's data folder"; !strings.Contains(f.Detail, want) {
		t.Errorf("detail %q does not say %q", f.Detail, want)
	}
}

func TestOnlyHTTPSOrLoopbackHTTPIsOpened(t *testing.T) {
	for _, base := range []string{"http://api.github.com", "ftp://github.com", "http://10.0.0.1:8080"} {
		_, err := github.Open(github.Config{API: base})
		want(t, err, problem.TypeRefused, "")
	}
	for _, base := range []string{"https://ghe.example.com/api/v3", "http://127.0.0.1:9", "http://localhost:9"} {
		if _, err := github.Open(github.Config{API: base}); err != nil {
			t.Errorf("Open(%s) = %v; want it opened", base, err)
		}
	}
}

func TestARedirectOffGitHubIsRefused(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/elsewhere", http.StatusFound)
	}))
	defer api.Close()
	_, err := open(t, github.Config{API: api.URL}).Repo(ctx, pub)
	want(t, err, problem.TypeFailed, github.ReasonFailed)
}

func TestAWriteRedirectedToNoRepositoryIDIsNotRead(t *testing.T) {
	for _, id := range []string{"abc", "..", "1x"} {
		var reads atomic.Int32
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				reads.Add(1)
				return
			}
			w.Header().Set("Location", "http://"+r.Host+"/repositories/"+id+"/labels")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		err := open(t, github.Config{API: api.URL, Token: githubtest.TokenOf(tok, "")}).CreateLabel(ctx, pub, github.Label{Name: "x"})
		api.Close()
		want(t, err, problem.TypeFailed, github.ReasonFailed)
		if reads.Load() != 0 {
			t.Errorf("a redirect to /repositories/%s was read %d times; want none", id, reads.Load())
		}
	}
}

func TestAnAnswerOver16MiBIsRefused(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`"`))
		w.Write(bytes.Repeat([]byte("a"), 16<<20))
		w.Write([]byte(`"`))
	}))
	defer api.Close()
	_, err := open(t, github.Config{API: api.URL}).Repo(ctx, pub)
	want(t, err, problem.TypeFailed, github.ReasonFailed)
}

// limitedOnce answers the first call with a secondary limit asking for after seconds, then the repository.
func limitedOnce(after string) (*httptest.Server, *atomic.Int32) {
	var calls atomic.Int32
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", after)
			w.Header().Set("X-RateLimit-Remaining", "4000")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"You have exceeded a secondary rate limit."}`))
			return
		}
		w.Write([]byte(`{"full_name":"nayweelabs/public"}`))
	})), &calls
}

func TestAShortSecondaryLimitIsTriedOnceMore(t *testing.T) {
	api, calls := limitedOnce("1")
	defer api.Close()
	info, err := open(t, github.Config{API: api.URL}).Repo(ctx, pub)
	if err != nil || info.Name != pub || calls.Load() != 2 {
		t.Fatalf("Repo = %+v, %v after %d calls; want it on the second", info, err, calls.Load())
	}
}

func TestALongSecondaryLimitIsSaidNotWaited(t *testing.T) {
	api, calls := limitedOnce("60")
	defer api.Close()
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err := open(t, github.Config{API: api.URL, Now: func() time.Time { return now }}).Repo(ctx, pub)
	f := want(t, err, problem.TypeRefused, github.ReasonRateLimited)
	if !f.Until.Equal(now.Add(time.Minute)) || calls.Load() != 1 {
		t.Fatalf("Until = %v after %d calls; want %v after one", f.Until, calls.Load(), now.Add(time.Minute))
	}
}

func TestNoMoreThanMaxInFlightCallsAtOnce(t *testing.T) {
	var now, most atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := now.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(50 * time.Millisecond)
		now.Add(-1)
		w.Write([]byte(`{"full_name":"nayweelabs/public"}`))
	}))
	defer api.Close()
	g := open(t, github.Config{API: api.URL, MaxInFlight: 2})
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.Repo(ctx, github.Repo(fmt.Sprintf("o/r%d", i))); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if most.Load() != 2 {
		t.Fatalf("%d calls were in flight at once; want 2", most.Load())
	}
}

// counted is a TokenSource that counts how often it is asked.
type counted struct{ n atomic.Int32 }

func (c *counted) Token(context.Context) (string, error) { c.n.Add(1); return tok, nil }
func (c *counted) Fix() string                           { return "" }

func TestTheTokenIsLookedUpOncePerCall(t *testing.T) {
	srv := githubtest.NewServer(t, fake())
	src := &counted{}
	g := open(t, github.Config{API: srv.API(), Web: srv.Web(), Token: src})
	calls := map[string]func() error{
		"LatestRelease": func() error { _, err := g.LatestRelease(ctx, pub); return err },
		"DownloadAsset": func() error { return g.DownloadAsset(ctx, priv, "v0.1.0", "p.zip", &bytes.Buffer{}) },
		"WhoAmI":        func() error { _, err := g.WhoAmI(ctx); return err },
		"Tags":          func() error { _, err := g.Tags(ctx, pub); return err },
	}
	for name, call := range calls {
		src.n.Store(0)
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n := src.n.Load(); n != 1 {
			t.Errorf("%s asked the token source %d times; want once", name, n)
		}
	}
}

func TestTheAdapterStopsAtTheTenthPage(t *testing.T) {
	f := githubtest.NewFake()
	for i := range 1100 {
		f.AddRelease(pub, githubtest.Rel{Tag: fmt.Sprintf("v0.0.%d", i), Draft: i%10 == 0})
		f.AddTag(pub, fmt.Sprintf("t%d", i), fmt.Sprintf("%040d", i))
	}
	srv := githubtest.NewServer(t, f)
	g := open(t, github.Config{API: srv.API(), Web: srv.Web()})
	if _, err := g.Releases(ctx, pub, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Tags(ctx, pub); err != nil {
		t.Fatal(err)
	}
	pages := map[string]int{}
	for _, r := range srv.Requests() {
		path, _, _ := strings.Cut(r.Path, "?")
		pages[path]++
		if strings.Contains(r.Path, "page=11") {
			t.Errorf("the adapter asked for an 11th page: %s", r.Path)
		}
	}
	for _, list := range []string{"/repos/" + string(pub) + "/releases", "/repos/" + string(pub) + "/tags"} {
		if pages[list] != 10 {
			t.Errorf("%s was read in %d pages; want 10", list, pages[list])
		}
	}
}

func TestADownloadHoldsNoAPISlot(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("part"))
		w.(http.Flusher).Flush()
		close(started)
		<-release
	}))
	defer web.Close()
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	defer letGo() // before web.Close, so a failing test never hangs on the held download
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"full_name":"nayweelabs/public"}`))
	}))
	defer api.Close()
	g := open(t, github.Config{API: api.URL, Web: web.URL, MaxInFlight: 1})
	done := make(chan error, 1)
	go func() { done <- g.DownloadAsset(ctx, pub, "v1.0.0", "a.tar.gz", &bytes.Buffer{}) }()
	<-started
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := g.Repo(c, pub); err != nil {
		t.Fatalf("Repo while a download runs = %v; want it answered", err)
	}
	letGo()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
