package githubtest

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/github/internal/fault"
)

// Server emulates GitHub over HTTP for the GitHub a Fake holds: the API on one host and the web site, with its release downloads, on another, so a token leaving the API host shows.
// It answers ETags with 304, pages lists with Link headers, sends rate-limit headers, and redirects renamed repositories as GitHub does.
type Server struct {
	fake     *Fake
	api, web *httptest.Server

	mu       sync.Mutex
	requests []Request
}

// Request is one request the Server was sent.
type Request struct {
	Host          string // "api" or "web"
	Method        string
	Path          string // with its query
	IfNoneMatch   string // the ETag it was sent with, when it was
	Authorization string
	Status        int
}

// NewServer serves f until t ends.
func NewServer(t testing.TB, f *Fake) *Server {
	s := &Server{fake: f}
	s.api = httptest.NewServer(s.record("api", s.serveAPI))
	s.web = httptest.NewServer(s.record("web", s.serveWeb))
	t.Cleanup(func() { s.api.Close(); s.web.Close() })
	return s
}

// API is the base URL of the emulated API, for Config.API.
func (s *Server) API() string { return s.api.URL }

// Web is the base URL of the emulated web site, for Config.Web.
func (s *Server) Web() string { return s.web.URL }

// Requests is every request the Server was sent, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.ResponseWriter.(http.Hijacker).Hijack()
}

func (s *Server) record(host string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h(sw, r)
		s.mu.Lock()
		s.requests = append(s.requests, Request{Host: host, Method: r.Method, Path: r.URL.RequestURI(), IfNoneMatch: r.Header.Get("If-None-Match"), Authorization: r.Header.Get("Authorization"), Status: sw.status})
		s.mu.Unlock()
	}
}

// hangUp drops the connection, as an unreachable GitHub would.
func hangUp(w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		conn.Close()
	}
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	f := s.fake
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if strings.HasPrefix(r.URL.Path, "/search/") {
		s.search(w, r, token)
		return
	}
	f.mu.Lock()
	o := f.gate(token)
	remaining := f.remaining
	f.mu.Unlock()
	if o.kind == fault.Offline {
		hangUp(w)
		return
	}
	w.Header().Set("X-RateLimit-Resource", "core")
	w.Header().Set("X-RateLimit-Limit", "5000")
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	reset := limitReset
	if !o.until.IsZero() {
		reset = o.until
	}
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	if o.failed() {
		s.refuse(w, o)
		return
	}
	path := r.URL.EscapedPath() // routed as sent, so a name holding an escaped slash stays one step
	if path == "/user" {
		s.user(w, token)
		return
	}
	if org, rest, ok := strings.Cut(strings.TrimPrefix(path, "/orgs/"), "/"); ok && strings.HasPrefix(path, "/orgs/") {
		s.org(w, r, org, "/"+rest, token)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	name, rest, ok := s.repoOf(path)
	if !ok {
		s.refuse(w, outcome{kind: fault.NotFound})
		return
	}
	if to, moved := f.moved[name]; moved && strings.HasPrefix(path, "/repos/") {
		w.Header().Set("Location", fmt.Sprintf("%s/repositories/%d%s", s.api.URL, f.repos[to].id, strings.TrimPrefix(r.URL.RequestURI(), "/repos/"+string(name))))
		status := http.StatusMovedPermanently
		if r.Method != http.MethodGet { // GitHub keeps a write's method on its way to the new name
			status = http.StatusTemporaryRedirect
		}
		w.WriteHeader(status)
		return
	}
	rp := f.repos[name]
	if o := f.access(name, rp, token); o.failed() {
		s.refuse(w, o)
		return
	}
	if r.Method != http.MethodGet {
		s.write(w, r, rp, rest, token)
		return
	}
	switch {
	case rest == "":
		s.json(w, r, map[string]any{"full_name": rp.info.Name, "default_branch": rp.info.DefaultBranch, "private": rp.info.Private, "archived": rp.info.Archived})
	case rest == "/releases":
		var all []any
		for i := len(rp.releases) - 1; i >= 0; i-- { // every release, newest first: the cap is the client's to keep
			all = append(all, s.release(rp, rp.releases[i]))
		}
		s.page(w, r, all)
	case rest == "/releases/latest":
		if rel := rp.latest(); rel != nil {
			s.json(w, r, s.release(rp, rel))
			return
		}
		s.refuse(w, outcome{kind: fault.NotFound})
	case strings.HasPrefix(rest, "/releases/tags/"):
		if rel := rp.byTag(unescape(strings.TrimPrefix(rest, "/releases/tags/"))); rel != nil {
			s.json(w, r, s.release(rp, rel))
			return
		}
		s.refuse(w, outcome{kind: fault.NotFound})
	case strings.HasPrefix(rest, "/releases/assets/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(rest, "/releases/assets/"))
		for _, rel := range rp.releases {
			for _, a := range rel.assets {
				if a.id == id && r.Header.Get("Accept") == "application/octet-stream" {
					http.Redirect(w, r, fmt.Sprintf("%s/_assets/%d", s.web.URL, id), http.StatusFound)
					return
				}
			}
		}
		s.refuse(w, outcome{kind: fault.NotFound})
	case rest == "/tags":
		var all []any
		for _, t := range rp.tags {
			all = append(all, map[string]any{"name": t.Name, "commit": map[string]any{"sha": t.SHA}})
		}
		s.page(w, r, all)
	default:
		s.read(w, r, rp, rest)
	}
}

// repoOf is the repository a path names, by /repos/owner/name or /repositories/id, and the rest of the path.
func (s *Server) repoOf(path string) (github.Repo, string, bool) {
	if after, ok := strings.CutPrefix(path, "/repos/"); ok {
		parts := strings.SplitN(after, "/", 3)
		if len(parts) < 2 {
			return "", "", false
		}
		rest := ""
		if len(parts) == 3 {
			rest = "/" + parts[2]
		}
		return github.Repo(parts[0] + "/" + parts[1]), rest, true
	}
	if after, ok := strings.CutPrefix(path, "/repositories/"); ok {
		id, rest, _ := strings.Cut(after, "/")
		if rest != "" {
			rest = "/" + rest
		}
		for name, rp := range s.fake.repos {
			if strconv.Itoa(rp.id) == id {
				return name, rest, true
			}
		}
	}
	return "", "", false
}

func (s *Server) user(w http.ResponseWriter, token string) {
	f := s.fake
	f.mu.Lock()
	a, o := f.account(token)
	f.mu.Unlock()
	if o.failed() {
		s.refuse(w, o)
		return
	}
	if !a.FineGrained {
		w.Header().Set("X-OAuth-Scopes", strings.Join(a.Scopes, ", "))
	}
	if !a.Expires.IsZero() {
		w.Header().Set("GitHub-Authentication-Token-Expiration", a.Expires.UTC().Format("2006-01-02 15:04:05 MST"))
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"login": a.Login})
}

func (s *Server) release(rp *repo, rel *release) map[string]any {
	assets := []any{}
	for _, a := range rel.assets {
		assets = append(assets, map[string]any{
			"name": a.name,
			"size": len(a.body),
			"url":  fmt.Sprintf("%s/repos/%s/releases/assets/%d", s.api.URL, rp.info.Name, a.id),
		})
	}
	return map[string]any{
		"tag_name":     rel.rel.Tag,
		"html_url":     htmlURL(rp.info.Name, rel.rel.Tag),
		"published_at": rel.published.Format(time.RFC3339),
		"prerelease":   rel.rel.Prerelease,
		"draft":        rel.rel.Draft,
		"assets":       assets,
	}
}

// refuse answers o as GitHub's status and message.
func (s *Server) refuse(w http.ResponseWriter, o outcome) {
	status, msg := http.StatusNotFound, "Not Found"
	switch o.kind {
	case fault.Token:
		status, msg = http.StatusUnauthorized, "Bad credentials"
	case fault.RateLimited:
		status, msg = http.StatusForbidden, "API rate limit exceeded"
		if o.one { // as GitHub's secondary limit: calls are left, Retry-After says when to ask again
			w.Header().Set("Retry-After", strconv.Itoa(int((time.Until(o.until)+time.Second-1)/time.Second)))
			break
		}
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(o.until.Unix(), 10))
	case fault.NotAllowed:
		status, msg = http.StatusForbidden, "Resource not accessible by personal access token"
		w.Header().Set("X-Accepted-GitHub-Permissions", strings.Join(o.need, ", "))
	case fault.Failed:
		status, msg = http.StatusInternalServerError, "Server Error"
	case fault.Duplicate:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		json.NewEncoder(w).Encode(map[string]any{"message": "Validation Failed", "errors": []any{map[string]string{"resource": "Label", "code": "already_exists", "field": "name"}}})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

// json answers v with its ETag, or 304 when the request already holds it.
func (s *Server) json(w http.ResponseWriter, r *http.Request, v any) {
	body, _ := json.Marshal(v)
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(body)
}

// page answers one page of all by per_page and page, with a Link to the next.
func (s *Server) page(w http.ResponseWriter, r *http.Request, all []any) {
	s.json(w, r, s.pageOf(w, r, all))
}

// pageIn answers one page of all as GitHub's wrapped lists do: under key, beside total_count.
func (s *Server) pageIn(w http.ResponseWriter, r *http.Request, key string, all []any) {
	s.json(w, r, map[string]any{"total_count": len(all), key: s.pageOf(w, r, all)})
}

// pageOf is one page of all by per_page and page, the Link to the next set on w.
func (s *Server) pageOf(w http.ResponseWriter, r *http.Request, all []any) []any {
	q := r.URL.Query()
	per, _ := strconv.Atoi(q.Get("per_page"))
	if per <= 0 || per > 100 {
		per = 30
	}
	n, _ := strconv.Atoi(q.Get("page"))
	if n < 1 {
		n = 1
	}
	from, to := min((n-1)*per, len(all)), min(n*per, len(all))
	if to < len(all) {
		q.Set("page", strconv.Itoa(n+1))
		next := url.URL{Path: r.URL.Path, RawQuery: q.Encode()}
		w.Header().Set("Link", fmt.Sprintf(`<%s%s>; rel="next"`, s.api.URL, next.RequestURI()))
	}
	return append([]any{}, all[from:to]...)
}

func (s *Server) serveWeb(w http.ResponseWriter, r *http.Request) {
	f := s.fake
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.offline {
		hangUp(w)
		return
	}
	if id, ok := strings.CutPrefix(r.URL.Path, "/_assets/"); ok {
		for _, rp := range f.repos {
			for _, rel := range rp.releases {
				for _, a := range rel.assets {
					if strconv.Itoa(a.id) == id {
						w.Write(a.body)
						return
					}
				}
			}
		}
		http.NotFound(w, r)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 3)
	if len(parts) < 3 {
		http.NotFound(w, r)
		return
	}
	name, rest := github.Repo(parts[0]+"/"+parts[1]), parts[2]
	if to, moved := f.moved[name]; moved {
		http.Redirect(w, r, "/"+string(to)+"/"+rest, http.StatusMovedPermanently)
		return
	}
	rp, ok := f.repos[name]
	if !ok || rp.info.Private {
		http.NotFound(w, r)
		return
	}
	switch {
	case rest == "releases/latest":
		if rel := rp.latest(); rel != nil {
			http.Redirect(w, r, "/"+string(name)+"/releases/tag/"+url.PathEscape(rel.rel.Tag), http.StatusFound)
			return
		}
		http.Redirect(w, r, "/"+string(name)+"/releases", http.StatusFound)
	case strings.HasPrefix(rest, "releases/download/"):
		tag, file, _ := strings.Cut(strings.TrimPrefix(rest, "releases/download/"), "/")
		if rel := rp.byTag(tag); rel != nil {
			if a, ok := rel.asset(file); ok {
				http.Redirect(w, r, fmt.Sprintf("/_assets/%d", a.id), http.StatusFound)
				return
			}
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}
