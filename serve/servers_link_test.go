package serve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// The server link command: every way into a server, its page and its MCP door, each with its own sign-in.

const linkSchema = "mankit/v1/link.schema.json"

// Success

func TestServersLinkOpensThePage(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	e := answer(t, linkSchema, "server", "link", addr)
	link := e.Data.(map[string]any)["url"].(string)
	if e.Kind != serve.LinkKind || !strings.HasPrefix(link, "http://"+addr+"/?token=") {
		t.Fatalf("link %q", link)
	}
	resp, err := http.Get(link)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(resp.Cookies()) != 1 {
		t.Fatalf("status %d, cookies %v", resp.StatusCode, resp.Cookies())
	}
	// An app with no feature list has no MCP door to show.
	out, err := run(t, "server", "link", addr)
	if want := "Page\n  URL:             " + link + "\n  Sign in:         the token is in the link\n"; err != nil || out != want {
		t.Fatalf("table %q, %v", out, err)
	}
}

func TestServersLinkStartsAtTheBaseGiven(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	own := answer(t, linkSchema, "server", "link", addr).Data.(map[string]any)["url"].(string)
	_, query, _ := strings.Cut(own, "/?")
	for _, base := range []string{"https://board.example.com", "https://board.example.com/", "https://board.example.com:8080", "http://localhost:8080", "http://[::1]:8080"} {
		e := answer(t, linkSchema, "server", "link", addr, "--base", base)
		want := strings.TrimSuffix(base, "/") + "/?" + query
		if link := e.Data.(map[string]any)["url"].(string); link != want {
			t.Errorf("--base %s: link %q, want %q", base, link, want)
		}
	}
}

// Contract

func TestServersLinkRefusesAContractItDoesNotAnswer(t *testing.T) {
	machine(t)
	detached(t)
	_, err := run(t, "server", "link", "-o", "json", "--contract", "v9")
	var e *problem.Problem
	if !errors.As(err, &e) || e.Type != problem.TypeUnsupportedContract {
		t.Fatalf("got %v", err)
	}
}

// Errors and exit codes

func TestServersLinkNeedsAToken(t *testing.T) {
	machine(t)
	if _, err := run(t, "server", "link"); err == nil || !strings.Contains(err.Error(), "no server token") {
		t.Fatalf("got %v", err)
	}
}

func TestServersLinkRefusesABaseThatIsNotASchemeAndHost(t *testing.T) {
	machine(t)
	detached(t)
	for _, base := range []string{"board.example.com", "ftp://board.example.com", "https://", "https://:8080", "https://board.example.com/board",
		"https://board.example.com/?a=b", "https://board.example.com/?", "https://board.example.com/#", "https://board.example.com#x", "https://user@board.example.com",
		"https://board.example.com:", "https://board.example.com:0", "https://board.example.com:65536", "https://board.example.com:http"} {
		if out, err := run(t, "server", "link", "--base", base); err == nil || !strings.Contains(err.Error(), "--base takes") || strings.Contains(out, "token=") {
			t.Errorf("--base %s: %q, %v", base, out, err)
		}
	}
	// A pasted link is refused without its token in the message.
	if _, err := run(t, "server", "link", "--base", "https://board.example.com/?token=secret"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a pasted link: %v", err)
	}
	if out, err := run(t, "server", "link", "--base", "https://board.example.com:65535"); err != nil || !strings.Contains(out, "  URL:             https://board.example.com:65535/?token=") {
		t.Errorf("port 65535: %q, %v", out, err)
	}
}

// Asking

func TestServersLinkNeverAsks(t *testing.T) {
	machine(t)
	detached(t)
	if _, err := run(t, "server", "link"); err != nil {
		t.Fatalf("reading asked: %v", err)
	}
}

// CLI and HTTP parity

func TestServersLinkAnswersLikeHTTP(t *testing.T) {
	machine(t)
	detached(t)
	sameAsHTTP(t, "", "server", "link")
}

// Help

func TestServersLinkHelpNamesItsDefaultAddress(t *testing.T) {
	out := help(t, "server", "link")
	for _, want := range []string{"127.0.0.1:0", "--output", "--contract", "--base"} {
		if !strings.Contains(out, want) {
			t.Errorf("server link --help has no %s:\n%s", want, out)
		}
	}
}

// linkRun runs server link as an app whose Site has the MCP tests' feature list, in the contract's form, and gives its output.
func linkRun(t *testing.T, a serve.App, args ...string) (string, error) {
	t.Helper()
	return linkRunWith(t, a, func(*cobra.Command) (serve.Site, error) { return mcpSite(), nil }, args...)
}

// linkRunWith is linkRun for an app whose open is open.
func linkRunWith(t *testing.T, a serve.App, open func(*cobra.Command) (serve.Site, error), args ...string) (string, error) {
	t.Helper()
	cmds, err := a.Commands(open, func(*cobra.Command, ask.Action) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	r.AddCommand(cmds...)
	var out bytes.Buffer
	r.SetOut(&out)
	r.SetErr(&out)
	r.SetArgs(append([]string{"server", "link"}, args...))
	err = r.Execute()
	return out.String(), err
}

// v3App answers contract v2 on envelope v3, whose Link is mankit/v4's.
func v3App() serve.App {
	v3 := app
	v3.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}
	return v3
}

const linkV4 = "mankit/v4/link.schema.json"

func tokenIn(link string) string {
	_, token, _ := strings.Cut(link, "?token=")
	return token
}

// With mcp open, the page and the MCP door are both given, each with its own sign-in, and --base starts both.
func TestServersLinkGivesThePageAndTheMCPDoor(t *testing.T) {
	mcpMachine(t)
	addr := addrOf(detached(t))
	own, err := linkRun(t, app, addr)
	if err != nil {
		t.Fatal(err)
	}
	token := tokenIn(strings.Split(own, "\n")[1][len("  URL:             "):])
	want := "Page\n  URL:             https://board.example.com/?token=" + token + "\n  Sign in:         the token is in the link\n" +
		"MCP\n  URL:             https://board.example.com/mcp\n  Request header:  Authorization: Bearer " + token + "\n  Sign in:         none (choose \"No sign in\" in the connector)\n"
	if out, err := linkRun(t, app, addr, "--base", "https://board.example.com/"); err != nil || out != want {
		t.Fatalf("table %q, %v", out, err)
	}
	if !strings.Contains(own, "URL:             http://"+addr+"/mcp\n") {
		t.Errorf("without --base the MCP URL is the server's own: %q", own)
	}
	out, err := linkRun(t, v3App(), addr, "--base", "https://board.example.com", "-o", "json", "--contract", "v2")
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate(linkV4, []byte(out)); err != nil {
		t.Fatalf("not a v4 link: %v\n%s", err, out)
	}
	var e struct {
		Kind string
		Data struct{ Links []map[string]any }
	}
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatal(err)
	}
	page, door := e.Data.Links[0], e.Data.Links[1]
	if e.Kind != serve.LinkKind || len(e.Data.Links) != 2 || page["name"] != "page" || page["url"] != "https://board.example.com/?token="+token || page["signIn"].(map[string]any)["how"] != "link" ||
		door["name"] != "mcp" || door["url"] != "https://board.example.com/mcp" || door["signIn"].(map[string]any)["how"] != "header" || door["signIn"].(map[string]any)["header"] != "Authorization: Bearer "+token {
		t.Fatalf("links %v", e.Data.Links)
	}
	// The released contract still answers the page's link alone.
	if e := answer(t, linkSchema, "server", "link", addr); e.Data.(map[string]any)["url"] == nil {
		t.Fatalf("v1 %v", e.Data)
	}
}

// While a license or the trial does not name mcp, or a switch holds it off, the MCP door says so and gives neither address nor token.
func TestServersLinkSaysWhyTheMCPDoorIsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		marker        func() string
		block, closed string
	}{
		"locked":   {mcpLocked, "MCP\n  Locked:          needs the enterprise feature mcp (license or trial)\n", "locked"},
		"mode":     {mcpModeLocked, "MCP\n  Locked:          locked by mode: no switch opens the feature mcp\n", "locked"},
		"env":      {mcpEnvOff, "MCP\n  Closed:          switched off on this machine (" + app.FeatureOffVariable("mcp") + "=true)\n", "closed"},
		"switched": {mcpSwitchedOff, "MCP\n  Closed:          switched off: `e-designer feature enable mcp` switches it on\n", "closed"},
	} {
		t.Run(name, func(t *testing.T) {
			mcpMachine(t)
			addr := addrOf(detached(t))
			if err := writeFile(tc.marker()); err != nil {
				t.Fatal(err)
			}
			out, err := linkRun(t, app, addr)
			if err != nil || !strings.HasSuffix(out, tc.block) || strings.Count(out, "token=") != 1 || strings.Contains(out, "Bearer") || strings.Contains(out, "/mcp") {
				t.Fatalf("table %q, %v", out, err)
			}
			out, err = linkRun(t, v3App(), addr, "-o", "json", "--contract", "v2")
			if err != nil {
				t.Fatal(err)
			}
			if err := contracts.Validate(linkV4, []byte(out)); err != nil {
				t.Fatalf("not a v4 link: %v\n%s", err, out)
			}
			var e struct {
				Data struct{ Links []map[string]any }
			}
			_ = json.Unmarshal([]byte(out), &e)
			door := e.Data.Links[1]
			want := map[string]any{"name": "mcp", "locked": "feature_locked"}
			if tc.closed == "closed" {
				want = map[string]any{"name": "mcp", "closed": "feature_off"}
			}
			if len(door) != len(want) || door["name"] != "mcp" || door["locked"] != want["locked"] || door["closed"] != want["closed"] {
				t.Fatalf("door %v", door)
			}
		})
	}
}

// A link that would send the token unencrypted is refused whatever the state of mcp: no link and no token, as any command refuses.
func TestServersLinkRefusesAnUnencryptedLink(t *testing.T) {
	mcpMachine(t)
	addr := addrOf(detached(t))
	const msg = "--base must be https, or http on this machine only (127.0.0.1, localhost, ::1): the token would travel unencrypted"
	for _, args := range [][]string{{addr, "--base", "http://127.0.0.2:8080"}, {addr, "--base", "http://board.example.com"}, {addr, "--base", "http://192.168.1.5:8080"}, {"192.168.1.5:7480"}} {
		out, err := linkRun(t, app, args...)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Detail != msg || out != "" {
			t.Errorf("%v: %q, %v", args, out, err)
		}
		// With -o json it is no Link: the refusal is the one every refused command gives, and nothing is printed.
		out, err = linkRun(t, v3App(), append(args, "-o", "json", "--contract", "v2")...)
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || out != "" {
			t.Errorf("%v json: %q, %v", args, out, err)
		}
	}
	for _, args := range [][]string{{"[::1]:7480"}, {addr, "--base", "http://[::1]:8080"}, {addr, "--base", "http://localhost:8080"}} {
		if out, err := linkRun(t, app, args...); err != nil || !strings.Contains(out, "/mcp") {
			t.Errorf("%v: %q, %v", args, out, err)
		}
	}
}

// An app whose site cannot be opened still gives the page's link, and the MCP door says it cannot tell.
func TestServersLinkGivesThePageWhenTheSiteCannotBeOpened(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	broken := func(*cobra.Command) (serve.Site, error) {
		return serve.Site{}, errors.New("no project here\nsecond line")
	}
	out, err := linkRunWith(t, app, broken, addr)
	page, door, _ := strings.Cut(out, "MCP\n")
	if err != nil || !strings.Contains(page, "Page\n  URL:             http://"+addr+"/?token=") || door != "  Unknown:         the feature list could not be read (no project here)\n" {
		t.Fatalf("table %q, %v", out, err)
	}
	out, err = linkRunWith(t, v3App(), broken, addr, "-o", "json", "--contract", "v2")
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate(linkV4, []byte(out)); err != nil {
		t.Fatalf("not a v4 link: %v\n%s", err, out)
	}
	var e struct {
		Data struct{ Links []map[string]any }
	}
	_ = json.Unmarshal([]byte(out), &e)
	if d := e.Data.Links[1]; len(d) != 2 || d["name"] != "mcp" || d["unknown"] != "feature_list_unreadable" {
		t.Fatalf("door %v", d)
	}
}
