package serve_test

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// The HTTP door of every app: App.Handler and what it answers.

// Success

func TestServeAnswersARouteInTheEnvelope(t *testing.T) {
	w := call(t, handler(t, nil), "GET", "/api/greeting", "", nil)
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status %d, type %q", w.Code, w.Header().Get("Content-Type"))
	}
	e := envelope(t, w.Body.Bytes())
	want := serve.Source{Name: "shop", App: "designer", Version: "5.0.0", Contract: "v1"}
	if e.APIVersion != apiVersion || e.Kind != "Greeting" || e.Source != want || len(e.Errors) != 0 {
		t.Fatalf("got %+v", e)
	}
}

func TestServeAnswersItsVersion(t *testing.T) {
	w := call(t, handler(t, nil), "GET", "/api/version", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if err := contracts.Validate("version/v1/version.schema.json", w.Body.Bytes()); err != nil {
		t.Fatalf("not the version answer: %v\n%s", err, w.Body)
	}
	two := app
	// Moved to envelope/v2 at v2, the version answer still stays on envelope/v1 (version/v1).
	two.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate"}, {Version: "v2", Org: "naywee", Envelope: "v2"}}
	h, err := serveHandler(t, two, site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Never refused: the asked contract when served, otherwise the newest (ADR-S03).
	for asked, want := range map[string]string{"": "v2", "v1": "v1", "v9": "v2"} {
		body := call(t, h, "GET", "/api/version", "", map[string]string{serve.ContractHeader: asked}).Body.Bytes()
		if err := contracts.Validate("version/v1/version.schema.json", body); err != nil {
			t.Fatalf("asked %q: not the version answer: %v\n%s", asked, err, body)
		}
		var e struct {
			Ran  serve.Source      `json:"ran"`
			Data serve.VersionData `json:"data"`
		}
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatal(err)
		}
		if e.Ran.Contract != want || strings.Join(e.Data.SupportedContracts, ",") != "v1,v2" {
			t.Fatalf("asked %q: ran %+v, data %+v; want contract %s of v1,v2", asked, e.Ran, e.Data, want)
		}
	}
}

func TestServeOpensThePageFromItsLinkWithAStrictCookie(t *testing.T) {
	h := handler(t, nil)
	req := httptest.NewRequest("GET", "http://127.0.0.1:7480/board?x=1&token="+token, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	cookies := w.Result().Cookies()
	if w.Code != http.StatusOK || len(cookies) != 1 {
		t.Fatalf("status %d, cookies %v", w.Code, cookies)
	}
	c := cookies[0]
	if c.Name != "designer-token-7480" || c.Value != token || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %+v", c)
	}
	if !strings.Contains(w.Body.String(), `url=/board?x=1"`) || strings.Contains(w.Body.String(), token) {
		t.Fatalf("the page goes on to %q", w.Body)
	}

	req = httptest.NewRequest("GET", "http://127.0.0.1:7480/board", nil)
	req.AddCookie(c)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.String() != "the page" {
		t.Fatalf("with the cookie: %d %q", w.Code, w.Body)
	}
}

func TestServeTakesTheCookieForAnAPIRequest(t *testing.T) {
	req := httptest.NewRequest("GET", "http://localhost:7480/api/greeting", nil)
	req.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: token})
	w := httptest.NewRecorder()
	handler(t, nil).ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

func TestServeTakesTheTokenAsABearerHeader(t *testing.T) {
	h := handler(t, nil)
	for _, value := range []string{"Bearer " + token, "bearer " + token} {
		if w := call(t, h, "GET", "/api/greeting", "", map[string]string{"Authorization": value}); w.Code != http.StatusOK {
			t.Fatalf("%q: status %d: %s", value, w.Code, w.Body)
		}
	}
}

func TestServeTakesARenewedTokenWithoutARestart(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	h, err := app.Handler(site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()
	cookie := "designer-token-" + strconv.Itoa(srv.Listener.Addr().(*net.TCPAddr).Port)
	get := func(bearer, cookieValue string) int {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+"/api/greeting", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookieValue != "" {
			req.AddCookie(&http.Cookie{Name: cookie, Value: cookieValue})
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if got := get(token, ""); got != http.StatusOK {
		t.Fatalf("before the renew: status %d", got)
	}
	link, err := url.Parse(answer(t, linkSchema, "server", "token", "renew", "--yes").Data.(map[string]any)["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	renewed := link.Query().Get("token")
	if renewed == "" || renewed == token {
		t.Fatalf("renewed to %q", renewed)
	}
	if got := get(token, ""); got != http.StatusUnauthorized {
		t.Fatalf("the old token: status %d, want %d", got, http.StatusUnauthorized)
	}
	if got := get("", token); got != http.StatusUnauthorized {
		t.Fatalf("the old cookie: status %d, want %d", got, http.StatusUnauthorized)
	}
	if got := get(renewed, ""); got != http.StatusOK {
		t.Fatalf("the new token: status %d", got)
	}
	if got := get("", renewed); got != http.StatusOK {
		t.Fatalf("the new cookie: status %d", got)
	}
	resp, err := srv.Client().Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(page), "e-designer server link") {
		t.Fatalf("the page with no cookie: %d %s", resp.StatusCode, page)
	}
}

func TestServeRefusesEveryEarlierTokenAfterRenewsBackToBack(t *testing.T) {
	h := handler(t, nil)
	first := tokenOf(t, answer(t, linkSchema, "server", "token", "renew", "--yes"))
	second := tokenOf(t, answer(t, linkSchema, "server", "token", "renew", "--yes"))
	for _, old := range []string{token, first} {
		refusal(t, call(t, h, "GET", "/api/greeting", "", map[string]string{"Authorization": "Bearer " + old}), http.StatusUnauthorized, problem.TypeRefused, serve.ReasonToken)
	}
	if w := call(t, h, "GET", "/api/greeting", "", map[string]string{"Authorization": "Bearer " + second}); w.Code != http.StatusOK {
		t.Fatalf("the last token: status %d", w.Code)
	}
}

func TestServeTakesATokenWrittenInPlaceOfTheSameSize(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	h, err := app.Handler(site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, "GET", "/api/greeting", "", nil); w.Code != http.StatusOK {
		t.Fatalf("before: status %d", w.Code)
	}
	// The same file, the same size and, on a coarse clock, the same mtime: only reading it shows the change.
	path := filepath.Join(dir, "token")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("t0ken!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	refusal(t, call(t, h, "GET", "/api/greeting", "", nil), http.StatusUnauthorized, problem.TypeRefused, serve.ReasonToken)
	if w := call(t, h, "GET", "/api/greeting", "", map[string]string{"Authorization": "Bearer t0ken!"}); w.Code != http.StatusOK {
		t.Fatalf("the new token: status %d", w.Code)
	}
}

func TestServeLetsNobodyInWhileTheTokenFolderIsOpenToOthers(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	h, err := app.Handler(site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e := refusal(t, call(t, h, "GET", "/api/greeting", "", nil), http.StatusInternalServerError, problem.TypeFailed, serve.ReasonConfigUnreadable)
	if !strings.Contains(e.Detail, dir) {
		t.Fatalf("the refusal does not name %s: %s", dir, e.Detail)
	}
}

// A token is taken at this machine's own name, or over https at a name serve --host gives; over plain http at that name it is refused before any compare, at every door.
func TestServeTakesATokenFromAnotherMachineOverHTTPSOnly(t *testing.T) {
	sends := map[string]func(*http.Request){
		"page link":   func(r *http.Request) { r.URL.RawQuery = "token=" + token },
		"page cookie": func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: token}) },
		"api bearer":  func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) },
		"api cookie":  func(r *http.Request) { r.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: token}) },
		"mcp bearer":  func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) },
	}
	paths := map[string]string{"page link": "/", "page cookie": "/", "api bearer": "/api/greeting", "api cookie": "/api/greeting", "mcp bearer": "/mcp"}
	ways := []struct {
		name  string
		host  string
		https func(*http.Request)
		taken bool
	}{
		{"own host over http", "127.0.0.1:7480", func(*http.Request) {}, true},
		{"loopback 127.0.0.2 over http", "127.0.0.2:7480", func(*http.Request) {}, true},
		{"localhost with a dot over http", "localhost.:7480", func(*http.Request) {}, true},
		{"LOCALHOST over http", "LOCALHOST:7480", func(*http.Request) {}, true},
		{"bracketed ::1 with port over http", "[::1]:7480", func(*http.Request) {}, true},
		{"--host name over plain http", "tunnel.example:7480", func(*http.Request) {}, false},
		{"--host name behind https", "tunnel.example:7480", func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, true},
		{"--host name over tls", "tunnel.example:7480", func(r *http.Request) { r.TLS = &tls.ConnectionState{} }, true},
	}
	h := handler(t, nil)
	for door, send := range sends {
		for _, way := range ways {
			t.Run(door+"/"+way.name, func(t *testing.T) {
				req := httptest.NewRequest("GET", "http://"+way.host+paths[door], nil)
				send(req)
				way.https(req)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				refused := w.Code == http.StatusForbidden && strings.Contains(w.Body.String(), "plain http")
				if door == "page link" && !way.taken {
					// The link's token is taken off the address bar; the page it leads to is the refusal.
					refused = w.Code == http.StatusOK && strings.Contains(w.Body.String(), `location.replace("/")`)
				}
				if refused == way.taken || w.Code == http.StatusUnauthorized {
					t.Fatalf("status %d, taken %v: %s", w.Code, way.taken, w.Body)
				}
				if !way.taken && strings.Contains(w.Body.String(), token) {
					t.Fatalf("the refusal holds the token: %s", w.Body)
				}
				if !way.taken && door != "page link" && door != "page cookie" && !strings.Contains(w.Body.String(), `"`+serve.ReasonPlainHTTP+`"`) {
					t.Fatalf("the refusal does not give its reason: %s", w.Body)
				}
			})
		}
	}
}

// many is one server for many projects: each answer about a project names it, every other answer names the server.
func many(t *testing.T) http.Handler {
	t.Helper()
	s := site(nil)
	greet := func(w http.ResponseWriter, r *http.Request) {
		serve.WriteNamed(w, r, r.PathValue("project"), http.StatusOK, "Greeting", greeting{Text: "hello from " + r.PathValue("project")})
	}
	s.Routes = append(s.Routes,
		serve.Route{Pattern: "GET /api/projects/{project}/greeting", Handler: greet},
		serve.Route{Pattern: "POST /api/projects/{project}/greeting", Action: ask.Action{Type: ask.Edit}, Handler: greet},
		serve.Route{Pattern: "DELETE /api/projects/{project}/greeting", Action: ask.Action{Type: ask.Delete}, Handler: func(w http.ResponseWriter, r *http.Request) {
			serve.WriteErrorNamed(w, r, r.PathValue("project"), http.StatusConflict, errors.New("the greeting is in use"))
		}},
		serve.Route{Pattern: "GET /api/projects/{project}/nameless", Handler: func(w http.ResponseWriter, r *http.Request) {
			serve.WriteNamed(w, r, "", http.StatusOK, "Greeting", greeting{Text: "hello"})
		}},
		serve.Route{Pattern: "PUT /api/projects/{project}/nameless", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {
			serve.WriteErrorNamed(w, r, "", http.StatusConflict, errors.New("the greeting is in use"))
		}},
	)
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestOneServerNamesEachProjectInItsAnswers(t *testing.T) {
	h := many(t)
	for _, c := range []struct{ method, target, project string }{
		{"GET", "/api/projects/alpha/greeting", "alpha"},
		{"GET", "/api/projects/beta/greeting", "beta"},
		{"POST", "/api/projects/beta/greeting?confirm=yes", "beta"},
	} {
		w := call(t, h, c.method, c.target, "", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: status %d: %s", c.method, c.target, w.Code, w.Body)
		}
		want := serve.Source{Name: c.project, App: "designer", Version: "5.0.0", Contract: "v1"}
		if e := envelope(t, w.Body.Bytes()); e.Source != want {
			t.Fatalf("%s %s ran %+v, want %+v", c.method, c.target, e.Source, want)
		}
	}
}

func TestOneServerNamesTheProjectInAnError(t *testing.T) {
	w := call(t, many(t), "DELETE", "/api/projects/alpha/greeting?confirm=yes", "", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if e := envelope(t, w.Body.Bytes()); e.Source.Name != "alpha" {
		t.Fatalf("ran %+v, want the project alpha", e.Source)
	}
}

func TestOneServerNamesItselfWhereNoProjectIsNamed(t *testing.T) {
	h := many(t)
	for _, c := range []struct {
		method, target string
		header         map[string]string
		status         int
	}{
		{"GET", "/api/greeting", nil, http.StatusOK},
		{"GET", "/api/version", nil, http.StatusOK},
		{"GET", "/api/projects/alpha/nameless", nil, http.StatusOK},
		{"PUT", "/api/projects/alpha/nameless?confirm=yes", nil, http.StatusConflict},
		{"GET", "/api/projects/alpha/nothing", nil, http.StatusNotFound},
		{"GET", "/api/projects/alpha/greeting", map[string]string{serve.ContractHeader: "v9"}, http.StatusNotAcceptable},
		{"GET", "/api/projects/alpha/greeting", map[string]string{"Authorization": ""}, http.StatusUnauthorized},
		// serve's gate refuses a change before the handler can name its project.
		{"DELETE", "/api/projects/alpha/greeting", nil, http.StatusPreconditionRequired},
	} {
		w := call(t, h, c.method, c.target, "", c.header)
		if w.Code != c.status {
			t.Fatalf("%s %s %v: status %d, want %d: %s", c.method, c.target, c.header, w.Code, c.status, w.Body)
		}
		if e := envelope(t, w.Body.Bytes()); e.Source.Name != "shop" {
			t.Fatalf("%s %s %v ran %+v, want the server's name shop", c.method, c.target, c.header, e.Source)
		}
	}
}

// Contract

func TestServeAnswersTheContractAskedFor(t *testing.T) {
	w := call(t, handler(t, nil), "GET", "/api/greeting", "", map[string]string{serve.ContractHeader: "v1"})
	if e := envelope(t, w.Body.Bytes()); w.Code != http.StatusOK || e.Source.Contract != "v1" {
		t.Fatalf("status %d, ran %+v", w.Code, e.Source)
	}
}

func TestServeRefusesAContractItDoesNotAnswer(t *testing.T) {
	w := call(t, handler(t, nil), "GET", "/api/greeting", "", map[string]string{serve.ContractHeader: "v9"})
	refusal(t, w, http.StatusNotAcceptable, problem.TypeUnsupportedContract, "")
	// error/v1 still lists the contracts for a contract on envelope/v1.
	var raw struct {
		Errors []struct {
			Supported []string `json:"supported"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil || len(raw.Errors) != 1 || strings.Join(raw.Errors[0].Supported, ",") != "v1" {
		t.Fatalf("supported %+v, want v1: %v", raw, err)
	}
}

func TestAppChoosesItsNewestContractByDefault(t *testing.T) {
	two := app
	two.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate"}, {Version: "v2", Org: "elderlygate"}}
	if c, err := two.Contract(""); err != nil || c != "v2" {
		t.Fatalf("got %q, %v", c, err)
	}
	_, err := two.Contract("v3")
	var e *problem.Problem
	if !errors.As(err, &e) || e.Type != problem.TypeUnsupportedContract || !strings.Contains(e.Detail, "v1, v2") {
		t.Fatalf("got %v", err)
	}
}

// Errors and codes

func TestServeRefusesAnotherHost(t *testing.T) {
	req := httptest.NewRequest("GET", "http://evil.example/api/version", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	handler(t, nil).ServeHTTP(w, req)
	refusal(t, w, http.StatusForbidden, problem.TypeRefused, serve.ReasonHost)
}

func TestServeRefusesAnotherOrigin(t *testing.T) {
	for name, header := range map[string]map[string]string{
		"origin":         {"Origin": "http://evil.example"},
		"sec-fetch-site": {"Sec-Fetch-Site": "cross-site"},
	} {
		t.Run(name, func(t *testing.T) {
			refusal(t, call(t, handler(t, nil), "GET", "/api/version", "", header), http.StatusForbidden, problem.TypeRefused, serve.ReasonOrigin)
		})
	}
}

func TestServeTakesItsOwnOrigin(t *testing.T) {
	w := call(t, handler(t, nil), "GET", "/api/version", "", map[string]string{"Origin": "http://127.0.0.1:7480", "Sec-Fetch-Site": "same-origin"})
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

func TestServeRefusesARequestWithoutTheToken(t *testing.T) {
	for name, value := range map[string]string{"none": "", "wrong": "guess"} {
		t.Run(name, func(t *testing.T) {
			e := refusal(t, call(t, handler(t, nil), "GET", "/api/version", "", map[string]string{"Authorization": "Bearer " + value}), http.StatusUnauthorized, problem.TypeRefused, serve.ReasonToken)
			if strings.Contains(e.Detail, token) {
				t.Fatal("the refusal tells the token")
			}
		})
	}
}

func TestServeWeighsTheBearerHeaderBeforeTheCookie(t *testing.T) {
	for name, c := range map[string]struct {
		bearer string
		want   int
	}{
		"an empty Bearer falls back to the cookie": {"Bearer ", http.StatusOK},
		"a wrong Bearer is refused":                {"Bearer guess", http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://localhost:7480/api/greeting", nil)
			req.Header.Set("Authorization", c.bearer)
			req.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: token})
			w := httptest.NewRecorder()
			handler(t, nil).ServeHTTP(w, req)
			if w.Code != c.want {
				t.Fatalf("status %d, want %d: %s", w.Code, c.want, w.Body)
			}
		})
	}
}

func TestServeRefusesTheTokenInAnyOtherHeader(t *testing.T) {
	for name, header := range map[string]map[string]string{
		"the product's own header": {"Authorization": "", "X-Designer-Token": token},
		"another scheme":           {"Authorization": "Basic " + token},
		"no scheme":                {"Authorization": token},
	} {
		t.Run(name, func(t *testing.T) {
			refusal(t, call(t, handler(t, nil), "GET", "/api/greeting", "", header), http.StatusUnauthorized, problem.TypeRefused, serve.ReasonToken)
		})
	}
}

func TestServeLetsNobodyInWhileTheTokenFileCannotBeTrusted(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, path string){
		"open to others": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"empty": func(t *testing.T, path string) {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"gone": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := machine(t)
			writeToken(t, dir, token)
			h, err := app.Handler(site(nil), nil)
			if err != nil {
				t.Fatal(err)
			}
			// The handler has read the token once, so what it holds from before must not let anyone in either.
			if w := call(t, h, "GET", "/api/greeting", "", nil); w.Code != http.StatusOK {
				t.Fatalf("before: status %d", w.Code)
			}
			path := filepath.Join(dir, "token")
			spoil(t, path)
			for _, header := range []map[string]string{nil, {"Authorization": ""}} {
				e := refusal(t, call(t, h, "GET", "/api/greeting", "", header), http.StatusInternalServerError, problem.TypeFailed, serve.ReasonConfigUnreadable)
				if strings.Contains(e.Detail, token) {
					t.Fatal("the refusal tells the token")
				}
			}
			req := httptest.NewRequest("GET", "http://127.0.0.1:7480/", nil)
			req.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: token})
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), token) {
				t.Fatalf("the page: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestHandlerRefusesToStartOnATokenFileOthersCanRead(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	path := filepath.Join(dir, "token")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Handler(site(nil), nil); err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("got %v, want a refusal naming %s", err, path)
	}
}

func TestServeShowsThePageWithoutTheCookieOnlyWhereItsLinkIs(t *testing.T) {
	for _, target := range []string{"/", "/?token=guess"} {
		w := httptest.NewRecorder()
		handler(t, nil).ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:7480"+target, nil))
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "e-designer server link") || len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s: %d %q", target, w.Code, w.Body)
		}
	}
}

func TestServeRefusesABodyThatIsNotJSON(t *testing.T) {
	w := call(t, handler(t, nil), "POST", "/api/greeting?confirm=yes", "text=hi", map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	refusal(t, w, http.StatusUnsupportedMediaType, problem.TypeRefused, serve.ReasonNotJSON)
}

func TestServeRefusesAChunkedBodyThatIsNotJSON(t *testing.T) {
	req := httptest.NewRequest("POST", "http://127.0.0.1:7480/api/greeting?confirm=yes", strings.NewReader("text=hi"))
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	handler(t, nil).ServeHTTP(w, req)
	refusal(t, w, http.StatusUnsupportedMediaType, problem.TypeRefused, serve.ReasonNotJSON)
}

func TestServeAnswersAnUnknownRouteInTheEnvelope(t *testing.T) {
	refusal(t, call(t, handler(t, nil), "GET", "/api/nothing", "", nil), http.StatusNotFound, problem.TypeNotFound, "")
}

func TestServeAnswersAnAppErrorWithItsCode(t *testing.T) {
	refusal(t, call(t, handler(t, nil), "DELETE", "/api/greeting?confirm=yes", "", nil), http.StatusConflict, problem.TypeFailed, "")
}

func TestHandlerRefusesARouteItCannotGuard(t *testing.T) {
	ok := func(http.ResponseWriter, *http.Request) {}
	for name, rt := range map[string]serve.Route{
		"no method":              {Pattern: "/api/x", Handler: ok},
		"outside the api":        {Pattern: "GET /x", Handler: ok},
		"the version":            {Pattern: "GET /api/version", Handler: ok},
		"no handler":             {Pattern: "GET /api/x"},
		"a change without":       {Pattern: "PUT /api/x", Handler: ok},
		"a change of no type":    {Pattern: "PUT /api/x", Action: ask.Action{Type: "launch"}, Handler: ok},
		"a read with an asking":  {Pattern: "GET /api/x", Action: ask.Action{Type: ask.Edit}, Handler: ok},
		"a read that changes":    {Pattern: "GET /api/x", Changes: serve.Change{Thing: "x", ID: func(any) string { return "1" }}, Handler: ok},
		"a change without id":    {Pattern: "PUT /api/x", Action: ask.Action{Type: ask.Edit}, Changes: serve.Change{Thing: "x"}, Handler: ok},
		"a Reads that is a GET":  {Pattern: "GET /api/x", Reads: true, Handler: ok},
		"a Reads that is a PUT":  {Pattern: "PUT /api/x", Reads: true, Handler: ok},
		"a Reads with an asking": {Pattern: "POST /api/x", Reads: true, Action: ask.Action{Type: ask.Edit}, Handler: ok},
		"a Reads with ActionFor": {Pattern: "POST /api/x", Reads: true, ActionFor: func(*http.Request) (ask.Action, bool) { return ask.Action{}, false }, Handler: ok},
		"a Reads that is Gated":  {Pattern: "POST /api/x", Reads: true, Gated: true, Handler: ok},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := serveHandler(t, app, serve.Site{Routes: []serve.Route{rt}}, nil); err == nil {
				t.Fatal("taken")
			}
		})
	}
	if _, err := serveHandler(t, (serve.App{ID: "designer"}), serve.Site{}, nil); err == nil {
		t.Fatal("served an app without its version and contracts")
	}
}

// Asking

func TestServeRefusesAChangeWithoutTheUsersYes(t *testing.T) {
	q := asked(t, call(t, handler(t, nil), "POST", "/api/greeting", `{"text":"hi"}`, nil))
	if !strings.Contains(q.Detail, "change the greeting") {
		t.Fatalf("the question does not say what it would change: %q", q.Detail)
	}
}

func TestServeTakesAChangeWithTheUsersYes(t *testing.T) {
	if w := call(t, handler(t, nil), "POST", "/api/greeting?confirm="+serve.ConfirmYes, `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("confirm=yes: %d %s", w.Code, w.Body)
	}
	if w := remembered(t, handler(t, nil), "POST", "/api/greeting", `{"text":"hi"}`); w.Code != http.StatusOK {
		t.Fatalf("confirm=<id>&remember=yes: %d %s", w.Code, w.Body)
	}
}

func TestServeTakesAChangeTheUserNeverWantsToBeAskedAbout(t *testing.T) {
	never := func() (map[ask.Type]ask.Style, error) {
		return map[ask.Type]ask.Style{ask.Edit: ask.Never, ask.Delete: ask.Never}, nil
	}
	h := handler(t, never)
	if w := call(t, h, "POST", "/api/greeting", `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("edit set to never: %d %s", w.Code, w.Body)
	}
	// A change to the system itself still asks, whatever was remembered.
	asked(t, call(t, h, "DELETE", "/api/greeting", "", nil))
}

func TestServeSaysWhichConfigItCannotRead(t *testing.T) {
	broken := func() (map[ask.Type]ask.Style, error) { return nil, errors.New("config.yaml: confirm is not a map") }
	e := refusal(t, call(t, handler(t, broken), "POST", "/api/greeting", `{"text":"hi"}`, nil), http.StatusInternalServerError, problem.TypeFailed, serve.ReasonConfigUnreadable)
	if !strings.Contains(e.Detail, "config.yaml") {
		t.Fatalf("message %q", e.Detail)
	}
}

func TestServeNeverAsksForARead(t *testing.T) {
	broken := func() (map[ask.Type]ask.Style, error) { return nil, errors.New("unreadable") }
	if w := call(t, handler(t, broken), "GET", "/api/greeting", "", nil); w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
}

// A POST marked Reads is answered with no yes and no question, even when the styles cannot be read, as a read is.
func TestServeNeverAsksAPostThatReads(t *testing.T) {
	broken := func() (map[ask.Type]ask.Style, error) { return nil, errors.New("unreadable") }
	rt := serve.Route{Pattern: "POST /api/x/check", Reads: true, Handler: func(w http.ResponseWriter, r *http.Request) {
		serve.Write(w, r, http.StatusOK, "X", nil)
	}}
	h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{rt}, Styles: broken, UserStyles: broken}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, "POST", "/api/x/check", `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
}

// actionFor is a site whose one change asks by its request: ?follows=1 does not ask, ?as=<type> asks as that type, ?system=0 tries to make a system change an ordinary one.
func actionFor(t *testing.T, styles func() (map[ask.Type]ask.Style, error), system bool) (http.Handler, *bool) {
	t.Helper()
	return actionForWith(t, styles, system, nil)
}

// actionForWith is actionFor whose site keeps a remembered answer with remember.
func actionForWith(t *testing.T, styles func() (map[ask.Type]ask.Style, error), system bool, remember func(ask.Type) error) (http.Handler, *bool) {
	t.Helper()
	changed := false
	rt := serve.Route{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Move, System: system}, Handler: func(w http.ResponseWriter, r *http.Request) {
		changed = true
		serve.Write(w, r, http.StatusOK, "X", nil)
	}, ActionFor: func(r *http.Request) (ask.Action, bool) {
		q := r.URL.Query()
		return ask.Action{Type: ask.Type(q.Get("as")), System: q.Get("system") == "1"}, q.Get("follows") != "1"
	}}
	h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{rt}, Styles: styles, Remember: remember}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h, &changed
}

// A Gated change asks by UserStyles and never by Styles; any other change asks by Styles and never by UserStyles. Forgetting UserStyles asks.
func TestAGatedChangeAsksByUserStylesAlone(t *testing.T) {
	never := func() (map[ask.Type]ask.Style, error) { return map[ask.Type]ask.Style{ask.Settings: ask.Never}, nil }
	for _, c := range []struct {
		name          string
		gated         bool
		styles, user  func() (map[ask.Type]ask.Style, error)
		wantsQuestion bool
	}{
		{"not gated, user nil, styles never", false, never, nil, false},
		{"not gated, user never, styles nil", false, nil, never, true},
		{"not gated, user never, styles never", false, never, never, false},
		{"not gated, user nil, styles nil", false, nil, nil, true},
		{"gated, user nil, styles never", true, never, nil, true},
		{"gated, user never, styles nil", true, nil, never, false},
		{"gated, user never, styles never", true, never, never, false},
		{"gated, user nil, styles nil", true, nil, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			changed := false
			rt := serve.Route{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Settings}, Gated: c.gated, Handler: func(w http.ResponseWriter, r *http.Request) {
				changed = true
				serve.Write(w, r, http.StatusOK, "X", nil)
			}}
			h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{rt}, Styles: c.styles, UserStyles: c.user}, nil)
			if err != nil {
				t.Fatal(err)
			}
			w := call(t, h, "POST", "/api/x", "", nil)
			if c.wantsQuestion {
				asked(t, w)
				if changed {
					t.Fatal("changed without a yes")
				}
			} else if w.Code != http.StatusOK || !changed {
				t.Fatalf("status %d, changed %v: %s", w.Code, changed, w.Body)
			}
		})
	}
}

// Asked is false for a request ActionFor said asks nothing, and true for one asked and answered, or resolved by the user's style.
func TestAskedSaysWhetherTheGateAskedTheRequest(t *testing.T) {
	never := func() (map[ask.Type]ask.Style, error) { return map[ask.Type]ask.Style{ask.Edit: ask.Never}, nil }
	for _, c := range []struct {
		target string
		styles func() (map[ask.Type]ask.Style, error)
		want   bool
	}{{"/api/x?quiet=1", nil, false}, {"/api/x?confirm=yes", nil, true}, {"/api/x", never, true}} {
		var got *bool
		rt := serve.Route{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {
			asked := serve.Asked(r)
			got = &asked
			serve.Write(w, r, http.StatusOK, "X", nil)
		}, ActionFor: func(r *http.Request) (ask.Action, bool) {
			return ask.Action{Type: ask.Edit}, r.URL.Query().Get("quiet") != "1"
		}}
		h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{rt}, Styles: c.styles}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if w := call(t, h, "POST", c.target, "", nil); w.Code != http.StatusOK || got == nil || *got != c.want {
			t.Fatalf("%s: status %d, asked %v, want %v", c.target, w.Code, got, c.want)
		}
	}
	if err := serve.Unasked("the x", nil); !problem.Is(err, problem.TypeRefused) {
		t.Fatalf("Unasked of a check that passes = %v", err)
	}
}

func TestARequestThatDoesNotAskNeedsNoYes(t *testing.T) {
	h, changed := actionFor(t, nil, false)
	if w := call(t, h, "POST", "/api/x?follows=1", "", nil); w.Code != http.StatusOK || !*changed {
		t.Fatalf("a request that follows a yes was asked: %d %s", w.Code, w.Body)
	}
	*changed = false
	q := asked(t, call(t, h, "POST", "/api/x", "", nil))
	if *changed || q.Action != ask.Move {
		t.Fatalf("any other request was not asked as its route's type: %+v", q)
	}
}

func TestARequestAsksAsTheTypeItSays(t *testing.T) {
	never := func() (map[ask.Type]ask.Style, error) { return map[ask.Type]ask.Style{ask.Move: ask.Never}, nil }
	h, _ := actionFor(t, never, false)
	// The route's own type is never asked; the type the request says is.
	if w := call(t, h, "POST", "/api/x", "", nil); w.Code != http.StatusOK {
		t.Fatalf("the route's type set to never still asked: %d %s", w.Code, w.Body)
	}
	if q := asked(t, call(t, h, "POST", "/api/x?as=create", "", nil)); q.Action != ask.Create {
		t.Fatalf("not asked as create: %+v", q)
	}
	// A type serve does not know is asked as the route's.
	if w := call(t, h, "POST", "/api/x?as=launch", "", nil); w.Code != http.StatusOK {
		t.Fatalf("an unknown type was not taken as the route's: %d %s", w.Code, w.Body)
	}
}

func TestAChangeToTheSystemItselfAlwaysAsks(t *testing.T) {
	never := func() (map[ask.Type]ask.Style, error) { return map[ask.Type]ask.Style{ask.Move: ask.Never}, nil }
	h, changed := actionFor(t, never, true)
	for _, path := range []string{"/api/x?follows=1", "/api/x?system=0"} {
		if q := asked(t, call(t, h, "POST", path, "", nil)); !q.System {
			t.Fatalf("%s: a change to the system itself is not marked so: %+v", path, q)
		}
	}
	if *changed {
		t.Fatal("a change to the system itself went through unasked")
	}
}

func TestActionForReadsTheBodyAndTheHandlerStillGetsItWhole(t *testing.T) {
	var asked, handled string
	rt := serve.Route{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		handled = string(b)
		serve.Write(w, r, http.StatusOK, "X", nil)
	}, ActionFor: func(r *http.Request) (ask.Action, bool) {
		b, _ := io.ReadAll(r.Body)
		asked = string(b)
		return ask.Action{Type: ask.Create}, false
	}}
	h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{rt}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, "POST", "/api/x", `{"act":"create"}`, nil); w.Code != http.StatusOK || asked != `{"act":"create"}` || handled != asked {
		t.Fatalf("status %d, ActionFor read %q, the handler %q", w.Code, asked, handled)
	}
}

func TestActionForRefusesABodyLargerThanServeTakes(t *testing.T) {
	h, changed := actionFor(t, nil, false)
	big := `{"text":"` + strings.Repeat("x", 1<<20) + `"}`
	refusal(t, call(t, h, "POST", "/api/x?confirm=yes", big, nil), http.StatusRequestEntityTooLarge, problem.TypeRefused, serve.ReasonTooLarge)
	if *changed {
		t.Fatal("a body too large was handed on")
	}
}

func TestRememberKeepsTheTypeActionForGave(t *testing.T) {
	var saved []ask.Type
	h, changed := actionForWith(t, nil, false, func(t ask.Type) error { saved = append(saved, t); return nil })
	if w := remembered(t, h, "POST", "/api/x?as=create", ""); w.Code != http.StatusOK || !*changed {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	// A request that does not ask goes through as it is, so remember on it remembers nothing.
	call(t, h, "POST", "/api/x?follows=1&as=connect&remember=yes", "", nil)
	if len(saved) != 1 || saved[0] != ask.Create {
		t.Fatalf("remembered %v, want create only", saved)
	}
}

func TestAnActionForThatFailsChangesNothingAndIsSaid(t *testing.T) {
	changed := false
	var log bytes.Buffer
	rt := serve.Route{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(http.ResponseWriter, *http.Request) { changed = true },
		ActionFor: func(*http.Request) (ask.Action, bool) { panic("no act in the body") }}
	h, err := serveHandler(t, app, serve.Site{Name: "shop", Routes: []serve.Route{rt}, Log: &log}, nil)
	if err != nil {
		t.Fatal(err)
	}
	refusal(t, call(t, h, "POST", "/api/x?confirm=yes", "", nil), http.StatusInternalServerError, problem.TypeFailed, "")
	if changed || !strings.Contains(log.String(), "no act in the body") {
		t.Fatalf("changed %t, log %q", changed, log.String())
	}
}

func TestAChangeActionForMarksAsTheSystemsAlwaysAsks(t *testing.T) {
	never := func() (map[ask.Type]ask.Style, error) { return map[ask.Type]ask.Style{ask.Move: ask.Never}, nil }
	h, changed := actionFor(t, never, false)
	asked(t, call(t, h, "POST", "/api/x?system=1&follows=1", "", nil))
	if *changed {
		t.Fatal("a change ActionFor marked as the system's went through unasked")
	}
}

func TestHandlerRefusesActionForOnARead(t *testing.T) {
	rt := serve.Route{Pattern: "GET /api/x", Handler: func(http.ResponseWriter, *http.Request) {}, ActionFor: func(*http.Request) (ask.Action, bool) { return ask.Action{}, false }}
	if _, err := serveHandler(t, app, serve.Site{Routes: []serve.Route{rt}}, nil); err == nil {
		t.Fatal("a read with ActionFor was taken")
	}
}

// CLI and HTTP parity

func TestTheCLIAndHTTPGiveTheSameAnswer(t *testing.T) {
	var cli bytes.Buffer
	if err := serve.Encode(&cli, app.Answer("shop", "v1", "Greeting", greeting{Text: "hello"})); err != nil {
		t.Fatal(err)
	}
	w := call(t, handler(t, nil), "GET", "/api/greeting", "", nil)
	if cli.String() != w.Body.String() {
		t.Fatalf("CLI:\n%s\nHTTP:\n%s", cli.String(), w.Body)
	}
}

func TestTheCLIAndHTTPGiveTheSameError(t *testing.T) {
	var cli bytes.Buffer
	_, err := app.Contract("v9")
	if err := serve.Encode(&cli, app.Failure("shop", "v1", err)); err != nil {
		t.Fatal(err)
	}
	envelope(t, cli.Bytes())
	w := call(t, handler(t, nil), "GET", "/api/greeting", "", map[string]string{serve.ContractHeader: "v9"})
	if cli.String() != w.Body.String() {
		t.Fatalf("CLI:\n%s\nHTTP:\n%s", cli.String(), w.Body)
	}
}

// More success

func TestServeMarksTheCookieSecureBehindHTTPS(t *testing.T) {
	for name, set := range map[string]func(*http.Request){
		"tls":   func(r *http.Request) { r.TLS = &tls.ConnectionState{} },
		"proxy": func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") },
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://127.0.0.1:7480/?token="+token, nil)
			set(req)
			w := httptest.NewRecorder()
			handler(t, nil).ServeHTTP(w, req)
			if c := w.Result().Cookies(); len(c) != 1 || !c[0].Secure {
				t.Fatalf("cookies %+v", c)
			}
		})
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:7480/?token="+token, nil)
	w := httptest.NewRecorder()
	handler(t, nil).ServeHTTP(w, req)
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Secure {
		t.Fatalf("plain HTTP cookie %+v", c)
	}
}

func TestServeOnwardPageDropsTheTokenFromTheHistory(t *testing.T) {
	w := httptest.NewRecorder()
	handler(t, nil).ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:7480/board?token="+token, nil))
	for header, want := range map[string]string{"Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store"} {
		if got := w.Header().Get(header); got != want {
			t.Errorf("%s is %q, want %q", header, got, want)
		}
	}
	if !strings.Contains(w.Body.String(), `location.replace("/board")`) {
		t.Fatalf("the page does not replace its history entry: %s", w.Body)
	}
}

// A refused link leaves no token on the address bar, and the refusal it leads to names the renew command and the server's own port.
func TestServeRefusedPageDropsTheTokenAndNamesTheRenewAndPort(t *testing.T) {
	h := handler(t, nil)
	req := httptest.NewRequest("GET", "http://tunnel.example:7480/board?token="+token, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `location.replace("/board")`) || strings.Contains(w.Body.String(), token) || len(w.Result().Cookies()) != 0 {
		t.Fatalf("status %d, cookies %v: %s", w.Code, w.Result().Cookies(), w.Body)
	}
	req = httptest.NewRequest("GET", "http://tunnel.example:7480/board", nil)
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "location.replace") || strings.Contains(w.Body.String(), "http-equiv") {
		t.Fatalf("the tokenless address does not stop at the refusal: status %d: %s", w.Code, w.Body)
	}
	for _, want := range []string{"renew it with `e-designer server token renew`", "http://localhost:7480"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("the refusal page lacks %q: %s", want, w.Body)
		}
	}
	if strings.Contains(w.Body.String(), "<port>") {
		t.Errorf("the page holds a literal <port>: %s", w.Body)
	}
	if n := strings.Count(w.Body.String(), "renew it with"); n != 1 {
		t.Errorf("the page says the renew sentence %d times, want once: %s", n, w.Body)
	}
	if _, todo, _ := strings.Cut(w.Body.String(), "What to do"); !strings.Contains(todo, "renew it with") {
		t.Errorf("the renew sentence is not under What to do: %s", w.Body)
	}
	req = httptest.NewRequest("GET", "http://tunnel.example:7480/api/greeting", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "`e-designer server token renew`") {
		t.Errorf("the JSON detail lacks the renew command: %s", w.Body)
	}
}

func TestServeOnwardPageStaysOnThisServer(t *testing.T) {
	for _, path := range []string{"//evil.example/x", "/\\evil"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://127.0.0.1:7480/", nil)
			req.URL.Path, req.URL.RawPath, req.URL.RawQuery = path, "", "token="+token
			w := httptest.NewRecorder()
			handler(t, nil).ServeHTTP(w, req)
			_, onward, _ := strings.Cut(w.Body.String(), "url=")
			onward, _, _ = strings.Cut(onward, `"`)
			if !strings.HasPrefix(onward, "/") || strings.HasPrefix(onward, "//") || strings.HasPrefix(onward, "/\\") || strings.Contains(onward, "evil.example") {
				t.Fatalf("the page leads off this server, to %q: %s", onward, w.Body)
			}
		})
	}
}

func TestServeRemembersTheAnswerInTheAppsConfig(t *testing.T) {
	var saved []ask.Type
	s := site(nil)
	s.Remember = func(t ask.Type) error { saved = append(saved, t); return nil }
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := remembered(t, h, "POST", "/api/greeting", `{"text":"hi"}`); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	// A change to the system itself is never remembered.
	remembered(t, h, "DELETE", "/api/greeting", "")
	if len(saved) != 1 || saved[0] != ask.Edit {
		t.Fatalf("remembered %v, want edit only", saved)
	}
}

func TestServeKeepsTheChangeWhenTheAnswerCannotBeSaved(t *testing.T) {
	changed := false
	var log bytes.Buffer
	s := serve.Site{Log: &log, Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) { changed = true }}},
		Remember: func(ask.Type) error { return errors.New("config.yaml: read-only") }}
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := remembered(t, h, "POST", "/api/x", "")
	if w.Code != http.StatusOK || !changed || !strings.Contains(log.String(), "config.yaml: read-only") {
		t.Fatalf("status %d, changed %t, log %q: %s", w.Code, changed, log.String(), w.Body)
	}
}

// The answer is kept only after the change worked: a refused or failed change keeps nothing.
func TestServeRemembersOnlyAfterTheChangeWorked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   int
	}{{"2xx", http.StatusCreated, 1}, {"refused", http.StatusBadRequest, 0}, {"failed", http.StatusInternalServerError, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			var saved []ask.Type
			s := serve.Site{Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status) }}},
				Remember: func(t ask.Type) error { saved = append(saved, t); return nil }}
			h, err := serveHandler(t, app, s, nil)
			if err != nil {
				t.Fatal(err)
			}
			if w := remembered(t, h, "POST", "/api/x", ""); w.Code != tc.status {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if len(saved) != tc.want {
				t.Fatalf("saved %v, want %d", saved, tc.want)
			}
		})
	}
}

// A handler that writes nothing sends 200 through net/http, so it counts as 2xx and the answer is kept.
func TestServeRemembersAfterAHandlerThatWritesNothing(t *testing.T) {
	var saved []ask.Type
	s := serve.Site{Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {}}},
		Remember: func(t ask.Type) error { saved = append(saved, t); return nil }}
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := remembered(t, h, "POST", "/api/x", ""); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if len(saved) != 1 || saved[0] != ask.Edit {
		t.Fatalf("remembered %v, want edit", saved)
	}
}

// A change to the system itself is never remembered, even with a worked 2xx and a yes that asks to remember.
func TestServeNeverRemembersASystemChange(t *testing.T) {
	var saved []ask.Type
	changed := false
	s := serve.Site{Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit, System: true}, Handler: func(w http.ResponseWriter, r *http.Request) {
		changed = true
		serve.Write(w, r, http.StatusOK, "X", nil)
	}}}, Remember: func(t ask.Type) error { saved = append(saved, t); return nil }}
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := remembered(t, h, "POST", "/api/x", ""); w.Code != http.StatusOK || !changed {
		t.Fatalf("status %d, changed %t: %s", w.Code, changed, w.Body)
	}
	if len(saved) != 0 {
		t.Fatalf("remembered %v, want nothing", saved)
	}
}

// Without Site.Remember the app keeps no answer, and the handler still runs.
func TestServeRunsTheHandlerWithoutARememberFunc(t *testing.T) {
	changed := false
	s := serve.Site{Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) { changed = true }}}}
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := asked(t, call(t, h, "POST", "/api/x", "", nil))
	if w := call(t, h, "POST", "/api/x?confirm="+q.ID+"&remember=yes", "", nil); w.Code != http.StatusOK || !changed {
		t.Fatalf("status %d, changed %t: %s", w.Code, changed, w.Body)
	}
}

// More errors and codes

func TestServeRefusesASameSiteRequest(t *testing.T) {
	refusal(t, call(t, handler(t, nil), "GET", "/api/version", "", map[string]string{"Sec-Fetch-Site": "same-site"}), http.StatusForbidden, problem.TypeRefused, serve.ReasonOrigin)
}

func TestServeRefusesAWrongPageCookie(t *testing.T) {
	req := httptest.NewRequest("GET", "http://127.0.0.1:7480/board", nil)
	req.AddCookie(&http.Cookie{Name: "designer-token-7480", Value: "guess"})
	w := httptest.NewRecorder()
	handler(t, nil).ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || w.Body.String() == "the page" {
		t.Fatalf("status %d: %q", w.Code, w.Body)
	}
}

func TestServeRefusesABodyTooLarge(t *testing.T) {
	var got error
	s := serve.Site{Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {
		_, got = io.ReadAll(r.Body)
	}}}}
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	call(t, h, "POST", "/api/x?confirm=yes", `"`+strings.Repeat("x", 1<<20)+`"`, nil)
	var tooLarge *http.MaxBytesError
	if !errors.As(got, &tooLarge) {
		t.Fatalf("read %v, want the body cut at 1 MiB", got)
	}
}

func TestHandlerRefusesARouteGivenTwice(t *testing.T) {
	ok := func(http.ResponseWriter, *http.Request) {}
	_, err := serveHandler(t, app, serve.Site{Routes: []serve.Route{{Pattern: "GET /api/x", Handler: ok}, {Pattern: "GET /api/x", Handler: ok}}}, nil)
	if err == nil {
		t.Fatal("taken")
	}
}

// Feature modules

// recorder is a feature's module that adds GET /api/heard and keeps every change it is told of, and every one it missed.
type recorder struct{ heard, skipped []serve.Answered }

func (m *recorder) Mount(routes []serve.Route) ([]serve.Route, error) {
	return []serve.Route{{Pattern: "GET /api/heard", Handler: func(w http.ResponseWriter, r *http.Request) {
		serve.Write(w, r, http.StatusOK, "Heard", len(m.heard))
	}}}, nil
}

func (m *recorder) Changed(a serve.Answered) { m.heard = append(m.heard, a) }

func (m *recorder) Skipped(a serve.Answered) { m.skipped = append(m.skipped, a) }

// withModule is the test site with a feature "hear" whose module is m, switched off when off is set.
func withModule(t *testing.T, m any, off bool) http.Handler {
	t.Helper()
	var closed []string
	if off {
		closed = []string{"hear"}
	}
	list := features.New([]features.Feature{{ID: "hear", Title: "Hear", Covers: "changes"}}, features.Store{
		Off:  func() ([]string, error) { return slices.Clone(closed), nil },
		Keep: func(string, bool) error { return nil },
	})
	if err := list.Attach("hear", m); err != nil {
		t.Fatal(err)
	}
	s := site(nil)
	s.Features = list
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAModuleIsToldOfAChangeAnsweredWell(t *testing.T) {
	m := &recorder{}
	h := withModule(t, m, false)
	call(t, h, "POST", "/api/greeting?confirm=yes", `{"text":"hi"}`, nil)
	call(t, h, "POST", "/api/greeting", `{"text":"hi"}`, nil)
	call(t, h, "DELETE", "/api/greeting?confirm=yes", "", nil)
	call(t, h, "GET", "/api/greeting", "", nil)
	if len(m.heard) != 1 || m.heard[0].Route.Pattern != "POST /api/greeting" || m.heard[0].Kind != "Greeting" || m.heard[0].Data != (greeting{Text: "changed"}) {
		t.Fatalf("heard %+v, want only the change answered well", m.heard)
	}
	if w := call(t, h, "GET", "/api/heard", "", nil); w.Code != http.StatusOK {
		t.Fatalf("the module's route answered %d", w.Code)
	}
}

func TestAModuleOffIsNotServedAndHearsOnlyThatItMissedAChange(t *testing.T) {
	m := &recorder{}
	h := withModule(t, m, true)
	call(t, h, "POST", "/api/greeting?confirm=yes", `{"text":"hi"}`, nil)
	call(t, h, "POST", "/api/greeting", `{"text":"hi"}`, nil)
	refusal(t, call(t, h, "GET", "/api/heard", "", nil), http.StatusNotFound, problem.TypeNotFound, "")
	if len(m.heard) != 0 || len(m.skipped) != 1 {
		t.Fatalf("heard %+v, skipped %+v with the feature off", m.heard, m.skipped)
	}
}

// reader is an Ungated module that adds GET /api/heard and a write route, POST /api/heard.
type reader struct{ recorder }

func (m *reader) Mount(routes []serve.Route) ([]serve.Route, error) {
	got, _ := m.recorder.Mount(routes)
	return append(got, serve.Route{Pattern: "POST /api/heard", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {
		serve.Write(w, r, http.StatusOK, "Heard", 0)
	}}), nil
}

func (*reader) Ungated() {}

// An Ungated module's GET routes are served with its feature off; a route of it that writes stays gated.
func TestAnUngatedModuleIsServedOnlyItsReads(t *testing.T) {
	h := withModule(t, &reader{}, true)
	if w := call(t, h, "GET", "/api/heard", "", nil); w.Code != http.StatusOK {
		t.Fatalf("the read answered %d with the feature off", w.Code)
	}
	refusal(t, call(t, h, "POST", "/api/heard", "", nil), http.StatusNotFound, problem.TypeNotFound, "")
}

// needing is the test site with a feature "hear" that needs HEAR_URL, which is not set, whose module is m; closed by public when closed is set.
func needing(t *testing.T, m any, closed bool) http.Handler {
	t.Helper()
	var public []string
	if closed {
		public = []string{"hear"}
	}
	list := features.New([]features.Feature{{ID: "hear", Needs: []features.Value{{Name: "HEAR_URL", Purpose: "where changes go"}}}},
		features.Store{Off: func() ([]string, error) { return nil, nil }},
		features.Closer{By: "public", Closed: func() ([]string, error) { return public, nil }},
	).WithLookup(func(string) bool { return false })
	if err := list.Attach("hear", m); err != nil {
		t.Fatal(err)
	}
	s := site(nil)
	s.Features = list
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAModuleMissingAValueAnswersWhatItNeedsAndTheRestRuns(t *testing.T) {
	m := &recorder{}
	h := needing(t, m, false)
	e := refusal(t, call(t, h, "GET", "/api/heard", "", nil), http.StatusServiceUnavailable, problem.TypeFailed, features.ReasonNeedsValues)
	if !strings.Contains(e.Detail, "HEAR_URL (where changes go)") {
		t.Fatalf("message %q does not name the missing value", e.Detail)
	}
	if w := call(t, h, "POST", "/api/greeting?confirm=yes", `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("the change answered %d beside the broken module", w.Code)
	}
	if len(m.heard) != 0 || len(m.skipped) != 1 || m.skipped[0].Route.Pattern != "POST /api/greeting" {
		t.Fatalf("heard %+v, skipped %+v, want the broken module to hear only that it missed the change", m.heard, m.skipped)
	}
}

func TestAModuleOffAndMissingAValueIsNotThere(t *testing.T) {
	refusal(t, call(t, needing(t, &recorder{}, true), "GET", "/api/heard", "", nil), http.StatusNotFound, problem.TypeNotFound, "")
}

func TestHandlerRefusesToStartWithoutAValueTheAppCannotRunWithout(t *testing.T) {
	s := site(nil)
	s.Needs = []features.Value{{Name: "SHOP_DIR", Purpose: "where the shop lives"}, {Name: "SHOP_KEY", Purpose: "what opens it"}}
	s.Lookup = func(name string) bool { return name == "SHOP_KEY" }
	_, err := serveHandler(t, app, s, nil)
	var e *problem.Problem
	if !errors.As(err, &e) || e.Type != problem.TypeFailed || e.Reason != serve.ReasonCoreNeedsValues || !strings.Contains(e.Detail, "SHOP_DIR (where the shop lives)") || strings.Contains(e.Detail, "SHOP_KEY") {
		t.Fatalf("err = %v, want core_needs_values naming SHOP_DIR alone", err)
	}
	s.Lookup = func(string) bool { return true }
	if _, err := serveHandler(t, app, s, nil); err != nil {
		t.Fatal(err)
	}
}

func TestFeaturesThatCannotBeReadAfterAChangeAreLoggedAndEveryModuleMissedIt(t *testing.T) {
	m := &recorder{}
	list := features.New([]features.Feature{{ID: "hear"}}, features.Store{Off: func() ([]string, error) { return nil, errors.New("disk gone") }})
	if err := list.Attach("hear", m); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	s := site(nil)
	s.Features, s.Log = list, &log
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, "POST", "/api/greeting?confirm=yes", `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("the change answered %d", w.Code)
	}
	if want := "POST /api/greeting: the features cannot be read, so every module missed this change: disk gone\n"; log.String() != want || len(m.skipped) != 1 {
		t.Fatalf("log %q, skipped %+v", log.String(), m.skipped)
	}
}

func TestHandlerRefusesAModuleItCannotUse(t *testing.T) {
	list := features.New([]features.Feature{{ID: "hear"}}, features.Store{Off: func() ([]string, error) { return nil, nil }})
	if err := list.Attach("hear", "not a part"); err != nil {
		t.Fatal(err)
	}
	if _, err := serveHandler(t, app, serve.Site{Features: list}, nil); err == nil {
		t.Fatal("a module that is not a serve.Part was taken")
	}
}

// A person answers the Question on the page with its id: the change runs once, for the request it was asked about.
func TestAQuestionsIDRunsTheChangeOnce(t *testing.T) {
	h := handler(t, nil)
	q := asked(t, call(t, h, "POST", "/api/greeting", `{"text":"hi"}`, nil))
	if q.Action != ask.Edit || q.Style != ask.QuestionYesNo || q.System {
		t.Fatalf("question %+v", q)
	}
	if w := call(t, h, "POST", "/api/greeting?confirm="+q.ID, `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("the yes with the id: %d %s", w.Code, w.Body)
	}
	// Taken once: the same id asks again, with a new one.
	again := asked(t, call(t, h, "POST", "/api/greeting?confirm="+q.ID, `{"text":"hi"}`, nil))
	if again.ID == q.ID {
		t.Fatal("a used id was asked again as itself")
	}
	// An id binds to its request: another body asks again.
	asked(t, call(t, h, "POST", "/api/greeting?confirm="+again.ID, `{"text":"other"}`, nil))
	// An id this server never gave asks too; the token, not the id, is the guard.
	asked(t, call(t, h, "POST", "/api/greeting?confirm=AAAAAAAAAAAAAAAAAAAAAA", `{"text":"hi"}`, nil))
}

// confirm=<id>&remember=yes runs the change and stops asking for its type; confirm=remember, v4's old form, is no yes and asks.
func TestRememberWithAQuestionsIDSavesTheType(t *testing.T) {
	var saved []ask.Type
	s := site(nil)
	s.Remember = func(t ask.Type) error { saved = append(saved, t); return nil }
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := asked(t, call(t, h, "POST", "/api/greeting", `{"text":"hi"}`, nil))
	if w := call(t, h, "POST", "/api/greeting?confirm="+q.ID+"&remember=yes", `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("remember with the id: %d %s", w.Code, w.Body)
	}
	asked(t, call(t, h, "POST", "/api/greeting?confirm=remember", `{"text":"hi"}`, nil))
	if len(saved) != 1 || saved[0] != ask.Edit {
		t.Fatalf("saved %v, want edit once", saved)
	}
}

// The Question is in the contract the reader asked for: ran on envelope/v1, source on envelope/v2.
func TestTheQuestionFollowsTheAskedContract(t *testing.T) {
	h := movedHandler(t)
	for _, contract := range []string{"v1", "v2"} {
		w := call(t, h, "DELETE", "/api/greeting", "", map[string]string{serve.ContractHeader: contract})
		asked(t, w)
		key := map[string]string{"v1": `"ran"`, "v2": `"source"`}[contract]
		if !strings.Contains(w.Body.String(), key) {
			t.Errorf("%s: the Question is not in its envelope:\n%s", contract, w.Body)
		}
	}
}

// A body past serve's cap on a route that asks, with no ActionFor, is 413 too_large, as before the Question.
func TestAnOversizeBodyOnARouteThatAsksIsTooLarge(t *testing.T) {
	big := `{"text":"` + strings.Repeat("x", 1<<20) + `"}`
	for _, target := range []string{"/api/greeting", "/api/greeting?confirm=AAAAAAAAAAAAAAAAAAAAAA"} {
		refusal(t, call(t, handler(t, nil), "POST", target, big, nil), http.StatusRequestEntityTooLarge, problem.TypeRefused, serve.ReasonTooLarge)
	}
}

// confirm=yes with the token in Authorization: Bearer is a program's yes in one call; from the page's cookie it is no yes, and the change is asked (ADR-S04).
func TestConfirmYesIsAYesWithBearerOnlyAndFromTheCookieAsks(t *testing.T) {
	h := handler(t, nil)
	if w := call(t, h, "POST", "/api/greeting?confirm=yes", `{"text":"hi"}`, nil); w.Code != http.StatusOK {
		t.Fatalf("with Bearer: %d %s", w.Code, w.Body)
	}
	// The cookie the page's link leaves.
	link := httptest.NewRequest("GET", "http://127.0.0.1:7480/?token="+token, nil)
	lw := httptest.NewRecorder()
	h.ServeHTTP(lw, link)
	cookies := lw.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("the link left %d cookies", len(cookies))
	}
	// From the cookie, confirm=yes and v4's confirm=remember are no yes: each is asked.
	for _, confirm := range []string{"yes", "remember"} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:7480/api/greeting?confirm="+confirm, strings.NewReader(`{"text":"hi"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookies[0])
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		asked(t, w)
	}
}

// YesInOneCall is confirm=yes with Bearer only, for an app reading confirm on a route of its own.
func TestYesInOneCallIsConfirmYesWithBearer(t *testing.T) {
	for _, c := range []struct {
		target, auth string
		want         bool
	}{
		{"/api/x?confirm=yes", "Bearer abc", true},
		{"/api/x?confirm=yes", "bearer abc", true},
		{"/api/x?confirm=yes", "", false},
		{"/api/x?confirm=remember", "Bearer abc", false},
		{"/api/x?confirm=AAAAAAAAAAAAAAAAAAAAAA", "Bearer abc", false},
		{"/api/x", "Bearer abc", false},
	} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:7480"+c.target, nil)
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		if got := serve.YesInOneCall(r); got != c.want {
			t.Errorf("%s with %q: %v, want %v", c.target, c.auth, got, c.want)
		}
	}
}

// "Never ask again" with a change that fails keeps nothing, so the next request is asked again; with a change that works it is kept in the app's config and the next is not.
func TestServeKeepsNeverAskAgainOnlyOnceTheChangeWorks(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	status := http.StatusInternalServerError
	s := serve.Site{Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }}},
		Styles:   func() (map[ask.Type]ask.Style, error) { return ask.Load(config) },
		Remember: func(t ask.Type) error { return ask.Remember(config, t) }}
	h, err := serveHandler(t, app, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := remembered(t, h, "POST", "/api/x", ""); w.Code != status {
		t.Fatalf("failed change: status %d: %s", w.Code, w.Body)
	}
	if w := call(t, h, "POST", "/api/x", "", nil); w.Code != http.StatusPreconditionRequired {
		t.Fatalf("after a failed change: status %d, want the question again: %s", w.Code, w.Body)
	}
	status = http.StatusOK
	if w := remembered(t, h, "POST", "/api/x", ""); w.Code != status {
		t.Fatalf("worked change: status %d: %s", w.Code, w.Body)
	}
	if w := call(t, h, "POST", "/api/x", "", nil); w.Code != http.StatusOK {
		t.Fatalf("after a worked change: status %d, want no question: %s", w.Code, w.Body)
	}
}
