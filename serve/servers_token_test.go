package serve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// The server token renew command: a new token, taken by the running servers without a restart.

// Success

func TestServersTokenRenewReachesARunningServer(t *testing.T) {
	machine(t)
	rec := detached(t)
	addr := addrOf(rec)
	old := tokenOf(t, answer(t, linkSchema, "server", "link", addr))
	if got := apiStatus(t, addr, old); got != http.StatusOK {
		t.Fatalf("before the renew: status %d", got)
	}
	renewed := tokenOf(t, answer(t, linkSchema, "server", "token", "renew", "--yes"))
	if renewed == old {
		t.Fatal("the token did not change")
	}
	if got := apiStatus(t, addr, old); got != http.StatusUnauthorized {
		t.Fatalf("the old token: status %d, want %d", got, http.StatusUnauthorized)
	}
	if got := apiStatus(t, addr, renewed); got != http.StatusOK {
		t.Fatalf("the new token: status %d", got)
	}
	if got := tokenOf(t, answer(t, linkSchema, "server", "link", addr)); got != renewed {
		t.Fatal("server link prints another token than the renewed one")
	}
	list := answer(t, listSchema, "server", "list").Data.([]any)
	if len(list) != 1 || list[0].(map[string]any)["record"].(map[string]any)["metadata"].(map[string]any)["pid"] != rec["metadata"].(map[string]any)["pid"] {
		t.Fatalf("the server was restarted: %v", list)
	}
}

func TestServersTokenRenewKeepsTheTokenToTheUser(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	if _, err := run(t, "server", "token", "renew", "--yes"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %04o, want 0600", info.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".tmp-*")); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

func TestServersTokenRenewIsSafeAtOnce(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	h, err := app.Handler(site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		printed = map[string]bool{}
	)
	for range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			out, err := run(t, "server", "token", "renew", "--yes")
			if err != nil {
				t.Error(err)
				return
			}
			_, link, _ := strings.Cut(out, "URL:")
			link, _, _ = strings.Cut(strings.TrimSpace(link), "\n")
			u, _ := url.Parse(link)
			mu.Lock()
			printed[u.Query().Get("token")] = true
			mu.Unlock()
		}()
		go func() {
			defer wg.Done()
			call(t, h, "GET", "/api/greeting", "", nil)
		}()
	}
	wg.Wait()
	data, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	last := strings.TrimSpace(string(data))
	if len(last) != 64 || !printed[last] || len(printed) != 8 {
		t.Fatalf("the token file holds %q, not one whole token of the %d printed", data, len(printed))
	}
	if w := call(t, h, "GET", "/api/greeting", "", map[string]string{"Authorization": "Bearer " + last}); w.Code != http.StatusOK {
		t.Fatalf("the last token: status %d", w.Code)
	}
}

// The token is in the app's data folder, named by its product ID.
func TestServersTokenLivesInTheAppsFolder(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	if _, err := app.Handler(site(nil), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, home.Org, home.Folder(app.ID), "servers", "token")); err != nil {
		t.Fatalf("no token under %s: %v", app.ID, err)
	}
}

// One running server gets the links server link gives, its page and its MCP door, at its own address, not the app's.
func TestServersTokenRenewLinksTheRunningServer(t *testing.T) {
	mcpMachine(t)
	addr := addrOf(detached(t))
	links := renewLinks(t, v3App(), mcpSite())
	if len(links) != 2 || links[0].Name != "page" || !strings.HasPrefix(links[0].URL, "http://"+addr+"/?token=") || links[1].Name != "mcp" || links[1].URL != "http://"+addr+"/mcp" {
		t.Fatalf("links %+v, want the page and the MCP door at %s", links, addr)
	}
	if got := links; !slices.Equal(got, linkLinks(t, addr)) {
		t.Fatalf("renew %+v, server link %+v", got, linkLinks(t, addr))
	}
	if out := renewText(t, v3App(), mcpSite()); strings.Count(out, "URL:") != 2 || strings.Contains(out, "no server") {
		t.Fatalf("text %q, want the two links alone", out)
	}
}

// Several running servers get links each, told apart by their address: the server on the app's own address first, then by address; the released contract still answers one link.
func TestServersTokenRenewLinksEveryRunningServer(t *testing.T) {
	machine(t)
	addrs := []string{addrOf(detached(t)), addrOf(detached(t))}
	slices.SortFunc(addrs, func(x, y string) int {
		_, px, _ := net.SplitHostPort(x)
		_, py, _ := net.SplitHostPort(y)
		nx, _ := strconv.Atoi(px)
		ny, _ := strconv.Atoi(py)
		return nx - ny
	})
	pages := func(a serve.App) []string {
		var at []string
		for _, l := range renewLinks(t, a, site(nil)) {
			at = append(at, strings.TrimPrefix(strings.SplitN(l.URL, "/?", 2)[0], "http://"))
		}
		return at
	}
	if got := pages(v3App()); !slices.Equal(got, addrs) {
		t.Fatalf("pages at %v, want %v: the app's address runs no server, so by address", got, addrs)
	}
	own := v3App()
	own.Addr = addrs[1]
	if got, want := pages(own), []string{addrs[1], addrs[0]}; !slices.Equal(got, want) {
		t.Fatalf("pages at %v, want %v: the app's own address first", got, want)
	}
	// The released contract gives the first page, the default server's, in either order.
	for _, want := range addrs {
		a := app
		a.Addr = want
		raw := runApp(t, a, site(nil), "server", "token", "renew", "--yes", "-o", "json")
		if err := contracts.Validate(linkSchema, []byte(raw)); err != nil {
			t.Fatalf("not a v1 link: %v\n%s", err, raw)
		}
		if url := envelope(t, []byte(raw)).Data.(map[string]any)["url"].(string); !strings.HasPrefix(url, "http://"+want+"/?token=") {
			t.Fatalf("v1 url %q, want the server at the app's address %s", url, want)
		}
	}
}

// With no server running, renew answers what server link answers for the app's address, and a line says no server is running.
func TestServersTokenRenewSaysNoServerIsRunning(t *testing.T) {
	mcpMachine(t)
	links := renewLinks(t, v3App(), mcpSite())
	if len(links) != 2 || !strings.HasPrefix(links[0].URL, "http://"+app.Addr+"/?token=") || !slices.Equal(links, linkLinks(t, app.Addr)) {
		t.Fatalf("renew %+v, want server link's %+v", links, linkLinks(t, app.Addr))
	}
	if out := renewText(t, v3App(), mcpSite()); !strings.Contains(out, "\nno server is running") {
		t.Fatalf("text %q has no line saying no server is running", out)
	}
}

// Bare server link and server token renew cover the same servers, item by item: none running, one off the default port, and two.
func TestServersLinkAndRenewCoverTheSameServers(t *testing.T) {
	for name, servers := range map[string]int{"none": 0, "one": 1, "two": 2} {
		t.Run(name, func(t *testing.T) {
			mcpMachine(t)
			for range servers {
				detached(t)
			}
			renew := renewLinks(t, v3App(), mcpSite())
			link := linksOf(t, runApp(t, v3App(), mcpSite(), "server", "link", "-o", "json", "--contract", "v2"))
			if len(renew) != 2*max(servers, 1) || !slices.Equal(renew, link) {
				t.Fatalf("renew %+v, server link %+v", renew, link)
			}
		})
	}
}

// link is one item of a Link answer, as far as these tests compare it.
type link struct{ Name, URL string }

// renewLinks runs server token renew --yes for a in the next contract and returns the links of its JSON answer, checked against the contract.
func renewLinks(t *testing.T, a serve.App, s serve.Site) []link {
	t.Helper()
	return linksOf(t, runApp(t, a, s, "server", "token", "renew", "--yes", "-o", "json", "--contract", "v2"))
}

// renewText runs server token renew --yes for a and returns its text answer.
func renewText(t *testing.T, a serve.App, s serve.Site) string {
	t.Helper()
	return runApp(t, a, s, "server", "token", "renew", "--yes")
}

// linkLinks is what server link answers for addr in the next contract, with the MCP door open.
func linkLinks(t *testing.T, addr string) []link {
	t.Helper()
	return linksOf(t, runApp(t, v3App(), mcpSite(), "server", "link", addr, "-o", "json", "--contract", "v2"))
}

// linksOf is the links of a Link answer, checked against the contract.
func linksOf(t *testing.T, raw string) []link {
	t.Helper()
	if err := contracts.Validate(linkV4, []byte(raw)); err != nil {
		t.Fatalf("not a v4 link: %v\n%s", err, raw)
	}
	var e struct{ Data struct{ Links []link } }
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	return e.Data.Links
}

// runApp runs one command of a, whose site is s, and fails the test on an error.
func runApp(t *testing.T, a serve.App, s serve.Site, args ...string) string {
	t.Helper()
	cmds, err := a.Commands(func(*cobra.Command) (serve.Site, error) { return s, nil }, func(*cobra.Command, ask.Action) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	r.AddCommand(cmds...)
	var out bytes.Buffer
	r.SetOut(&out)
	r.SetErr(&out)
	r.SetArgs(args)
	if err := r.Execute(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out.String())
	}
	return out.String()
}

// Contract

func TestServersTokenRenewRefusesAContractItDoesNotAnswerBeforeItRenews(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	_, err := run(t, "server", "token", "renew", "--yes", "-o", "json", "--contract", "v9")
	var e *problem.Problem
	if !errors.As(err, &e) || e.Type != problem.TypeUnsupportedContract {
		t.Fatalf("got %v", err)
	}
	unchanged(t, dir)
}

// Errors and exit codes

func TestServersTokenRenewIsRefusedWithoutATerminalOrYes(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	if _, err := run(t, "server", "token", "renew"); !errors.Is(err, ask.ErrRefused) {
		t.Fatalf("got %v, want a refusal", err)
	}
	unchanged(t, dir)
}

// Asking

func TestServersTokenRenewAsksForTheName(t *testing.T) {
	dir := machine(t)
	writeToken(t, dir, token)
	var asked []ask.Action
	r := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	cmds, err := app.Commands(func(*cobra.Command) (serve.Site, error) { return site(nil), nil }, func(_ *cobra.Command, a ask.Action) error {
		asked = append(asked, a)
		return ask.ErrRefused
	})
	if err != nil {
		t.Fatal(err)
	}
	r.AddCommand(cmds...)
	r.SetOut(&bytes.Buffer{})
	r.SetArgs([]string{"server", "token", "renew"})
	if err := r.Execute(); !errors.Is(err, ask.ErrRefused) {
		t.Fatalf("got %v", err)
	}
	if len(asked) != 1 || !asked[0].System || asked[0].Name != "e-designer" || asked[0].Type != ask.Connect {
		t.Fatalf("asked %+v, want the name e-designer for a change to the system itself", asked)
	}
	unchanged(t, dir)
}

// CLI and HTTP parity

func TestServersTokenRenewAnswersLikeHTTP(t *testing.T) {
	machine(t)
	sameAsHTTP(t, "", "server", "token", "renew", "--yes")
}

// Help

func TestServersTokenRenewHelpSaysWhatItChanges(t *testing.T) {
	out := help(t, "server", "token", "renew")
	for _, want := range []string{"next request", "server link", "asks for the name", "--yes", "--output", "--contract"} {
		if !strings.Contains(out, want) {
			t.Errorf("server token renew --help has no %s:\n%s", want, out)
		}
	}
}

// tokenOf is the token in a Link answer's url.
func tokenOf(t *testing.T, e serve.Envelope) string {
	t.Helper()
	u, err := url.Parse(e.Data.(map[string]any)["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("token")
}

// apiStatus is the status of one API request to the server at addr with bearer.
func apiStatus(t *testing.T, addr, bearer string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+addr+"/api/version", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// unchanged fails the test unless the machine's token is still token.
func unchanged(t *testing.T, dir string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil || strings.TrimSpace(string(data)) != token {
		t.Fatalf("the token changed: %q, %v", data, err)
	}
}

// server token renew holds server link's rule: a link that would send the token unencrypted is refused before the token changes, and --base starts the link as it does there.
func TestServersTokenRenewRefusesAnUnencryptedLink(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	before := tokenOf(t, answer(t, linkSchema, "server", "link", addr))
	out, err := run(t, "server", "token", "renew", "--yes", "--base", "http://board.example.com")
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || out != "" {
		t.Fatalf("%q, %v", out, err)
	}
	if got := tokenOf(t, answer(t, linkSchema, "server", "link", addr)); got != before {
		t.Fatal("the token changed though the link was refused")
	}
	e := answer(t, linkSchema, "server", "token", "renew", "--yes", "--base", "https://board.example.com")
	if link := e.Data.(map[string]any)["url"].(string); !strings.HasPrefix(link, "https://board.example.com/?token=") {
		t.Fatalf("link %q", link)
	}
}
