// Package rest is the GitHub port's REST adapter: the one place that knows GitHub's hosts, paths, headers, pages, statuses, rate limits and ETags.
package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/github/internal/fault"
	"go.naywee.com/mankit/v5/store"
)

const (
	apiTimeout     = 20 * time.Second
	maxBody        = 16 << 20
	maxRedirects   = 10
	secondaryWait  = 10 * time.Second
	defaultInFlght = 8
	apiVersion     = "2022-11-28"
)

// GitHub's own hosts; the configured API and Web hosts join them.
var githubHosts = []string{
	"github.com",
	"api.github.com",
	"objects.githubusercontent.com",
	"release-assets.githubusercontent.com",
}

// Config is what New needs; the port's Config, with its token source and callbacks in plain terms.
type Config struct {
	API, Web    string
	Token       func(ctx context.Context) (string, error) // nil is no token
	HTTP        *http.Client
	Cache       *store.Scope
	CachePrefix store.Key
	MaxInFlight int
	Now         func() time.Time
	OnMoved     func(old, new string)
}

// Error is a call gone wrong, with the facts the port words it from.
type Error struct {
	Kind  fault.Kind
	Said  string // what GitHub or the network said, never the token
	Until time.Time
	Need  []string
	Token bool  // a token was sent
	Seen  bool  // the repository was seen, the thing inside it was not
	Cause error // the store's error, for Kept; the context's, for Stopped
}

func (e *Error) Error() string { return fmt.Sprintf("github: kind %d: %s", e.Kind, e.Said) }

// Client calls GitHub's REST API and web site.
type Client struct {
	api, web *url.URL
	token    func(context.Context) (string, error)
	http     *http.Client
	cache    *store.Scope
	prefix   store.Key
	slots    chan struct{}
	now      func() time.Time
	onMoved  func(old, new string)

	mu     sync.Mutex
	limits map[string]Limit
}

// New is a Client for c, refusing a base that is neither https nor plain http to loopback.
func New(c Config) (*Client, error) {
	api, err := base(c.API, "https://api.github.com")
	if err != nil {
		return nil, err
	}
	web, err := base(c.Web, "https://github.com")
	if err != nil {
		return nil, err
	}
	if c.MaxInFlight < 0 {
		return nil, fmt.Errorf("MaxInFlight is %d; it is 0 for %d, or more", c.MaxInFlight, defaultInFlght)
	}
	n := c.MaxInFlight
	if n == 0 {
		n = defaultInFlght
	}
	cl := &Client{api: api, web: web, token: c.Token, cache: c.Cache, prefix: c.CachePrefix, slots: make(chan struct{}, n), now: c.Now, onMoved: c.OnMoved, limits: map[string]Limit{}}
	if cl.token == nil {
		cl.token = func(context.Context) (string, error) { return "", nil }
	}
	if cl.now == nil {
		cl.now = time.Now
	}
	if cl.prefix == "" {
		cl.prefix = "github"
	}
	if _, err := store.ParseKey(string(cl.prefix)); err != nil {
		return nil, err
	}
	h := &http.Client{}
	if c.HTTP != nil {
		copied := *c.HTTP
		h = &copied
	}
	h.CheckRedirect = cl.redirect
	cl.http = h
	return cl, nil
}

func base(s, fallback string) (*url.URL, error) {
	if s == "" {
		s = fallback
	}
	u, err := url.Parse(strings.TrimSuffix(s, "/"))
	if err != nil {
		return nil, fmt.Errorf("%q is no URL: %v", s, err)
	}
	switch {
	case u.Scheme == "https" && u.Host != "":
	case u.Scheme == "http" && loopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("%q is refused: GitHub is reached over https, or plain http to this machine only", s)
	}
	return u, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// allowed refuses any URL but https to a GitHub host, or plain http to the configured loopback API or Web host.
func (c *Client) allowed(u *url.URL) error {
	switch u.Scheme {
	case "https":
		hosts := append(slices.Clone(githubHosts), c.api.Host, c.web.Host)
		if slices.Contains(hosts, u.Host) || slices.Contains(hosts, u.Hostname()) {
			return nil
		}
		return fmt.Errorf("refusing %s: host %s is not GitHub's", u.Redacted(), u.Host)
	case "http":
		if loopback(u.Hostname()) && (u.Host == c.api.Host && c.api.Scheme == "http" || u.Host == c.web.Host && c.web.Scheme == "http") {
			return nil
		}
	}
	return fmt.Errorf("refusing %s: only https is allowed", u.Redacted())
}

// call is what one request carries through its redirects.
type call struct {
	noFollow bool
	movedTo  string // the /repositories/{id} the API redirected to, for a renamed repository
}

type callKey struct{}

func (c *Client) redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("too many redirects")
	}
	if err := c.allowed(req.URL); err != nil {
		return refusedRedirect{err}
	}
	// Go keeps the header for another port of the same host name; the token is for the API host alone.
	if req.URL.Host != c.api.Host || req.URL.Scheme != c.api.Scheme {
		req.Header.Del("Authorization")
	}
	st, _ := req.Context().Value(callKey{}).(*call)
	if st == nil {
		return nil
	}
	if st.noFollow {
		return http.ErrUseLastResponse
	}
	if req.URL.Host == c.api.Host {
		if rest, ok := strings.CutPrefix(req.URL.Path, c.api.Path+"/repositories/"); ok {
			id, _, _ := strings.Cut(rest, "/")
			st.movedTo = "/repositories/" + id
		}
	}
	return nil
}

func (c *Client) take(ctx context.Context) error {
	select {
	case c.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return &Error{Kind: fault.Stopped, Said: ctx.Err().Error(), Cause: ctx.Err()}
	}
}

func (c *Client) give() { <-c.slots }

// Limits is the last rate limit GitHub said for each resource, by name.
func (c *Client) Limits() []Limit {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Limit, 0, len(c.limits))
	for _, l := range c.limits {
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b Limit) int { return strings.Compare(a.Resource, b.Resource) })
	return out
}

// Limit is GitHub's rate limit for one resource.
type Limit struct {
	Resource  string
	Remaining int
	Reset     time.Time
}

func (c *Client) note(h http.Header) {
	rem, err := strconv.Atoi(h.Get("X-RateLimit-Remaining"))
	if err != nil {
		return
	}
	res := h.Get("X-RateLimit-Resource")
	if res == "" {
		res = "core"
	}
	l := Limit{Resource: res, Remaining: rem}
	if unix, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		l.Reset = time.Unix(unix, 0)
	}
	c.mu.Lock()
	c.limits[res] = l
	c.mu.Unlock()
}

// answer is one API answer, read whole.
type answer struct {
	header http.Header
	body   []byte
	moved  string
}

// tokenOf is the token to send, looked up once per call; "" is none. A done ctx stops the call before the TokenSource is asked, and when it ends the asking.
func (c *Client) tokenOf(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", &Error{Kind: fault.Stopped, Said: err.Error(), Cause: err}
	}
	token, err := c.token(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return "", &Error{Kind: fault.Stopped, Said: ctx.Err().Error(), Cause: ctx.Err()}
		}
		return "", &Error{Kind: fault.Unread, Said: err.Error()}
	}
	return token, nil
}

// get is the API's answer to path (with its query) sent with token, from the cache on a 304; keep says whether the answer is kept by its ETag. A failure is an *Error.
func (c *Client) get(ctx context.Context, token, path string, keep bool) (answer, error) {
	keep = keep && c.cache != nil
	var known kept
	var have bool
	if keep {
		var err error
		if known, have, err = c.recall(path); err != nil {
			return answer{}, err
		}
	}
	for attempt := 0; ; attempt++ {
		h := http.Header{}
		h.Set("Accept", "application/vnd.github+json")
		h.Set("X-GitHub-Api-Version", apiVersion)
		if token != "" {
			h.Set("Authorization", "Bearer "+token)
		}
		if have {
			h.Set("If-None-Match", known.ETag)
		}
		st := &call{}
		resp, body, err := c.do(ctx, c.api.String()+path, h, st, apiTimeout)
		if err != nil {
			return answer{}, err
		}
		switch {
		case resp.StatusCode == http.StatusNotModified && have:
			return answer{header: resp.Header, body: known.Body, moved: st.movedTo}, nil
		case resp.StatusCode == http.StatusOK:
			a := answer{header: resp.Header, body: body, moved: st.movedTo}
			if keep && resp.Header.Get("ETag") != "" && json.Valid(body) {
				if err := c.keep(ctx, path, resp.Header.Get("ETag"), body); err != nil {
					return answer{}, err
				}
			}
			return a, nil
		}
		e := c.fault(resp, body, token != "", path)
		if wait, ok := c.retryable(resp, e); ok && attempt == 0 {
			if err := sleep(ctx, wait); err != nil {
				return answer{}, err
			}
			continue
		}
		return answer{}, e
	}
}

// do sends one GET to rawURL in a slot, read whole up to maxBody, within timeout when it is not zero.
func (c *Client) do(ctx context.Context, rawURL string, h http.Header, st *call, timeout time.Duration) (*http.Response, []byte, error) {
	resp, done, err := c.open(ctx, rawURL, h, st, timeout, true)
	if err != nil {
		return nil, nil, err
	}
	defer done()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, nil, c.netErr(ctx, err)
	}
	if len(body) > maxBody {
		return nil, nil, &Error{Kind: fault.Failed, Said: fmt.Sprintf("its answer to %s is larger than 16 MiB", redacted(rawURL))}
	}
	return resp, body, nil
}

// open sends one GET to rawURL, in a slot when slot is set; done closes the body and gives the slot back.
func (c *Client) open(ctx context.Context, rawURL string, h http.Header, st *call, timeout time.Duration, slot bool) (*http.Response, func(), error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, &Error{Kind: fault.Failed, Said: fmt.Sprintf("%q is no URL", rawURL)}
	}
	if err := c.allowed(u); err != nil {
		return nil, nil, &Error{Kind: fault.Failed, Said: err.Error()}
	}
	give := func() {}
	if slot {
		if err := c.take(ctx); err != nil {
			return nil, nil, err
		}
		give = c.give
	}
	callCtx, cancel := ctx, context.CancelFunc(func() {})
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	req, err := http.NewRequestWithContext(context.WithValue(callCtx, callKey{}, st), http.MethodGet, rawURL, nil)
	if err != nil {
		cancel()
		give()
		return nil, nil, &Error{Kind: fault.Failed, Said: err.Error()}
	}
	req.Header = h
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		give()
		return nil, nil, c.netErr(ctx, err)
	}
	c.note(resp.Header)
	return resp, func() { resp.Body.Close(); cancel(); give() }, nil
}

// refusedRedirect is a redirect the host rules refuse: GitHub answered, so it is no network failure.
type refusedRedirect struct{ error }

func (c *Client) netErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return &Error{Kind: fault.Stopped, Said: ctx.Err().Error(), Cause: ctx.Err()}
	}
	var refused refusedRedirect
	if errors.As(err, &refused) {
		return &Error{Kind: fault.Failed, Said: "a redirect was refused: " + refused.Error()}
	}
	return &Error{Kind: fault.Offline, Said: err.Error(), Cause: err}
}

func redacted(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil {
		return u.Redacted()
	}
	return rawURL
}

// fault is GitHub's answer other than 200 or a kept 304, as an Error.
func (c *Client) fault(resp *http.Response, body []byte, token bool, what string) *Error {
	var msg struct {
		Message string `json:"message"`
	}
	json.Unmarshal(body, &msg)
	said := resp.Status
	if msg.Message != "" {
		said += ": " + msg.Message
	}
	h := resp.Header
	secondaryWords := strings.Contains(strings.ToLower(msg.Message), "secondary rate limit") // GitHub says so only in its message
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return &Error{Kind: fault.NotFound, Token: token}
	case resp.StatusCode == http.StatusUnauthorized:
		return &Error{Kind: fault.Token, Said: said, Token: token}
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && (h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != "" || secondaryWords):
		return &Error{Kind: fault.RateLimited, Until: c.lifts(h), Token: token}
	case resp.StatusCode == http.StatusForbidden:
		return &Error{Kind: fault.NotAllowed, Said: said, Need: needs(h.Get("X-Accepted-GitHub-Permissions")), Token: token}
	}
	return &Error{Kind: fault.Failed, Said: what + ": " + said, Token: token}
}

// retryable is how long to wait before asking once more: only for a secondary limit (calls left, yet refused) that asks for secondaryWait or less.
func (c *Client) retryable(resp *http.Response, e *Error) (time.Duration, bool) {
	if e.Kind != fault.RateLimited || resp.Header.Get("X-RateLimit-Remaining") == "0" {
		return 0, false
	}
	s, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || s < 0 || time.Duration(s)*time.Second > secondaryWait {
		return 0, false
	}
	return time.Duration(s) * time.Second, true
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return &Error{Kind: fault.Stopped, Said: ctx.Err().Error(), Cause: ctx.Err()}
	}
}

// lifts is when a rate limit lifts by Retry-After or X-RateLimit-Reset; a minute from now when neither says a later time, so a clock behind GitHub's never asks again at once.
func (c *Client) lifts(h http.Header) time.Time {
	now := c.now()
	if s, err := strconv.Atoi(h.Get("Retry-After")); err == nil && s > 0 {
		return now.Add(time.Duration(s) * time.Second)
	}
	if unix, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(unix, 0).After(now) {
		return time.Unix(unix, 0)
	}
	return now.Add(time.Minute)
}

// needs is X-Accepted-GitHub-Permissions as a list, such as contents=read.
func needs(h string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(h, func(r rune) bool { return r == ',' || r == ';' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// pages calls each with every page of path's list, following Link rel="next" up to max pages; each returns false to stop.
func (c *Client) pages(ctx context.Context, token, path string, max int, keep bool, each func(body []byte) (more bool, err error)) (moved string, err error) {
	for page := 0; page < max && path != ""; page++ {
		a, err := c.get(ctx, token, path, keep)
		if err != nil {
			return moved, err
		}
		if a.moved != "" {
			moved = a.moved
		}
		more, err := each(a.body)
		if err != nil || !more {
			return moved, err
		}
		path, err = c.next(a.header)
		if err != nil {
			return moved, err
		}
	}
	return moved, nil
}

// next is the path of the Link header's rel="next" page, empty when there is none; a next page off the API is refused.
func (c *Client) next(h http.Header) (string, error) {
	for _, link := range strings.Split(h.Get("Link"), ",") {
		target, params, ok := strings.Cut(strings.TrimSpace(link), ";")
		if !ok || !slices.Contains(strings.Fields(strings.ReplaceAll(params, ";", " ")), `rel="next"`) {
			continue
		}
		raw := strings.Trim(strings.TrimSpace(target), "<>")
		path, ok := strings.CutPrefix(raw, c.api.String())
		if !ok || !strings.HasPrefix(path, "/") {
			return "", &Error{Kind: fault.Failed, Said: fmt.Sprintf("its next page %s is not on the API", redacted(raw))}
		}
		return path, nil
	}
	return "", nil
}

// told passes a rename the API redirected repo to on to OnMoved, with the new name GitHub gives for it.
func (c *Client) told(ctx context.Context, token, repo, movedTo string) {
	if movedTo == "" || c.onMoved == nil {
		return
	}
	a, err := c.get(ctx, token, movedTo, true)
	if err != nil {
		return // the read itself worked; only the hint is lost
	}
	var body struct {
		FullName string `json:"full_name"`
	}
	if json.Unmarshal(a.body, &body) == nil && body.FullName != "" && body.FullName != repo {
		c.onMoved(repo, body.FullName)
	}
}

func decode(body []byte, into any, what string) error {
	if err := json.Unmarshal(body, into); err != nil {
		return &Error{Kind: fault.Failed, Said: what + ": its answer is not the JSON expected: " + err.Error()}
	}
	return nil
}
