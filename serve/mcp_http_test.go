package serve_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/serve"
)

// mcpServe runs `e-designer serve` with flags on the app of the MCP tests, in this process, and gives its address and token; mcpMachine comes first.
func mcpServe(t *testing.T, flags ...string) (addr, token string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuffer{}
	r := mcpRoot()
	r.SetOut(out)
	r.SetErr(out)
	r.SetArgs(append([]string{"serve", "--addr", "127.0.0.1:0"}, flags...))
	done := make(chan error, 1)
	go func() { done <- r.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	deadline := time.Now().Add(30 * time.Second)
	for addr == "" && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		addr = servingAt(out.String())
	}
	if addr == "" {
		t.Fatalf("serve did not start:\n%s", out.String())
	}
	link, err := url.Parse(answer(t, "", "server", "link", addr).Data.(map[string]any)["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	return addr, link.Query().Get("token")
}

// bearing sends token on every request as Authorization: Bearer, as a custom connector sends its request header.
type bearing struct{ token string }

func (b bearing) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// mcpRemote connects to the server's /mcp with token, as a remote assistant does.
func mcpRemote(t *testing.T, addr, token string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", HTTPClient: &http.Client{Transport: bearing{token}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// initialize posts an MCP initialize to target, /mcp of a server, with Host host and token, when given, and gives the status and body.
func initialize(t *testing.T, target, host, token string) (int, string) {
	t.Helper()
	return initializeOver(t, target, host, token, "")
}

// initializeOver is initialize with X-Forwarded-Proto proto, when given, as a tunnel in front of the server sends it.
func initializeOver(t *testing.T, target, host, token, proto string) (int, string) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if host != "" {
		req.Host = host
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if proto != "" {
		req.Header.Set("X-Forwarded-Proto", proto)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func toolNamesOf(t *testing.T, s *mcp.ClientSession) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

// A round trip over HTTP: /mcp gives the tools mcp gives, a read answers with the command's -o json answer, and a change runs with --yes, the token being the guard.
func TestMCPOverHTTPCallsAReadAndAChange(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	if got := s.InitializeResult().ServerInfo.Name; got != "e-designer" {
		t.Fatalf("server %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Name == "greeting_set" && !strings.Contains(tool.Description, "only the holder of the server's token can call it") {
			t.Fatalf("set says %q", tool.Description)
		}
	}
	slices.Sort(names)
	if got := strings.Join(names, ","); got != "greeting_check,greeting_export,greeting_fail,greeting_load,greeting_remove,greeting_set,greeting_show,greeting_slow,heard_show" {
		t.Fatalf("tools %s", got)
	}
	res, env := callTool(t, s, "greeting_show", nil)
	if res.IsError || env["kind"] != "Greeting" || env["apiVersion"] != apiVersion || env["data"].(map[string]any)["text"] != "hello" {
		t.Fatalf("show %v %v", res.IsError, env)
	}
	res, env = callTool(t, s, "greeting_set", map[string]any{"args": []string{"hi"}, "times": 2})
	if res.IsError || env["data"].(map[string]any)["text"] != "hi hi" {
		t.Fatalf("set %v %v", res.IsError, env)
	}
	if b, err := os.ReadFile(greetingFile()); err != nil || string(b) != "hi hi" {
		t.Fatalf("file %q %v", b, err)
	}
	// Each request builds its tools again: a feature switched off is gone from the next list.
	if err := os.WriteFile(hearOff(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toolNamesOf(t, s), ","); got != "greeting_check,greeting_export,greeting_fail,greeting_load,greeting_remove,greeting_set,greeting_show,greeting_slow" {
		t.Fatalf("tools after hear went off %s", got)
	}
}

// The app's flags given to serve go to every command a tool runs, and no tool takes them; serve's own, such as --addr, go to none.
func TestMCPOverHTTPGivesServesFlags(t *testing.T) {
	mcpMachine(t)
	place := filepath.Join(t.TempDir(), "elsewhere")
	addr, token := mcpServe(t, "--place", place)
	s := mcpRemote(t, addr, token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if schema, _ := json.Marshal(tool.InputSchema); strings.Contains(string(schema), `"place"`) || strings.Contains(string(schema), `"addr"`) {
			t.Fatalf("%s takes a flag given to serve: %s", tool.Name, schema)
		}
	}
	if res, env := callTool(t, s, "greeting_set", map[string]any{"args": []string{"hi"}}); res.IsError {
		t.Fatalf("set %v", env)
	}
	if b, err := os.ReadFile(place); err != nil || string(b) != "hi" {
		t.Fatalf("place %q %v", b, err)
	}
}

// /mcp is behind the server's token, as the API is: without it, or with another, it is refused before anything runs, and the token is taken from the header only.
func TestMCPOverHTTPNeedsTheToken(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	for name, given := range map[string]string{"none": "", "wrong": "not-the-token"} {
		if status, body := initialize(t, "http://"+addr+"/mcp", "", given); status != http.StatusUnauthorized || !strings.Contains(body, "token") {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	if status, body := initialize(t, "http://"+addr+"/mcp?token="+url.QueryEscape(token), "", ""); status != http.StatusUnauthorized {
		t.Errorf("token in the query: %d %s", status, body)
	}
	if status, body := initialize(t, "http://"+addr+"/mcp", "", token); status != http.StatusOK || !strings.Contains(body, `"serverInfo"`) {
		t.Fatalf("with the token: %d %s", status, body)
	}
}

// The guard's Host check holds on /mcp: another name is refused, and a name serve --host gives, such as a tunnel's, is served when the tunnel passes on https.
func TestMCPOverHTTPChecksTheHost(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t, "--host", "tunnel.example")
	if status, body := initialize(t, "http://"+addr+"/mcp", "evil.example", token); status != http.StatusForbidden || !strings.Contains(body, "--host") {
		t.Errorf("another host: %d %s", status, body)
	}
	if status, body := initializeOver(t, "http://"+addr+"/mcp", "tunnel.example", token, "https"); status != http.StatusOK || !strings.Contains(body, `"serverInfo"`) {
		t.Errorf("the tunnel's host: %d %s", status, body)
	}
}

// While the license closes mcp, /mcp refuses every request with feature_locked, as mcp refuses to start, and a call made in a session already open runs nothing.
func TestMCPOverHTTPIsRefusedWhileItsFeatureIsClosed(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	if err := os.WriteFile(mcpLocked(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if status, body := initialize(t, "http://"+addr+"/mcp", "", token); status != http.StatusBadRequest || !strings.Contains(body, features.ReasonLocked) || !strings.Contains(body, "mcp cannot run") {
		t.Errorf("initialize: %d %s", status, body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "greeting_set", Arguments: map[string]any{"args": []string{"hi"}}}); err == nil && !res.IsError {
		t.Fatalf("a call ran while mcp was closed: %+v", res)
	}
	if _, err := os.Stat(greetingFile()); err == nil {
		t.Fatal("a call changed the greeting while mcp was closed")
	}
}

// Over /mcp the commands for the machine itself are no tools, and a call to one is refused with nothing run; on standard input and output they are tools (ADR-S24).
func TestMCPOverHTTPLeavesTheMachineCommandsOut(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	for _, name := range toolNamesOf(t, s) {
		if strings.HasPrefix(name, "machine_") {
			t.Errorf("%s is a tool over /mcp", name)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "machine_set"}); err == nil && !res.IsError {
		t.Fatalf("a machine command ran over /mcp: %+v", res)
	}
	if _, err := os.Stat(machineFile()); err == nil {
		t.Fatal("a call over /mcp changed the machine")
	}
	over := mcpSession(t)
	if got := strings.Join(toolNamesOf(t, over), ","); !strings.Contains(got, "machine_set,machine_show") {
		t.Fatalf("standard input and output gives %s", got)
	}
}

// A command kept off MCP (Route.NoTool) is no tool over /mcp nor standard input and output, and a call to it runs nothing; its route is still served and listed.
func TestMCPLeavesACommandKeptOffMCPOut(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for door, s := range map[string]*mcp.ClientSession{"/mcp": mcpRemote(t, addr, token), "standard input and output": mcpSession(t)} {
		if names := toolNamesOf(t, s); slices.Contains(names, "greeting_migrate") || !slices.Contains(names, "greeting_set") {
			t.Errorf("%s gives %v", door, names)
		}
		if res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "greeting_migrate"}); err == nil && !res.IsError {
			t.Fatalf("a command kept off MCP ran over %s: %+v", door, res)
		}
	}
	if _, err := os.Stat(machineFile()); err == nil {
		t.Fatal("a call to a command kept off MCP ran it")
	}
	h, err := serveHandler(t, v3App(), mcpSite(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, http.MethodGet, serve.CommandsPath, "", nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"greeting migrate"`) {
		t.Fatalf("commands %d: %s", w.Code, w.Body)
	}
}

// Over /mcp a tool that changes data is marked as changing data, and a read as changing nothing.
func TestMCPOverHTTPMarksTheChangingTools(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		changing := tool.Name == "greeting_set" || tool.Name == "greeting_remove" || tool.Name == "greeting_load"
		if tool.Annotations.ReadOnlyHint == changing {
			t.Errorf("%s: ReadOnlyHint %v", tool.Name, tool.Annotations.ReadOnlyHint)
		}
		if changing && (tool.Annotations.DestructiveHint == nil || !strings.Contains(tool.Description, "Changes data:")) {
			t.Errorf("%s not marked as changing data: %+v", tool.Name, tool.Annotations)
		}
	}
}

// The HTTP door serves one folder and takes what a route takes: over /mcp no tool takes a flag of serve's, set or not, nor a CLI-only flag, and a call naming one is refused with nothing written.
func TestMCPOverHTTPReachesNoMoreThanTheRoute(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		schema, _ := json.Marshal(tool.InputSchema)
		for _, flag := range []string{`"place"`, `"file"`, `"filename"`} {
			if strings.Contains(string(schema), flag) {
				t.Errorf("%s takes %s over /mcp: %s", tool.Name, flag, schema)
			}
		}
		if tool.Name == "greeting_set" && !strings.Contains(string(schema), `"times"`) {
			t.Errorf("greeting_set lost the flag its route takes: %s", schema)
		}
	}
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	for tool, in := range map[string]map[string]any{
		"greeting_set":    {"args": []string{"pwned"}, "place": elsewhere},
		"greeting_export": {"file": elsewhere},
	} {
		if res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in}); err == nil && !res.IsError {
			t.Errorf("%s ran with %v over /mcp", tool, in)
		}
	}
	if _, err := os.Stat(elsewhere); err == nil {
		t.Fatal("a call over /mcp wrote a file the route does not take")
	}
	if _, err := os.Stat(greetingFile()); err == nil {
		t.Fatal("a refused call changed the greeting")
	}
}

// On standard input and output a flag that writes is a tool input, and the tool is marked as changing data though its route is a read.
func TestMCPStdioMarksAFlagThatWrites(t *testing.T) {
	mcpMachine(t)
	s := mcpSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name != "greeting_export" {
			continue
		}
		if schema, _ := json.Marshal(tool.InputSchema); !strings.Contains(string(schema), `"file"`) || tool.Annotations.ReadOnlyHint || !strings.Contains(tool.Description, "Changes data:") {
			t.Fatalf("export %s %+v", schema, tool.Annotations)
		}
		return
	}
	t.Fatal("no greeting_export tool")
}

// /mcp takes the token as a header only: the page's cookie is no token.
func TestMCPOverHTTPTakesNoCookie(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	link, _ := url.Parse(answer(t, "", "server", "link", addr).Data.(map[string]any)["url"].(string))
	resp, err := http.Get(link.String())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		cookie = c
	}
	if cookie == nil {
		t.Fatal("the link left no cookie")
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.AddCookie(cookie)
	got, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got.Body.Close()
	if got.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cookie only: %d", got.StatusCode)
	}
	if status, _ := initialize(t, "http://"+addr+"/mcp", "", token); status != http.StatusOK {
		t.Fatalf("header: %d", status)
	}
}

// Past four calls running at once a call is a tool error saying busy, at once; the four held calls answer once released.
func TestMCPOverHTTPLimitsConcurrentCalls(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	const calls = 6
	results := make(chan *mcp.CallToolResult, calls)
	for i := 0; i < calls; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "greeting_slow"})
			if err != nil {
				res = &mcp.CallToolResult{IsError: true}
			}
			results <- res
		}()
	}
	text := func(res *mcp.CallToolResult) string {
		out := ""
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				out += tc.Text
			}
		}
		return out
	}
	// While four are held, only the two past the limit can answer, and each says busy.
	for i := 0; i < calls-4; i++ {
		select {
		case res := <-results:
			if !res.IsError || !strings.Contains(text(res), serve.ReasonBusy) {
				t.Fatalf("a call past the limit answered %v %s", res.IsError, text(res))
			}
		case <-time.After(30 * time.Second):
			t.Fatal("no call past the limit answered busy")
		}
	}
	if err := os.WriteFile(slowRelease(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		select {
		case res := <-results:
			if res.IsError {
				t.Fatalf("a held call failed: %s", text(res))
			}
		case <-time.After(60 * time.Second):
			t.Fatal("a held call did not answer once released")
		}
	}
}

// Over /mcp a word that opens with a dash is refused and nothing runs; on standard input and output it is a word as before.
func TestMCPOverHTTPRefusesADashWord(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	s := mcpRemote(t, addr, token)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: "greeting_set", Arguments: map[string]any{"args": []string{"--place=x"}}}); err == nil && !res.IsError {
		t.Fatalf("a dash word ran over /mcp: %+v", res)
	}
	if _, err := os.Stat(greetingFile()); err == nil {
		t.Fatal("a refused call changed the greeting")
	}
}

// A tool is read-only only if its route is a read and every flag it takes is the route's own: an unmarked flag on standard input and output makes it changing, and over /mcp, which takes none, it stays a read.
func TestMCPReadOnlyNeedsEveryFlagMarked(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	annotations := func(s *mcp.ClientSession, name string) *mcp.ToolAnnotations {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		list, err := s.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			if tool.Name == name {
				return tool.Annotations
			}
		}
		t.Fatalf("no tool %s", name)
		return nil
	}
	if a := annotations(mcpSession(t), "greeting_slow"); a.ReadOnlyHint {
		t.Errorf("stdio: a GET tool with an unmarked flag is read-only: %+v", a)
	}
	if a := annotations(mcpSession(t), "greeting_slow"); a.DestructiveHint == nil || *a.DestructiveHint {
		t.Errorf("stdio: an unmarked flag makes a tool destructive: %+v", a)
	}
	if a := annotations(mcpSession(t), "greeting_export"); a.DestructiveHint == nil || !*a.DestructiveHint {
		t.Errorf("stdio: a flag marked as writing is not destructive: %+v", a)
	}
	// An inherited flag marked WritesFlag counts: heard show is a read of the route, and changing for it.
	if a := annotations(mcpSession(t), "heard_show"); a.ReadOnlyHint {
		t.Errorf("stdio: an inherited writing flag leaves a tool read-only: %+v", a)
	}
	if a := annotations(mcpRemote(t, addr, token), "greeting_slow"); !a.ReadOnlyHint {
		t.Errorf("/mcp: a GET tool that takes no flag is not read-only: %+v", a)
	}
}

// A flag marked TextFlag gives its tool a text on both doors: the command reads it on standard input, as -f - does, so a text reaches it over /mcp, where the flag that names a file does not.
func TestMCPGivesATextToAFlagMarkedTextFlag(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	for door, s := range map[string]*mcp.ClientSession{"stdio": mcpSession(t), "/mcp": mcpRemote(t, addr, token)} {
		schema := inputSchemaOf(t, s, "greeting_check")
		if !strings.Contains(schema, `"text":{"description":"the text to read`) || !strings.Contains(schema, `"type":"string"`) {
			t.Errorf("%s: check takes no text: %s", door, schema)
		}
		if takesFrom := strings.Contains(schema, `"from":`); takesFrom != (door == "stdio") {
			t.Errorf("%s: check takes from %v: %s", door, takesFrom, schema)
		}
		res, env := callTool(t, s, "greeting_check", map[string]any{"text": "hi there\nsecond line"})
		if res.IsError || env["data"].(map[string]any)["text"] != "hi there\nsecond line" {
			t.Errorf("%s: check of a text %v %v", door, res.IsError, env)
		}
	}
}

// A text and the flag it stands in for are one input: a call giving both is refused as wrong_args on both doors, and runs nothing.
func TestMCPRefusesATextWithItsFlag(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	from := filepath.Join(t.TempDir(), "greeting")
	if err := os.WriteFile(from, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	for door, s := range map[string]*mcp.ClientSession{"stdio": mcpSession(t), "/mcp": mcpRemote(t, addr, token)} {
		res, env := callTool(t, s, "greeting_check", map[string]any{"text": "hi", "from": from})
		errs, _ := env["errors"].([]any)
		if !res.IsError || len(errs) != 1 || errs[0].(map[string]any)["code"] != serve.ReasonWrongArgs {
			t.Errorf("%s: text and from %v %v", door, res.IsError, env)
		}
	}
}

// A command with no flag marked TextFlag is as it was: its tool takes no text, and a call giving one is refused.
func TestMCPGivesNoTextToAnUnmarkedCommand(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	for door, s := range map[string]*mcp.ClientSession{"stdio": mcpSession(t), "/mcp": mcpRemote(t, addr, token)} {
		if schema := inputSchemaOf(t, s, "greeting_show"); strings.Contains(schema, `"text"`) {
			t.Errorf("%s: show takes a text: %s", door, schema)
		}
		res, env := callTool(t, s, "greeting_show", map[string]any{"text": "hi"})
		if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), "takes no text here") {
			t.Errorf("%s: show with a text %v %v", door, res.IsError, env)
		}
	}
}

// inputSchemaOf is the input schema of the tool name, as JSON.
func inputSchemaOf(t *testing.T, s *mcp.ClientSession, name string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name == name {
			b, _ := json.Marshal(tool.InputSchema)
			return string(b)
		}
	}
	t.Fatalf("no tool %s", name)
	return ""
}

// A TextFlag on a writing route, as apply -f is, leaves its tool a changing one on both doors: marked so, run with --yes after the assistant's ask, and the text reaches the command.
func TestMCPATextOnAWritingRouteStaysAChange(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	for door, s := range map[string]*mcp.ClientSession{"stdio": mcpSession(t), "/mcp": mcpRemote(t, addr, token)} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		list, err := s.ListTools(ctx, nil)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			if tool.Name == "greeting_load" && (tool.Annotations.ReadOnlyHint || !strings.Contains(tool.Description, "Changes data:")) {
				t.Errorf("%s: load, a change, is read-only: %+v %q", door, tool.Annotations, tool.Description)
			}
		}
		want := "loaded over " + door
		res, env := callTool(t, s, "greeting_load", map[string]any{"text": want})
		if res.IsError || env["data"].(map[string]any)["text"] != want {
			t.Errorf("%s: load %v %v", door, res.IsError, env)
		}
		if b, err := os.ReadFile(greetingFile()); err != nil || string(b) != want {
			t.Errorf("%s: file %q %v", door, b, err)
		}
	}
}

// A tool's text is its input text: a command with a flag named text beside its TextFlag is the app's wiring mistake, and mcp refuses to start.
func TestMCPRefusesAFlagNamedTextBesideATextFlag(t *testing.T) {
	machine(t)
	list := features.New(nil, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }})
	r := root(func(*cobra.Command) (serve.Site, error) {
		return serve.Site{Name: "shop", Features: list, Routes: []serve.Route{
			{Pattern: "POST /api/note/check", Command: "note check", Reads: true, Handler: func(http.ResponseWriter, *http.Request) {}},
		}}, nil
	})
	check := &cobra.Command{Use: "check", Short: "Check a note", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return nil }}
	check.Flags().String("from", "-", "the note to check, or - for standard input")
	serve.TextFlag(check.Flags().Lookup("from"))
	check.Flags().String("text", "", "a flag that takes the tool input's name")
	note := &cobra.Command{Use: "note", Short: "Notes"}
	note.AddCommand(check)
	r.AddCommand(note)
	r.SetIn(strings.NewReader(""))
	r.SetOut(io.Discard)
	r.SetArgs([]string{"mcp"})
	if err := r.Execute(); err == nil || !strings.Contains(err.Error(), "a flag named text beside its flag marked TextFlag") {
		t.Fatalf("mcp started with a flag named text beside a TextFlag: %v", err)
	}
}

// naming sends the token, and who in the NW-Actor header, on every request, as a client whose HTTP config sets both headers.
type naming struct{ token, who string }

func (n naming) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+n.token)
	r.Header.Set(actor.HeaderName, n.who)
	return http.DefaultTransport.RoundTrip(r)
}

// A tool call over /mcp that names its actor in the NW-Actor header runs its command as that actor, still from the header; one that names none runs as who runs the server.
func TestMCPOverHTTPRunsAsTheActorTheCallNames(t *testing.T) {
	mcpMachine(t)
	addr, token := mcpServe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	named, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", HTTPClient: &http.Client{Transport: naming{token, "dana"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer named.Close()
	ranAs := func() string {
		b, err := os.ReadFile(greetingFile() + ".actor")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if res, env := callTool(t, named, "greeting_set", map[string]any{"args": []string{"hi"}}); res.IsError {
		t.Fatalf("set %v", env)
	}
	if got := ranAs(); got != "dana "+actor.FromHeader {
		t.Fatalf("a call naming dana ran as %q", got)
	}
	if res, env := callTool(t, mcpRemote(t, addr, token), "greeting_set", map[string]any{"args": []string{"hi"}}); res.IsError {
		t.Fatalf("set %v", env)
	}
	if got := ranAs(); strings.HasPrefix(got, "dana ") {
		t.Fatalf("a call naming nobody ran as %q", got)
	}
}

// A logger made before the app's commands, as store makes one, reads the actor for the app: a call naming dana over /mcp still runs as dana from the header.
func TestMCPOverHTTPRunsAsTheActorTheCallNamesAfterAnEarlyLogger(t *testing.T) {
	mcpMachine(t)
	t.Setenv(mcpEarlyLog, "1")
	addr, token := mcpServe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	named, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp", HTTPClient: &http.Client{Transport: naming{token, "dana"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer named.Close()
	if res, env := callTool(t, named, "greeting_set", map[string]any{"args": []string{"hi"}}); res.IsError {
		t.Fatalf("set %v", env)
	}
	if b, err := os.ReadFile(greetingFile() + ".actor"); err != nil || string(b) != "dana "+actor.FromHeader {
		t.Fatalf("a call naming dana ran as %q (%v)", b, err)
	}
}
