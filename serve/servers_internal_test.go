package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
)

// A server on every address is reached at loopback, IPv4 first; any other address as it is written.
func TestAtLoopback(t *testing.T) {
	for addr, want := range map[string][]string{
		"0.0.0.0:7799":   {"127.0.0.1:7799", "[::1]:7799"},
		"[::]:7799":      {"127.0.0.1:7799", "[::1]:7799"},
		":7799":          {"127.0.0.1:7799", "[::1]:7799"},
		"127.0.0.1:7799": {"127.0.0.1:7799"},
		"[::1]:7799":     {"[::1]:7799"},
		"board:7799":     {"board:7799"},
		"not an address": {"not an address"},
	} {
		if got := atLoopback(addr); !slices.Equal(got, want) {
			t.Errorf("atLoopback(%q) = %v, want %v", addr, got, want)
		}
	}
}

// dialing answers each address with its error, as the machine would.
func dialing(t *testing.T, answers map[string]error) {
	t.Helper()
	was := dial
	dial = func(_, addr string, _ time.Duration) (net.Conn, error) {
		err, ok := answers[addr]
		if !ok {
			return nil, fmt.Errorf("asked %s, which the test did not expect", addr)
		}
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", err)}
	}
	t.Cleanup(func() { dial = was })
}

// With IPv6 off, [::1] cannot be reached at all; with IPv4 refusing, nothing listens, so the record is gone, and stop and serve --detach see it so.
func TestAnEveryAddressServerIsGoneWhenIPv6IsOffAndIPv4Refuses(t *testing.T) {
	dialing(t, map[string]error{"127.0.0.1:7799": syscall.ECONNREFUSED, "[::1]:7799": familyUnreachable[0]})
	if p := (App{ID: "designer"}).probe("[::]:7799", 10*time.Millisecond); !p.refused {
		t.Fatalf("got %+v", p)
	}
}

// A place that neither refuses nor is out of reach, such as one that times out, may hold a server, so the record stays.
func TestAnEveryAddressServerIsKeptWhileOnePlaceMayHoldIt(t *testing.T) {
	timedOut := errors.New("i/o timeout")
	dialing(t, map[string]error{"127.0.0.1:7799": syscall.ECONNREFUSED, "[::1]:7799": timedOut})
	if p := (App{ID: "designer"}).probe("0.0.0.0:7799", 10*time.Millisecond); p.refused {
		t.Fatalf("got %+v", p)
	}
}

// A server on one address that dropped off the network, Wi-Fi gone or DHCP took it back, is not proven gone: its record stays, so stop still finds its pid.
func TestAServerOnAnAddressOffTheNetworkIsKept(t *testing.T) {
	for _, errno := range familyUnreachable {
		dialing(t, map[string]error{"192.168.1.5:7799": errno})
		if p := (App{ID: "designer"}).probe("192.168.1.5:7799", 10*time.Millisecond); p.refused {
			t.Fatalf("%v: got %+v", errno, p)
		}
	}
}

// Every loopback out of reach, with no refusal, proves nothing either.
func TestAnEveryAddressServerIsKeptWhenNoLoopbackRefuses(t *testing.T) {
	dialing(t, map[string]error{"127.0.0.1:7799": syscall.ENETUNREACH, "[::1]:7799": familyUnreachable[0]})
	if p := (App{ID: "designer"}).probe("[::]:7799", 10*time.Millisecond); p.refused {
		t.Fatalf("got %+v", p)
	}
}

// A terminal's open line and a table's hint never give a link, or name a command, that would send the token unencrypted: an address other machines reach gets the reason and `server link --base https://<address>`; this machine's own gets its link, or the command with its address.
func TestOpenHintsHoldTheSameRuleAsServerLink(t *testing.T) {
	a := App{ID: "designer", Command: "e-designer"}
	if got := a.openHint("127.0.0.1:7480", "s3cr3t"); got != "http://127.0.0.1:7480/?token=s3cr3t" {
		t.Errorf("loopback: %q", got)
	}
	if got := a.linkCommandFor("[::1]:7480"); got != "`e-designer server link [::1]:7480`" {
		t.Errorf("::1: %q", got)
	}
	for _, addr := range []string{"192.168.1.5:7480", "board.example.com:7480"} {
		hint, cmd := a.openHint(addr, "s3cr3t"), a.linkCommandFor(addr)
		if strings.Contains(hint, "s3cr3t") || strings.Contains(hint, "http://") || !strings.Contains(hint, "unencrypted") || !strings.Contains(hint, "server link --base https://<address>") {
			t.Errorf("%s: %q", addr, hint)
		}
		if cmd != "`e-designer server link --base https://<address>`" {
			t.Errorf("%s: %q", addr, cmd)
		}
	}
}

// A running server on an address other machines reach gets no link from server token renew, only a line saying why; the answer is the app's address, as with no server.
func TestRenewGivesNoLinkToAServerOnANetworkAddress(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := App{ID: "designer", Command: "e-designer", Version: "5.0.0", Contracts: []Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}, Addr: "127.0.0.1:7480"}
	dir, err := a.serversDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.save(dir, record{APIVersion: recordAPIVersion(), Kind: recordKind, Metadata: recordMetadata{App: "designer", Addr: "192.168.1.5:7480", PID: os.Getpid()}}); err != nil {
		t.Fatal(err)
	}
	// It does not answer this machine's probe yet does not refuse, so its record is kept as a running server's.
	dialing(t, map[string]error{"192.168.1.5:7480": syscall.ETIMEDOUT})
	open := func(*cobra.Command) (Site, error) { return Site{}, nil }
	execute := func(c *cobra.Command, args ...string) string {
		var out bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&out)
		c.SetArgs(args)
		if err := c.Execute(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out.String())
		}
		return out.String()
	}
	renew := func(args ...string) string {
		return execute(a.renewCommand(open, func(*cobra.Command, ask.Action) error { return nil }), append([]string{"--yes"}, args...)...)
	}
	lines := strings.Split(strings.TrimSuffix(renew(), "\n"), "\n")
	if len(lines) != 5 || lines[0] != "Page" || !strings.HasPrefix(lines[1], "  URL:             http://127.0.0.1:7480/?token=") || lines[3] != a.noLink("192.168.1.5:7480") || !strings.HasPrefix(lines[4], "no running server is reachable by a link") {
		t.Fatalf("text %q", lines)
	}
	var e struct{ Data map[string]any }
	if err := json.Unmarshal([]byte(renew("-o", "json", "--contract", "v1")), &e); err != nil {
		t.Fatal(err)
	}
	if url, _ := e.Data["url"].(string); len(e.Data) != 1 || !strings.HasPrefix(url, "http://127.0.0.1:7480/?token=") {
		t.Fatalf("data %v, want the app's address alone", e.Data)
	}
	// In the next contract, item by item what server link answers for the app's address.
	var renewed, linked struct {
		Data struct{ Links []map[string]any }
	}
	if err := json.Unmarshal([]byte(renew("-o", "json", "--contract", "v2")), &renewed); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(execute(a.linkCommand(open), a.Addr, "-o", "json", "--contract", "v2")), &linked); err != nil {
		t.Fatal(err)
	}
	if len(renewed.Data.Links) == 0 || fmt.Sprint(renewed.Data.Links) != fmt.Sprint(linked.Data.Links) {
		t.Fatalf("renew %v, server link %v", renewed.Data.Links, linked.Data.Links)
	}
}

// Running servers are linked by host, then by port as a number, the one on the app's own address first; one on every address is linked at loopback.
func TestRenewOrdersServersByHostThenPortNumber(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := App{ID: "designer", Command: "e-designer", Addr: "127.0.0.1:7480"}
	dir, err := a.serversDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"127.0.0.1:10000", "127.0.0.1:5380", "0.0.0.0:9000"} {
		if err := a.save(dir, record{APIVersion: recordAPIVersion(), Kind: recordKind, Metadata: recordMetadata{App: "designer", Addr: addr, PID: os.Getpid()}}); err != nil {
			t.Fatal(err)
		}
	}
	// None answers this machine's probe, yet none refuses, so every record is kept as a running server's.
	dialing(t, map[string]error{"127.0.0.1:10000": syscall.ETIMEDOUT, "127.0.0.1:5380": syscall.ETIMEDOUT, "127.0.0.1:9000": syscall.ETIMEDOUT, "[::1]:9000": syscall.ETIMEDOUT})
	for addr, want := range map[string][]string{
		"127.0.0.1:7480":  {"http://127.0.0.1:5380", "http://127.0.0.1:9000", "http://127.0.0.1:10000"},
		"127.0.0.1:10000": {"http://127.0.0.1:10000", "http://127.0.0.1:5380", "http://127.0.0.1:9000"},
	} {
		a.Addr = addr
		starts, notes, err := a.liveStarts(dir, "")
		if err != nil || !slices.Equal(starts, want) || len(notes) != 0 {
			t.Errorf("app on %s: starts %v, notes %v, %v; want %v", addr, starts, notes, err, want)
		}
	}
}
