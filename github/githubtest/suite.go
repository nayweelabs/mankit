package githubtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/problem"
)

// Harness is how a client is handed to the suite.
type Harness struct {
	// Open is a client of the GitHub f holds, sending token's token (nil for none), and f.WriteToken's for writes when it is set, and telling onMoved of renames, as Config would.
	// The suite checks it implements each area interface it tests, and Limits() []github.Limit.
	Open func(t *testing.T, f *Fake, token github.TokenSource, onMoved func(old, new github.Repo)) any
}

// client is every area the suite tests, as one; an area added to the port is checked in open, never added to Harness.
type client interface {
	github.Releases
	github.Repos
	github.Accounts
	github.Orgs
	github.Pulls
	github.Code
	github.Actions
	github.Labels
	github.Permissions
	Limits() []github.Limit
}

// open is h's client, checked to implement each area.
func (h Harness) open(t *testing.T, f *Fake, token github.TokenSource, onMoved func(old, new github.Repo)) client {
	t.Helper()
	c := h.Open(t, f, token, onMoved)
	if _, ok := c.(github.Releases); !ok {
		t.Fatalf("%T does not implement github.Releases", c)
	}
	if _, ok := c.(github.Repos); !ok {
		t.Fatalf("%T does not implement github.Repos", c)
	}
	for name, ok := range map[string]bool{
		"Accounts": is[github.Accounts](c), "Orgs": is[github.Orgs](c), "Pulls": is[github.Pulls](c), "Code": is[github.Code](c),
		"Actions": is[github.Actions](c), "Labels": is[github.Labels](c), "Permissions": is[github.Permissions](c),
	} {
		if !ok {
			t.Fatalf("%T does not implement github.%s", c, name)
		}
	}
	g, ok := c.(client)
	if !ok {
		t.Fatalf("%T has no Limits() []github.Limit", c)
	}
	return g
}

func is[T any](c any) bool { _, ok := c.(T); return ok }

// Run runs the whole suite against h.
func Run(t *testing.T, h Harness) {
	tests := []struct {
		name string
		run  func(*testing.T, Harness)
	}{
		{"the latest release is found with a token and without", latest},
		{"releases come newest first, drafts left out, up to max", releases},
		{"a list stops at the page cap", pageCap1000},
		{"a release by tag has its assets; a tag not there is not found", byTag},
		{"an asset downloads, public without a token and private with one", download},
		{"a private repository without a token is not found, hinting the fix", privateHidden},
		{"a repository and its tags are read across pages", repoAndTags},
		{"whoami tells a classic token from a fine-grained one", whoAmI},
		{"a refused token is refused/github_token with the fix", tokenRefused},
		{"a token that cannot be read is refused/github_token, said so, with the fix", tokenUnread},
		{"a rate limit is said with when it lifts; the web site still answers", rateLimited},
		{"an unreachable GitHub is failed/offline", offline},
		{"a missing permission is refused/github_not_allowed naming it", notAllowed},
		{"GitHub failing is failed/github_failed", broken},
		{"a renamed repository is read under its new name and told", moved},
		{"the rate limit left is reported", limits},
		{"a repository hidden from a token is not found with it, and found with another", hidden},
		{"a release keeps the date it was published", publishedAt},
		{"a rate limit on one repository leaves the others", repoLimited},
		{"a repository not named owner/name is refused before GitHub is asked", badRepo},
		{"a call whose context is cancelled stops, unwrapping to context.Canceled", cancelled},
		{"an organization's repositories are read across every page, as the token sees them", orgRepos},
		{"pull requests are listed by state, head, base, since and max; one alone has its size", pulls},
		{"a pull request's reviews are read; one not there is not found", reviews},
		{"a search finds pull requests by its words, and reports its own budget", search},
		{"a spent search budget is said with when it resets, and other calls still answer", searchLimited},
		{"branches, commits, refs and comparisons are read", code},
		{"files and folders are read at a ref or the default branch", contents},
		{"an argument that would leave its GitHub path is refused before GitHub is asked", unsafeArgs},
		{"workflow runs are filtered; their jobs are read by attempt", runs},
		{"a commit's check runs and combined status are read", checks},
		{"variables are read, the organization's across pages", variables},
		{"self-hosted runners are read; a token not allowed them is told the permission", runners},
		{"labels are read, made, changed, put on and taken off", labels},
		{"a write to a renamed repository is moved, naming the new name, and changes nothing", movedWrite},
		{"a write without a token is refused before GitHub is asked", writeNoToken},
		{"a read-only token cannot write; a write token beside it can", writeTokenApart},
		{"a probe tells what the client may read and write, changing nothing", probe},
		{"a fresh read answers as a kept one does", freshRead},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.run(t, h) })
	}
}

var ctx = context.Background()

const (
	pub      = github.Repo("nayweelabs/public")
	priv     = github.Repo("nayweelabs/private")
	classic  = "ghp_classic"
	fine     = "github_pat_fine"
	fixWords = "nw-test token set"
)

// world is a GitHub with a public and a private repository, each with releases, and two accounts.
func world() *Fake {
	f := NewFake()
	f.AddRelease(pub, Rel{Tag: "v1.0.0", Assets: map[string][]byte{"a.tar.gz": []byte("one")}})
	f.AddRelease(pub, Rel{Tag: "v1.1.0", Assets: map[string][]byte{"a.tar.gz": []byte("one-one"), "checksums.txt": []byte("sums")}})
	f.AddRelease(pub, Rel{Tag: "v1.2.0-rc.1", Prerelease: true})
	f.AddRelease(pub, Rel{Tag: "v2.0.0", Draft: true})
	f.AddRepo(github.RepoInfo{Name: priv, DefaultBranch: "trunk", Private: true})
	f.AddRelease(priv, Rel{Tag: "v0.1.0", Assets: map[string][]byte{"p.zip": []byte("secret")}})
	f.AddAccount(classic, github.Account{Login: "owner", Scopes: []string{"repo", "read:org"}})
	f.AddAccount(fine, github.Account{Login: "elderlygate-ai", FineGrained: true, Expires: time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)})
	return f
}

func withToken(v string) github.TokenSource { return TokenOf(v, fixWords) }

// failure checks err is a *github.Failure of typ and reason whose detail ends with ends.
func failure(t *testing.T, err error, typ, reason, ends string) *github.Failure {
	t.Helper()
	var f *github.Failure
	if !errors.As(err, &f) {
		t.Fatalf("err = %v (%T); want a *github.Failure", err, err)
	}
	if !problem.Is(err, typ) || f.Reason != reason {
		t.Fatalf("failure %s/%s %q; want %s/%s", f.Type, f.Reason, f.Detail, typ, reason)
	}
	if !strings.HasSuffix(f.Detail, ends) {
		t.Fatalf("detail %q does not end with %q", f.Detail, ends)
	}
	return f
}

func latest(t *testing.T, h Harness) {
	for _, tok := range []github.TokenSource{nil, withToken(classic)} {
		g := h.open(t, world(), tok, nil)
		rel, err := g.LatestRelease(ctx, pub)
		if err != nil || rel.Tag != "v1.1.0" {
			t.Fatalf("LatestRelease (token %v) = %+v, %v; want v1.1.0", tok != nil, rel, err)
		}
	}
	f := world()
	f.AddRepo(github.RepoInfo{Name: "nayweelabs/empty", DefaultBranch: "main"})
	_, err := h.open(t, f, nil, nil).LatestRelease(ctx, "nayweelabs/empty")
	failure(t, err, problem.TypeNotFound, "", "a GitHub token is needed")
}

func releases(t *testing.T, h Harness) {
	g := h.open(t, world(), nil, nil)
	got, err := g.Releases(ctx, pub, 0)
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, r := range got {
		tags = append(tags, r.Tag)
	}
	if want := []string{"v1.2.0-rc.1", "v1.1.0", "v1.0.0"}; !slices.Equal(tags, want) {
		t.Fatalf("Releases = %v; want %v", tags, want)
	}
	if !got[0].Prerelease || got[1].Prerelease {
		t.Errorf("prerelease flags = %v, %v; want true, false", got[0].Prerelease, got[1].Prerelease)
	}
	if !got[1].Published.After(got[2].Published) || got[1].URL == "" || len(got[1].Assets) != 2 {
		t.Errorf("release %+v lost its time, page or assets", got[1])
	}
	two, err := g.Releases(ctx, pub, 2)
	if err != nil || len(two) != 2 || two[1].Tag != "v1.1.0" {
		t.Fatalf("Releases max 2 = %+v, %v", two, err)
	}
}

func pageCap1000(t *testing.T, h Harness) {
	f := NewFake()
	for i := range 1100 {
		f.AddRelease(pub, Rel{Tag: fmt.Sprintf("v0.0.%d", i), Draft: i%10 == 0})
		f.AddTag(pub, fmt.Sprintf("t%d", i), fmt.Sprintf("%040d", i))
	}
	g := h.open(t, f, nil, nil)
	// Every tenth release a draft: ten pages hold 900 releases, so the page cap, not max, ends the list.
	got, err := g.Releases(ctx, pub, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 900 || got[0].Tag != "v0.0.1099" || got[899].Tag != "v0.0.101" {
		t.Fatalf("Releases read %d, %s…%s; want the 900 releases of the newest 1000", len(got), got[0].Tag, got[len(got)-1].Tag)
	}
	tags, err := g.Tags(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 1000 || tags[999].Name != "t999" {
		t.Fatalf("Tags read %d; want the first 1000", len(tags))
	}
}

func byTag(t *testing.T, h Harness) {
	g := h.open(t, world(), nil, nil)
	rel, err := g.ReleaseByTag(ctx, pub, "v1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	want := []github.Asset{{Name: "a.tar.gz", Size: 7}, {Name: "checksums.txt", Size: 4}}
	if rel.Tag != "v1.1.0" || !slices.Equal(rel.Assets, want) {
		t.Fatalf("ReleaseByTag = %+v; want assets %+v", rel, want)
	}
	_, err = g.ReleaseByTag(ctx, pub, "v9.9.9")
	failure(t, err, problem.TypeNotFound, "", "a GitHub token is needed")
	_, err = g.ReleaseByTag(ctx, pub, "v2.0.0")
	failure(t, err, problem.TypeNotFound, "", "a GitHub token is needed")
}

func download(t *testing.T, h Harness) {
	var buf bytes.Buffer
	if err := h.open(t, world(), nil, nil).DownloadAsset(ctx, pub, "v1.1.0", "a.tar.gz", &buf); err != nil || buf.String() != "one-one" {
		t.Fatalf("public download = %q, %v", buf.String(), err)
	}
	buf.Reset()
	g := h.open(t, world(), withToken(classic), nil)
	if err := g.DownloadAsset(ctx, priv, "v0.1.0", "p.zip", &buf); err != nil || buf.String() != "secret" {
		t.Fatalf("private download with a token = %q, %v", buf.String(), err)
	}
	err := g.DownloadAsset(ctx, priv, "v0.1.0", "missing.zip", &buf)
	failure(t, err, problem.TypeNotFound, "", "missing.zip in nayweelabs/private v0.1.0 was not found")
	err = h.open(t, world(), nil, nil).DownloadAsset(ctx, pub, "v1.1.0", "missing.zip", &buf)
	failure(t, err, problem.TypeNotFound, "", "a GitHub token is needed")
}

func privateHidden(t *testing.T, h Harness) {
	g := h.open(t, world(), TokenOf("", fixWords), nil)
	_, err := g.Repo(ctx, priv)
	failure(t, err, problem.TypeNotFound, "", "if it is private, set a token: "+fixWords)
	_, err = g.LatestRelease(ctx, priv)
	failure(t, err, problem.TypeNotFound, "", "if it is private, set a token: "+fixWords)
	err = g.DownloadAsset(ctx, priv, "v0.1.0", "p.zip", &bytes.Buffer{})
	failure(t, err, problem.TypeNotFound, "", "if it is private, set a token: "+fixWords)
	_, err = h.open(t, world(), withToken(classic), nil).Repo(ctx, "nayweelabs/nowhere")
	failure(t, err, problem.TypeNotFound, "", "check what it can see: "+fixWords)
}

func repoAndTags(t *testing.T, h Harness) {
	f := world()
	for i := range 150 {
		f.AddTag(priv, fmt.Sprintf("t%d", i), fmt.Sprintf("%040d", i))
	}
	g := h.open(t, f, withToken(fine), nil)
	info, err := g.Repo(ctx, priv)
	if want := (github.RepoInfo{Name: priv, DefaultBranch: "trunk", Private: true}); err != nil || info != want {
		t.Fatalf("Repo = %+v, %v; want %+v", info, err, want)
	}
	tags, err := g.Tags(ctx, priv)
	if err != nil || len(tags) != 150 || tags[149] != (github.Tag{Name: "t149", SHA: fmt.Sprintf("%040d", 149)}) {
		t.Fatalf("Tags = %d tags, %v; want all 150", len(tags), err)
	}
}

func whoAmI(t *testing.T, h Harness) {
	a, err := h.open(t, world(), withToken(classic), nil).WhoAmI(ctx)
	if err != nil || a.Login != "owner" || a.FineGrained || !slices.Equal(a.Scopes, []string{"repo", "read:org"}) || !a.Expires.IsZero() {
		t.Fatalf("classic WhoAmI = %+v, %v", a, err)
	}
	a, err = h.open(t, world(), withToken(fine), nil).WhoAmI(ctx)
	if err != nil || a.Login != "elderlygate-ai" || !a.FineGrained || len(a.Scopes) != 0 || !a.Expires.Equal(time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("fine-grained WhoAmI = %+v, %v", a, err)
	}
	g := h.open(t, world(), TokenOf("", fixWords), nil)
	_, err = g.WhoAmI(ctx)
	failure(t, err, problem.TypeRefused, github.ReasonToken, "the token's account: no GitHub token is set; "+fixWords)
	if l := g.Limits(); len(l) != 0 {
		t.Errorf("WhoAmI without a token asked GitHub (limits %+v); want it answered at once", l)
	}
}

// unreadable is a TokenSource whose token cannot be read.
type unreadable struct{}

func (unreadable) Token(context.Context) (string, error) {
	return "", errors.New("the keychain is locked")
}
func (unreadable) Fix() string { return fixWords }

func tokenUnread(t *testing.T, h Harness) {
	g := h.open(t, world(), unreadable{}, nil)
	_, err := g.Repo(ctx, pub)
	failure(t, err, problem.TypeRefused, github.ReasonToken, string(pub)+": the GitHub token cannot be read (the keychain is locked); "+fixWords)
	_, err = g.WhoAmI(ctx)
	failure(t, err, problem.TypeRefused, github.ReasonToken, "the token's account: the GitHub token cannot be read (the keychain is locked); "+fixWords)
}

func tokenRefused(t *testing.T, h Harness) {
	f := world()
	f.TokenRefused()
	g := h.open(t, f, withToken(classic), nil)
	_, err := g.WhoAmI(ctx)
	failure(t, err, problem.TypeRefused, github.ReasonToken, ": GitHub refused the token: it is wrong, expired or revoked (401 Unauthorized: Bad credentials); "+fixWords)
	_, err = g.ReleaseByTag(ctx, pub, "v1.1.0")
	failure(t, err, problem.TypeRefused, github.ReasonToken, "; "+fixWords)
	_, err = h.open(t, world(), withToken("ghp_unknown"), nil).LatestRelease(ctx, pub)
	failure(t, err, problem.TypeRefused, github.ReasonToken, "; "+fixWords)
}

func rateLimited(t *testing.T, h Harness) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	f := world()
	f.RateLimited(until)
	_, err := h.open(t, f, withToken(classic), nil).Repo(ctx, pub)
	got := failure(t, err, problem.TypeRefused, github.ReasonRateLimited, "asked again after "+until.Local().Format("15:04:05"))
	if !got.Until.Equal(until) {
		t.Errorf("Until = %v; want %v", got.Until, until)
	}
	g := h.open(t, f, nil, nil)
	if rel, err := g.LatestRelease(ctx, pub); err != nil || rel.Tag != "v1.1.0" {
		t.Errorf("LatestRelease without a token while limited = %+v, %v; want it from the web site", rel, err)
	}
	if err := g.DownloadAsset(ctx, pub, "v1.0.0", "a.tar.gz", &bytes.Buffer{}); err != nil {
		t.Errorf("a public download while limited = %v; want it from the web site", err)
	}
}

func offline(t *testing.T, h Harness) {
	f := world()
	f.Offline()
	for _, tok := range []github.TokenSource{nil, withToken(classic)} {
		g := h.open(t, f, tok, nil)
		_, err := g.Repo(ctx, pub)
		failure(t, err, problem.TypeFailed, github.ReasonOffline, "check the network")
		_, err = g.LatestRelease(ctx, pub)
		failure(t, err, problem.TypeFailed, github.ReasonOffline, "check the network")
		err = g.DownloadAsset(ctx, pub, "v1.0.0", "a.tar.gz", &bytes.Buffer{})
		failure(t, err, problem.TypeFailed, github.ReasonOffline, "check the network")
	}
}

func notAllowed(t *testing.T, h Harness) {
	f := world()
	f.NotAllowed("contents=read", "metadata=read")
	_, err := h.open(t, f, withToken(fine), nil).Repo(ctx, priv)
	got := failure(t, err, problem.TypeRefused, github.ReasonNotAllowed, "; "+fixWords)
	if !slices.Equal(got.Need, []string{"contents=read", "metadata=read"}) {
		t.Errorf("Need = %v", got.Need)
	}
}

func broken(t *testing.T, h Harness) {
	f := world()
	f.Broken()
	_, err := h.open(t, f, withToken(classic), nil).Releases(ctx, pub, 0)
	got := failure(t, err, problem.TypeFailed, github.ReasonFailed, "try again later")
	if strings.Contains(got.Detail, classic) {
		t.Errorf("detail %q holds the token", got.Detail)
	}
}

func moved(t *testing.T, h Harness) {
	const old, now = github.Repo("nayweelabs/old"), github.Repo("nayweelabs/new")
	f := world()
	f.AddRelease(old, Rel{Tag: "v3.0.0", Assets: map[string][]byte{"x": []byte("x")}})
	f.Moved(old, now)
	var told [][2]github.Repo
	g := h.open(t, f, withToken(classic), func(o, n github.Repo) { told = append(told, [2]github.Repo{o, n}) })
	info, err := g.Repo(ctx, old)
	if err != nil || info.Name != now {
		t.Fatalf("Repo(old) = %+v, %v; want it under %s", info, err, now)
	}
	if rel, err := g.ReleaseByTag(ctx, old, "v3.0.0"); err != nil || rel.Tag != "v3.0.0" {
		t.Fatalf("ReleaseByTag(old) = %+v, %v", rel, err)
	}
	if len(told) == 0 {
		t.Fatal("OnMoved was not told")
	}
	for _, m := range told {
		if m != [2]github.Repo{old, now} {
			t.Errorf("OnMoved told %v; want %s → %s", m, old, now)
		}
	}
}

func limits(t *testing.T, h Harness) {
	g := h.open(t, world(), withToken(classic), nil)
	if _, err := g.Repo(ctx, pub); err != nil {
		t.Fatal(err)
	}
	got := g.Limits()
	if len(got) != 1 || got[0].Resource != "core" || got[0].Remaining != 4999 || got[0].Reset.IsZero() {
		t.Fatalf("Limits = %+v; want core with 4999 left", got)
	}
}

func cancelled(t *testing.T, h Harness) {
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for _, tok := range []github.TokenSource{nil, withToken(classic)} {
		g := h.open(t, world(), tok, nil)
		calls := map[string]error{}
		_, calls["LatestRelease"] = g.LatestRelease(stopped, pub)
		_, calls["Repo"] = g.Repo(stopped, pub)
		calls["DownloadAsset"] = g.DownloadAsset(stopped, pub, "v1.1.0", "a.tar.gz", &bytes.Buffer{})
		_, calls["WhoAmI"] = g.WhoAmI(stopped)
		for name, err := range calls {
			stoppedCall(t, fmt.Sprintf("%s (token %v)", name, tok != nil), err)
		}
	}
	live, end := context.WithCancel(ctx)
	defer end()
	g := h.open(t, world(), cancelling{end}, nil)
	_, err := g.Repo(live, pub)
	stoppedCall(t, "Repo whose TokenSource met the end of its context", err)
}

// stoppedCall checks err is a stopped call that unwraps to context.Canceled.
func stoppedCall(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%s = %v; want it to unwrap to context.Canceled", name, err)
	}
	failure(t, err, problem.TypeFailed, "", "the call was stopped (context canceled)")
}

// cancelling is a TokenSource whose context ends while it is asked: it gives the context's error.
type cancelling struct{ cancel context.CancelFunc }

func (c cancelling) Token(ctx context.Context) (string, error) {
	c.cancel()
	return "", ctx.Err()
}
func (cancelling) Fix() string { return fixWords }

func badRepo(t *testing.T, h Harness) {
	g := h.open(t, world(), withToken(classic), nil)
	for _, r := range []github.Repo{"nayweelabs/public/../../user", "../public", "nayweelabs", ""} {
		calls := map[string]error{}
		_, calls["LatestRelease"] = g.LatestRelease(ctx, r)
		_, calls["Releases"] = g.Releases(ctx, r, 0)
		_, calls["ReleaseByTag"] = g.ReleaseByTag(ctx, r, "v1.1.0")
		calls["DownloadAsset"] = g.DownloadAsset(ctx, r, "v1.1.0", "a.tar.gz", &bytes.Buffer{})
		_, calls["Repo"] = g.Repo(ctx, r)
		_, calls["Tags"] = g.Tags(ctx, r)
		for _, err := range calls {
			failure(t, err, problem.TypeRefused, "", "name it as owner/name")
		}
	}
	if l := g.Limits(); len(l) != 0 {
		t.Errorf("a refused repository asked GitHub (limits %+v)", l)
	}
}

func hidden(t *testing.T, h Harness) {
	f := world()
	f.Hidden(priv, fine)
	_, err := h.open(t, f, withToken(fine), nil).Repo(ctx, priv)
	failure(t, err, problem.TypeNotFound, "", string(priv)+" was not found with the token; check what it can see: "+fixWords)
	_, err = h.open(t, f, withToken(fine), nil).Releases(ctx, priv, 0)
	failure(t, err, problem.TypeNotFound, "", "the releases of "+string(priv)+" were not found with the token; check what it can see: "+fixWords)
	err = h.open(t, f, withToken(fine), nil).DownloadAsset(ctx, priv, "v0.1.0", "p.zip", &bytes.Buffer{})
	failure(t, err, problem.TypeNotFound, "", "check what it can see: "+fixWords)
	if _, err := h.open(t, f, withToken(classic), nil).Repo(ctx, priv); err != nil {
		t.Fatalf("Repo with a token it is not hidden from = %v", err)
	}
}

func publishedAt(t *testing.T, h Harness) {
	at := time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)
	f := world()
	f.AddRelease(pub, Rel{Tag: "v3.0.0", Published: at})
	g := h.open(t, f, withToken(classic), nil)
	rel, err := g.ReleaseByTag(ctx, pub, "v3.0.0")
	if err != nil || !rel.Published.Equal(at) {
		t.Fatalf("ReleaseByTag = %+v, %v; want it published %v", rel, err, at)
	}
	rels, err := g.Releases(ctx, pub, 1)
	if err != nil || len(rels) != 1 || rels[0].Tag != "v3.0.0" {
		t.Fatalf("Releases = %+v, %v; want v3.0.0 newest, as added last", rels, err)
	}
}

func repoLimited(t *testing.T, h Harness) {
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	f := world()
	f.RateLimitedOn(priv, until)
	g := h.open(t, f, withToken(classic), nil)
	_, err := g.Repo(ctx, priv)
	got := failure(t, err, problem.TypeRefused, github.ReasonRateLimited, "")
	failure(t, err, problem.TypeRefused, github.ReasonRateLimited, "asked again after "+got.Until.Local().Format("15:04:05"))
	if d := got.Until.Sub(until); d < -2*time.Second || d > 2*time.Second {
		t.Errorf("Until = %v; want %v, give or take the second Retry-After counts in", got.Until, until)
	}
	if l := g.Limits(); len(l) != 1 || l[0].Remaining != 4999 {
		t.Errorf("Limits = %+v; want core with 4999 left, as one repository's limit spends none of the others'", l)
	}
	if _, err := g.Repo(ctx, pub); err != nil {
		t.Fatalf("Repo of another repository = %v; want it answered", err)
	}
}
