package serve_test

import (
	"bytes"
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

// The server link command: the link that opens a server's page.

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
	out, err := run(t, "server", "link", addr)
	if err != nil || strings.TrimSpace(out) != link {
		t.Fatalf("table %q, %v", out, err)
	}
}

func TestServersLinkStartsAtTheBaseGiven(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	own := answer(t, linkSchema, "server", "link", addr).Data.(map[string]any)["url"].(string)
	_, query, _ := strings.Cut(own, "/?")
	for _, base := range []string{"https://board.example.com", "https://board.example.com/", "http://board.example.com:8080"} {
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
	if out, err := run(t, "server", "link", "--base", "https://board.example.com:65535"); err != nil || !strings.HasPrefix(out, "https://board.example.com:65535/?token=") {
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

// --mcp prints what Claude's custom connector dialog asks for: the URL ending in /mcp, the Authorization header, and "No sign in".
func TestServersLinkMCPPrintsTheConnectorValues(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	own := answer(t, linkSchema, "server", "link", addr).Data.(map[string]any)["url"].(string)
	_, token, _ := strings.Cut(own, "?token=")
	table, err := run(t, "server", "link", addr, "--mcp")
	want := "URL: http://" + addr + "/mcp\nRequest header: Authorization: Bearer " + token + "\nAuthentication: No sign in\n"
	if err != nil || table != want {
		t.Fatalf("local %q, %v", table, err)
	}
	table, err = run(t, "server", "link", addr, "--mcp", "--base", "https://tunnel.example.com/")
	want = "URL: https://tunnel.example.com/mcp\nRequest header: Authorization: Bearer " + token + "\nAuthentication: No sign in\n"
	if err != nil || table != want {
		t.Fatalf("base %q, %v", table, err)
	}
	// The released contract answers the values as they are; envelope v3 answers mankit/v4's connector.
	e := answer(t, "", "server", "link", addr, "--mcp", "--base", "https://tunnel.example.com")
	data := e.Data.(map[string]any)
	v3 := app
	v3.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}
	cmds, err := v3.Commands(func(*cobra.Command) (serve.Site, error) { return site(nil), nil }, func(*cobra.Command, ask.Action) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	r.AddCommand(cmds...)
	var out bytes.Buffer
	r.SetOut(&out)
	r.SetArgs([]string{"server", "link", addr, "--mcp", "--base", "https://tunnel.example.com", "--contract", "v2", "-o", "json"})
	if err := r.Execute(); err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v4/connector.schema.json", out.Bytes()); err != nil {
		t.Fatalf("not a v4 connector: %v\n%s", err, out.String())
	}
	if e.Kind != serve.ConnectorKind || data["url"] != "https://tunnel.example.com/mcp" || data["header"] != "Authorization: Bearer "+token || data["authentication"] != "No sign in" {
		t.Fatalf("json %v %v", e.Kind, data)
	}
	if e := answer(t, "", "server", "link", addr, "--mcp", "--base", "http://localhost:8080"); e.Data.(map[string]any)["url"] != "http://localhost:8080/mcp" {
		t.Fatalf("localhost %v", e.Data)
	}
}

// --mcp refuses a base that would send the token in the clear, and never repeats it.
func TestServersLinkMCPRefusesAPlainHTTPBase(t *testing.T) {
	machine(t)
	addr := addrOf(detached(t))
	for _, base := range []string{"http://tunnel.example.com", "http://192.168.1.5:8080"} {
		out, err := run(t, "server", "link", addr, "--mcp", "--base", base)
		if err == nil || !strings.Contains(err.Error(), "https://") || strings.Contains(out, "Bearer") {
			t.Errorf("--base %s: %q, %v", base, out, err)
		}
	}
}

// With no --base the URL is the server's own address, and the same loopback rule holds: a LAN address would send the token in the clear, and ::1 is this machine.
func TestServersLinkMCPChecksTheOwnAddressToo(t *testing.T) {
	machine(t)
	detached(t)
	out, err := run(t, "server", "link", "192.168.1.5:7480", "--mcp")
	if err == nil || !strings.Contains(err.Error(), "https://") || strings.Contains(out, "Bearer") {
		t.Errorf("LAN address: %q, %v", out, err)
	}
	for _, args := range [][]string{{"[::1]:7480"}, {"7480", "--base", "http://[::1]:8080"}, {"127.0.0.1:7480", "--base", "http://127.0.0.1:8080"}} {
		if out, err := run(t, append([]string{"server", "link", "--mcp"}, args...)...); err != nil || !strings.Contains(out, "/mcp") {
			t.Errorf("%v: %q, %v", args, out, err)
		}
	}
}
