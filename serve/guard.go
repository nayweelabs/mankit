package serve

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/problem"
)

// Another site the user visits can send requests to a port on this machine; the guard takes only the page's own.
// The token is never in a page: the link serve prints carries it once, and the guard swaps it for a cookie.

// tokenParam is the query key of the link that opens the page; server link prints one.
const tokenParam = "token"

// cookieName is the token's cookie for the server at host, <product>-token-<port>: a browser sends one host's cookies to every port.
func (a App) cookieName(host string) string {
	if _, port, err := net.SplitHostPort(host); err == nil && port != "" {
		return a.ID + "-token-" + port
	}
	return a.ID + "-token"
}

// linkAt is the link that opens the page at base, a scheme and host that baseOf took.
func linkAt(base, token string) string {
	return base + "/?" + tokenParam + "=" + url.QueryEscape(token)
}

// baseOf is raw as the start of a link, http or https and a host with nothing after it, for a server reached at another address than its own, such as behind a proxy.
// A refusal never repeats raw: a pasted link would put its token in the message.
func baseOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || !validPort(u) ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || u.Opaque != "" {
		return "", fmt.Errorf("--base takes http:// or https:// and a host, with an optional port and no path, query or user, such as https://board.example.com")
	}
	return u.Scheme + "://" + u.Host, nil
}

// secureBase reports whether base, as baseOf gave it, may carry a token in a header: https, or http to 127.0.0.1, localhost or ::1 alone.
func secureBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	return ownName(u.Hostname()) || u.Scheme == "https"
}

// ownName reports whether host, with or without a port, is one of this machine's own names: 127.0.0.1, localhost or ::1.
func ownName(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	// Links are narrower than thisMachine: the contract's link url rule allows http only for 127.0.0.1, localhost or [::1].
	switch strings.Trim(host, "[]") {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// validPort reports whether u's host has no port, or one from 1 to 65535; a host ending in a bare colon has none to give.
func validPort(u *url.URL) bool {
	if u.Port() == "" {
		return !strings.HasSuffix(u.Host, ":")
	}
	n, err := strconv.Atoi(u.Port())
	return err == nil && n >= 1 && n <= 65535
}

// YesInOneCall reports whether r carries a program's yes in one call: confirm=yes with its token in Authorization: Bearer, HTTP's --yes (ADR-S04).
// confirm=yes from the page's cookie is no yes. serve's gate takes it so; an app that reads confirm on a route of its own asks this, never the query alone.
func YesInOneCall(r *http.Request) bool {
	return r.URL.Query().Get(ConfirmParam) == ConfirmYes && bearer(r) != ""
}

// bearer is the token of an Authorization: Bearer header, the one way every app's clients send it; empty without one.
func bearer(r *http.Request) string {
	scheme, t, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(t)
}

func (a App) guard(dir string, hosts []string, name string, next http.Handler) http.Handler {
	// A refusal is a page for a person's browser; for a program it is in the contract the reader asked for when the app serves it, so a reader of an older contract can read it (CT-RULE-1), otherwise in the default.
	refuse := func(w http.ResponseWriter, r *http.Request, status int, p *problem.Problem) {
		// Only an API reader asks a contract, as choose reads it; the page gets the default.
		asked := ""
		if strings.HasPrefix(r.URL.Path, "/api/") {
			asked = strings.TrimSpace(r.Header.Get(ContractHeader))
		}
		contract, err := a.Contract(asked)
		if err != nil {
			contract, _ = a.Contract("")
		}
		a.writeRefusal(w, r, status, name, contract, p)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if !allowedHost(r.Host, hosts) {
			refuse(w, r, http.StatusForbidden, problem.Fail(problem.TypeRefused, ReasonHost, fmt.Sprintf("%s answers on this machine's own address only; serve --host <name> names another", a.command())))
			return
		}
		// The MCP door is read by programs, as the API is: its token comes as Authorization: Bearer, which a custom connector sends as a request header.
		page := !strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != mcpPath
		// A token sent in the clear to another machine is never taken, so no such setup ever works; a forged header gains nothing without the token.
		if !thisMachine(r.Host) && !overTLS(r) {
			// Nothing is read of a link's token, but it stays off the address bar as on an accepted page; the page it leads to is the refusal.
			if page && r.URL.Query().Has(tokenParam) {
				writeOnward(w, withoutToken(r.URL))
				return
			}
			refuse(w, r, http.StatusForbidden, problem.Fail(problem.TypeRefused, ReasonPlainHTTP, fmt.Sprintf(
				"%s does not take its token over plain http from another machine; reach it over https, through a tunnel or a hosted address, or at localhost on its own machine. %s", a.command(), renewAdvice(a.command()))))
			return
		}
		// Read on every request, so a renewed token counts at once; a file that cannot be trusted lets nobody in.
		token, err := a.readToken(dir)
		if err != nil {
			refuse(w, r, http.StatusInternalServerError, problem.Fail(problem.TypeFailed, ReasonConfigUnreadable, err.Error()))
			return
		}
		valid := func(t string) bool { return subtle.ConstantTimeCompare([]byte(t), []byte(token)) == 1 }
		cookie := a.cookieName(r.Host)
		if page {
			if r.URL.Query().Has(tokenParam) {
				if !valid(r.URL.Query().Get(tokenParam)) {
					a.writeLinkPage(w)
					return
				}
				http.SetCookie(w, &http.Cookie{Name: cookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: overTLS(r)})
				writeOnward(w, withoutToken(r.URL))
				return
			}
			if c, err := r.Cookie(cookie); err != nil || !valid(c.Value) {
				a.writeLinkPage(w)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host && o != "https://"+r.Host {
			refuse(w, r, http.StatusForbidden, problem.Fail(problem.TypeRefused, ReasonOrigin, fmt.Sprintf("%s takes an API request only from its own page", a.command())))
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			refuse(w, r, http.StatusForbidden, problem.Fail(problem.TypeRefused, ReasonOrigin, fmt.Sprintf("%s takes an API request only from its own page", a.command())))
			return
		}
		t := bearer(r)
		// The MCP door takes the header only: a script on the page has the cookie, and /mcp reaches more than the API (ADR-S24).
		if c, err := r.Cookie(cookie); t == "" && err == nil && r.URL.Path != mcpPath {
			t = c.Value
		}
		if !valid(t) {
			refuse(w, r, http.StatusUnauthorized, problem.Fail(problem.TypeRefused, ReasonToken, fmt.Sprintf(
				"%s takes an API request only with its token, as Authorization: Bearer <token> or in the cookie the page's link left; `%s server link` prints the link",
				a.command(), a.command())))
			return
		}
		if r.ContentLength != 0 && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
				refuse(w, r, http.StatusUnsupportedMediaType, problem.Fail(problem.TypeRefused, ReasonNotJSON, fmt.Sprintf("%s takes a request body as JSON only (Content-Type: application/json)", a.command())))
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		// Taken only here, past the token: a change made for this request is the actor it names, and a request without the token names nobody.
		if who, ok := actor.Header(r.Header.Get(actor.HeaderName)); ok {
			r = r.WithContext(actor.With(r.Context(), who))
		}
		next.ServeHTTP(w, r)
	})
}

// maxBody is the most a request body may hold.
const maxBody = 1 << 20

// overTLS reports whether the browser reached the server over HTTPS, itself or through a proxy, so the cookie is sent over HTTPS only.
func overTLS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// writeOnward sends the browser on to path from this page, not by a redirect: a Strict cookie set on a redirect that began on another site is not sent.
// location.replace also drops the link, with its token, from the history; the refresh is for a browser without scripts.
func writeOnward(w http.ResponseWriter, path string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	p := html.EscapeString(path)
	js, _ := json.Marshal(path)
	_, _ = fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><script>location.replace(%s)</script><meta http-equiv="refresh" content="0;url=%s"><a href="%s">Open</a>`+"\n", js, p, p)
}

// writeLinkPage tells a browser without a valid cookie, after a renew too, where its link is, and holds no secret.
func (a App) writeLinkPage(w http.ResponseWriter) {
	writePage(w, http.StatusUnauthorized, a.command(), a.command(), "", *problem.Fail(problem.TypeRefused, ReasonToken, "this page needs the server's token, which only its link carries"))
}

// withoutToken is u on this server, as a path, with the token taken out of its query.
func withoutToken(u *url.URL) string {
	path := u.EscapedPath()
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.HasPrefix(path, "/\\") {
		path = "/"
	}
	q := u.Query()
	q.Del(tokenParam)
	if len(q) == 0 {
		return path
	}
	return path + "?" + q.Encode()
}

// cleanHost is a request's Host without its port, its brackets and its trailing dot.
func cleanHost(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return strings.TrimSuffix(strings.Trim(host, "[]"), ".")
}

// thisMachine reports whether a request's Host, with or without a port, is this machine: localhost in any case, with or without a trailing dot, or any loopback address.
func thisMachine(hostport string) bool {
	host := cleanHost(hostport)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// allowedHost reports whether a request's Host is this machine, or a name the server was told to answer to (DNS rebinding).
func allowedHost(hostport string, hosts []string) bool {
	if thisMachine(hostport) {
		return true
	}
	host := cleanHost(hostport)
	for _, h := range hosts {
		if strings.EqualFold(host, h) {
			return true
		}
	}
	return false
}
