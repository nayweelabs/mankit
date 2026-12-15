// Package githubtest is the GitHub port's test kit: a Fake that holds a GitHub in memory and is a client of it, a Server that emulates GitHub's API and web site over that same Fake, and Run, the one suite both the Fake and the REST adapter on the Server pass, so the Fake cannot drift from the adapter.
package githubtest

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/internal/fault"
)

// Rel is one release a Fake holds.
type Rel struct {
	Tag        string
	Prerelease bool
	Draft      bool
	Assets     map[string][]byte
	Published  time.Time // zero is an hour after the release before it, from 2026-01-01; releases stay in the order added, whatever their dates
}

// pageCap is how many entries a list reads: the adapter's ten pages of 100.
const pageCap = 1000

// Fake is a GitHub held in memory, and a client of it that implements every area interface of the port, as the REST adapter would answer.
// Its builders set what GitHub holds and how it fails; Server serves the same GitHub over HTTP.
type Fake struct {
	// Token is what the Fake's own client sends, as Config.Token; nil is none.
	Token github.TokenSource
	// WriteToken is what the Fake's own client sends for writes, as Config.WriteToken; nil writes with Token.
	WriteToken github.TokenSource
	// OnMoved is told of a renamed repository, as Config.OnMoved.
	OnMoved func(old, new github.Repo)

	mu         sync.Mutex
	repos      map[github.Repo]*repo
	moved      map[github.Repo]github.Repo
	hidden     map[github.Repo]map[string]bool // repository → the tokens that cannot see it
	repoLimits map[github.Repo]time.Time       // repository → when its rate limit lifts
	accounts   map[string]github.Account
	refused    bool
	limitUntil time.Time
	offline    bool
	need       []string
	broken     bool
	remaining  int
	used       bool
	nextID     int
	calls      []string

	readOnly        map[string]bool              // tokens GitHub lets read, never write
	orgVars         map[string][]github.Variable // organization → its variables, which each of its repositories sees
	runners         map[string][]github.Runner   // organization → its self-hosted runners
	searchUntil     time.Time                    // when the search budget, spent, resets
	searchRemaining int
	searched        bool
}

type repo struct {
	info     github.RepoInfo
	id       int
	releases []*release // oldest first
	tags     []github.Tag

	pulls    []*pull // oldest first
	labels   []github.Label
	branches []github.Branch
	commits  map[string][]github.Commit // ref → its commits, newest first
	compares map[string]github.Comparison
	files    map[string]map[string][]byte // ref → path → body
	runs     []github.Run                 // oldest first
	jobs     []github.Job
	checks   map[string][]github.CheckRun
	statuses map[string][]github.CommitStatus
	vars     map[string]string
}

type release struct {
	rel       Rel
	published time.Time
	assets    []asset
}

type asset struct {
	id   int
	name string
	body []byte
}

// limitReset is when the Fake's rate limit would reset; it never does in a test.
var limitReset = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

// published is when the first release was made; each later one an hour after.
var published = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// NewFake is an empty GitHub with a full rate limit.
func NewFake() *Fake {
	return &Fake{repos: map[github.Repo]*repo{}, moved: map[github.Repo]github.Repo{}, hidden: map[github.Repo]map[string]bool{}, repoLimits: map[github.Repo]time.Time{}, accounts: map[string]github.Account{}, remaining: 5000,
		readOnly: map[string]bool{}, orgVars: map[string][]github.Variable{}, runners: map[string][]github.Runner{}, searchRemaining: 30}
}

// TokenOf is a TokenSource giving value, with fix as its Fix.
func TokenOf(value, fix string) github.TokenSource { return token{value, fix} }

type token struct{ value, fix string }

func (t token) Token(context.Context) (string, error) { return t.value, nil }
func (t token) Fix() string                           { return t.fix }

// AddRepo adds the repository info describes, or changes it.
func (f *Fake) AddRepo(info github.RepoInfo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.repoLocked(info.Name).info = info
}

func (f *Fake) repoLocked(name github.Repo) *repo {
	r, ok := f.repos[name]
	if !ok {
		f.nextID++
		r = &repo{info: github.RepoInfo{Name: name, DefaultBranch: "main"}, id: f.nextID, commits: map[string][]github.Commit{}, compares: map[string]github.Comparison{},
			files: map[string]map[string][]byte{}, checks: map[string][]github.CheckRun{}, statuses: map[string][]github.CommitStatus{}, vars: map[string]string{}}
		f.repos[name] = r
	}
	return r
}

// AddRelease adds rel to r as its newest release, adding a public r when it is not there.
func (f *Fake) AddRelease(r github.Repo, rel Rel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	n := &release{rel: rel, published: rel.Published}
	if n.published.IsZero() {
		n.published = published.Add(time.Duration(len(rp.releases)) * time.Hour)
	}
	names := make([]string, 0, len(rel.Assets))
	for name := range rel.Assets {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		f.nextID++
		n.assets = append(n.assets, asset{id: f.nextID, name: name, body: rel.Assets[name]})
	}
	rp.releases = append(rp.releases, n)
}

// AddTag adds the tag name at sha to r, adding a public r when it is not there.
func (f *Fake) AddTag(r github.Repo, name, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rp := f.repoLocked(r)
	rp.tags = append(rp.tags, github.Tag{Name: name, SHA: sha})
}

// AddAccount makes token one GitHub takes, belonging to a; a token not added is refused.
func (f *Fake) AddAccount(token string, a github.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accounts[token] = a
}

// Moved renames old to new: reads of old follow to new and tell OnMoved.
func (f *Fake) Moved(old, new github.Repo) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.repoLocked(old)
	delete(f.repos, old)
	r.info.Name = new
	f.repos[new] = r
	f.moved[old] = new
}

// TokenRefused makes the API refuse every token, as GitHub does a wrong, expired or revoked one.
func (f *Fake) TokenRefused() { f.set(func() { f.refused = true }) }

// RateLimited makes the API refuse every call for its rate limit until until; the web site still answers.
func (f *Fake) RateLimited(until time.Time) { f.set(func() { f.limitUntil = until }) }

// RateLimitedOn makes the API refuse calls on r alone for its rate limit until until, as RateLimited does every call; r is the repository's current name, after Moved.
func (f *Fake) RateLimitedOn(r github.Repo, until time.Time) {
	f.set(func() { f.repoLimits[r] = until })
}

// Hidden makes r not found for token, a token GitHub takes, as GitHub answers a private repository the token was not given; r is the repository's current name, after Moved.
func (f *Fake) Hidden(r github.Repo, token string) {
	f.set(func() {
		if f.hidden[r] == nil {
			f.hidden[r] = map[string]bool{}
		}
		f.hidden[r][token] = true
	})
}

// Offline makes GitHub unreachable, the API and the web site alike.
func (f *Fake) Offline() { f.set(func() { f.offline = true }) }

// NotAllowed makes the API refuse every call a permission, naming need.
func (f *Fake) NotAllowed(need ...string) { f.set(func() { f.need = need }) }

// Broken makes the API fail on its side, as a 500.
func (f *Fake) Broken() { f.set(func() { f.broken = true }) }

func (f *Fake) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// Calls is every call made to the Fake's own client, in order, such as "Repo o/r".
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Limits is the core rate limit, once the API was called, and the search one, once it searched.
func (f *Fake) Limits() []github.Limit {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []github.Limit{}
	if f.used {
		out = append(out, github.Limit{Resource: "core", Remaining: f.remaining, Reset: limitReset})
	}
	if f.searched {
		out = append(out, github.Limit{Resource: "search", Remaining: f.searchRemaining, Reset: f.searchReset()})
	}
	return out
}

// outcome is how GitHub answers one call; zero is it answers.
type outcome struct {
	kind    fault.Kind
	seen    bool
	said    string
	until   time.Time
	one     bool // the rate limit is on one repository alone, so the calls left stay as they are
	need    []string
	newName github.Repo // moved: the repository's new name
	cause   error       // the context's error, for Stopped
}

func (o outcome) failed() bool { return o.kind != 0 }

// gate is how the API answers any call with token before it looks at what was asked: unreachable, the token refused, rate limited, not allowed, broken. It counts the call against the rate limit.
func (f *Fake) gate(token string) outcome {
	switch {
	case f.offline:
		return outcome{kind: fault.Offline, said: "the network is down"}
	case token != "" && (f.refused || !f.known(token)):
		return outcome{kind: fault.Token, said: "401 Unauthorized: Bad credentials"}
	case !f.limitUntil.IsZero():
		f.used, f.remaining = true, 0
		return outcome{kind: fault.RateLimited, until: f.limitUntil}
	}
	f.used = true
	if f.remaining > 0 {
		f.remaining--
	}
	switch {
	case f.need != nil:
		return outcome{kind: fault.NotAllowed, said: "403 Forbidden: Resource not accessible by personal access token", need: f.need}
	case f.broken:
		return outcome{kind: fault.Failed, said: "500 Internal Server Error"}
	}
	return outcome{}
}

func (f *Fake) known(token string) bool {
	_, ok := f.accounts[token]
	return ok
}

// find is the repository name names, following a rename, and the name it was renamed to, as access lets token reach it.
func (f *Fake) find(name github.Repo, token string) (*repo, github.Repo, outcome) {
	var renamed github.Repo
	if to, ok := f.moved[name]; ok {
		name, renamed = to, to
	}
	r := f.repos[name]
	if o := f.access(name, r, token); o.failed() {
		return nil, "", o
	}
	return r, renamed, outcome{}
}

// access is how the API answers token on the repository r named name now (nil when there is none): not found when it is missing, private without a token, or hidden from the token; rate limited when it is.
func (f *Fake) access(name github.Repo, r *repo, token string) outcome {
	if r == nil || r.info.Private && token == "" || token != "" && f.hidden[name][token] {
		return outcome{kind: fault.NotFound}
	}
	if until, ok := f.repoLimits[name]; ok {
		return outcome{kind: fault.RateLimited, until: until, one: true}
	}
	return outcome{}
}

// latest is the newest release that is neither a draft nor a prerelease.
func (r *repo) latest() *release {
	for i := len(r.releases) - 1; i >= 0; i-- {
		if rel := r.releases[i]; !rel.rel.Draft && !rel.rel.Prerelease {
			return rel
		}
	}
	return nil
}

// newest is the releases newest first, as many as a list reads.
func (r *repo) newest() []*release {
	out := slices.Clone(r.releases)
	slices.Reverse(out)
	return out[:min(len(out), pageCap)]
}

func (r *repo) byTag(tag string) *release {
	for _, rel := range r.releases {
		if rel.rel.Tag == tag && !rel.rel.Draft {
			return rel
		}
	}
	return nil
}

func (rel *release) port(r *repo) github.Release {
	out := github.Release{Tag: rel.rel.Tag, URL: htmlURL(r.info.Name, rel.rel.Tag), Published: rel.published, Prerelease: rel.rel.Prerelease}
	for _, a := range rel.assets {
		out.Assets = append(out.Assets, github.Asset{Name: a.name, Size: int64(len(a.body))})
	}
	return out
}

func htmlURL(r github.Repo, tag string) string {
	return fmt.Sprintf("https://github.com/%s/releases/tag/%s", r, tag)
}

// start is the beginning of every call of the Fake's client: the call noted, a call whose context ended stopped, the token read; fail says how the call went wrong.
func (f *Fake) start(ctx context.Context, call string, args ...string) (token string, fail func(outcome) error, err error) {
	return f.startWith(ctx, f.Token, call, args...)
}

// startWith is start with the token source asked, Token or WriteToken; its Fix is the one a failure ends with.
func (f *Fake) startWith(ctx context.Context, source github.TokenSource, call string, args ...string) (token string, fail func(outcome) error, err error) {
	f.mu.Lock()
	f.calls = append(f.calls, strings.Join(append([]string{call}, args...), " "))
	f.mu.Unlock()
	fix := ""
	if source != nil {
		fix = source.Fix()
	}
	fail = func(o outcome) error {
		return fault.Fault{Kind: o.kind, Call: call, Args: args, Said: o.said, Until: o.until, NewName: string(o.newName), Need: o.need, Token: token != "", Seen: o.seen, Cause: o.cause}.Failure(fix)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, fail(outcome{kind: fault.Stopped, said: err.Error(), cause: err})
	}
	if source == nil {
		return "", fail, nil
	}
	t, err := source.Token(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, fail(outcome{kind: fault.Stopped, said: ctx.Err().Error(), cause: ctx.Err()})
		}
		return "", nil, fail(outcome{kind: fault.Unread, said: err.Error()})
	}
	token = t
	return token, fail, nil
}

// tell passes a rename on to OnMoved, outside the Fake's lock.
func (f *Fake) tell(old, new github.Repo) {
	if new != "" && f.OnMoved != nil {
		f.OnMoved(old, new)
	}
}

// LatestRelease is the newest release that is neither a draft nor a prerelease; without a token only its Tag, from the web site, when it answers.
func (f *Fake) LatestRelease(ctx context.Context, r github.Repo) (github.Release, error) {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return github.Release{}, err
	}
	token, fail, err := f.start(ctx, fault.LatestRelease, string(r))
	if err != nil {
		return github.Release{}, err
	}
	f.mu.Lock()
	if token == "" {
		if tag, ok := f.webLatest(r); ok {
			f.mu.Unlock()
			return github.Release{Tag: tag}, nil
		}
	}
	rel, renamed, o := f.apiLatest(r, token)
	f.mu.Unlock()
	if o.failed() {
		return github.Release{}, fail(o)
	}
	f.tell(r, renamed)
	return rel, nil
}

// webLatest is the tag the web site's releases/latest redirects to, for a public repository under its own name.
func (f *Fake) webLatest(name github.Repo) (string, bool) {
	r, ok := f.repos[name]
	if f.offline || !ok || r.info.Private {
		return "", false
	}
	if rel := r.latest(); rel != nil {
		return rel.rel.Tag, true
	}
	return "", false
}

func (f *Fake) apiLatest(name github.Repo, token string) (github.Release, github.Repo, outcome) {
	if o := f.gate(token); o.failed() {
		return github.Release{}, "", o
	}
	r, renamed, o := f.find(name, token)
	if o.failed() {
		return github.Release{}, "", o
	}
	rel := r.latest()
	if rel == nil {
		return github.Release{}, "", outcome{kind: fault.NotFound}
	}
	return rel.port(r), renamed, outcome{}
}

// Releases is at most max releases, newest first, drafts left out, from the entries a list reads.
func (f *Fake) Releases(ctx context.Context, r github.Repo, max int) ([]github.Release, error) {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return nil, err
	}
	token, fail, err := f.start(ctx, fault.Releases, string(r))
	if err != nil {
		return nil, err
	}
	if max <= 0 {
		max = pageCap
	}
	f.mu.Lock()
	o := f.gate(token)
	var rp *repo
	var renamed github.Repo
	if !o.failed() {
		rp, renamed, o = f.find(r, token)
	}
	var out []github.Release
	if !o.failed() {
		for _, rel := range rp.newest() {
			if !rel.rel.Draft && len(out) < max {
				out = append(out, rel.port(rp))
			}
		}
	}
	f.mu.Unlock()
	if o.failed() {
		return nil, fail(o)
	}
	f.tell(r, renamed)
	return out, nil
}

// ReleaseByTag is the release tagged tag, with its Assets.
func (f *Fake) ReleaseByTag(ctx context.Context, r github.Repo, tag string) (github.Release, error) {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return github.Release{}, err
	}
	token, fail, err := f.start(ctx, fault.ReleaseByTag, string(r), tag)
	if err != nil {
		return github.Release{}, err
	}
	f.mu.Lock()
	rel, renamed, o := f.apiByTag(r, tag, token)
	f.mu.Unlock()
	if o.failed() {
		return github.Release{}, fail(o)
	}
	f.tell(r, renamed)
	return rel, nil
}

func (f *Fake) apiByTag(name github.Repo, tag, token string) (github.Release, github.Repo, outcome) {
	if o := f.gate(token); o.failed() {
		return github.Release{}, "", o
	}
	r, renamed, o := f.find(name, token)
	if o.failed() {
		return github.Release{}, "", o
	}
	rel := r.byTag(tag)
	if rel == nil {
		return github.Release{}, "", outcome{kind: fault.NotFound}
	}
	return rel.port(r), renamed, outcome{}
}

// DownloadAsset writes the file name of release tag to w: without a token from the web site, with one through the API.
func (f *Fake) DownloadAsset(ctx context.Context, r github.Repo, tag, name string, w io.Writer) error {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return err
	}
	token, fail, err := f.start(ctx, fault.DownloadAsset, string(r), tag, name)
	if err != nil {
		return err
	}
	f.mu.Lock()
	body, renamed, o := f.download(r, tag, name, token)
	f.mu.Unlock()
	if o.failed() {
		return fail(o)
	}
	f.tell(r, renamed)
	_, err = w.Write(body)
	return err
}

func (f *Fake) download(name github.Repo, tag, file, token string) ([]byte, github.Repo, outcome) {
	if token == "" {
		if f.offline {
			return nil, "", outcome{kind: fault.Offline, said: "the network is down"}
		}
		if to, ok := f.moved[name]; ok {
			name = to
		}
		r, ok := f.repos[name]
		if !ok || r.info.Private {
			return nil, "", outcome{kind: fault.NotFound}
		}
		if rel := r.byTag(tag); rel != nil {
			if a, ok := rel.asset(file); ok {
				return a.body, "", outcome{}
			}
		}
		return nil, "", outcome{kind: fault.NotFound}
	}
	_, renamed, o := f.apiByTag(name, tag, token)
	if o.failed() {
		return nil, "", o
	}
	r, _, _ := f.find(name, token)
	a, ok := r.byTag(tag).asset(file)
	if !ok {
		return nil, "", outcome{kind: fault.NotFound, seen: true}
	}
	if o := f.gate(token); o.failed() {
		return nil, "", o
	}
	return a.body, renamed, outcome{}
}

func (rel *release) asset(name string) (asset, bool) {
	for _, a := range rel.assets {
		if a.name == name {
			return a, true
		}
	}
	return asset{}, false
}

// Repo is what r is, under its name now.
func (f *Fake) Repo(ctx context.Context, r github.Repo) (github.RepoInfo, error) {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return github.RepoInfo{}, err
	}
	token, fail, err := f.start(ctx, fault.Repo, string(r))
	if err != nil {
		return github.RepoInfo{}, err
	}
	f.mu.Lock()
	o := f.gate(token)
	var info github.RepoInfo
	var renamed github.Repo
	if !o.failed() {
		var rp *repo
		if rp, renamed, o = f.find(r, token); !o.failed() {
			info = rp.info
		}
	}
	f.mu.Unlock()
	if o.failed() {
		return github.RepoInfo{}, fail(o)
	}
	f.tell(r, renamed)
	return info, nil
}

// Tags is every tag of r, up to the entries a list reads.
func (f *Fake) Tags(ctx context.Context, r github.Repo) ([]github.Tag, error) {
	if _, err := github.ParseRepo(string(r)); err != nil {
		return nil, err
	}
	token, fail, err := f.start(ctx, fault.Tags, string(r))
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	o := f.gate(token)
	var tags []github.Tag
	var renamed github.Repo
	if !o.failed() {
		var rp *repo
		if rp, renamed, o = f.find(r, token); !o.failed() {
			tags = slices.Clone(rp.tags[:min(len(rp.tags), pageCap)])
		}
	}
	f.mu.Unlock()
	if o.failed() {
		return nil, fail(o)
	}
	f.tell(r, renamed)
	return tags, nil
}

// WhoAmI is the account the token belongs to; without one it is refused without asking GitHub.
func (f *Fake) WhoAmI(ctx context.Context) (github.Account, error) {
	token, fail, err := f.start(ctx, fault.WhoAmI)
	if err != nil {
		return github.Account{}, err
	}
	if token == "" {
		return github.Account{}, fail(outcome{kind: fault.Token}) // the adapter does not ask GitHub
	}
	f.mu.Lock()
	a, o := f.whoAmI(token)
	f.mu.Unlock()
	if o.failed() {
		return github.Account{}, fail(o)
	}
	return a, nil
}

func (f *Fake) whoAmI(token string) (github.Account, outcome) {
	if o := f.gate(token); o.failed() {
		return github.Account{}, o
	}
	return f.account(token)
}

// account is whose token is, once the API let the call through.
func (f *Fake) account(token string) (github.Account, outcome) {
	if token == "" {
		return github.Account{}, outcome{kind: fault.Token, said: "401 Unauthorized: Requires authentication"}
	}
	return f.accounts[token], outcome{}
}
