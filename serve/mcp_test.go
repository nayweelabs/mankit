package serve_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// mcpChild marks this test binary started again as the app of the MCP tests: as mcp itself, and as each command a tool runs.
const mcpChild = "MCP_TEST_CHILD"

// greetingFile is where greeting set writes, so the test sees the change a tool made.
func greetingFile() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "greeting") }

// mcpSite names a command on every route: a read, a change, a delete this machine makes CLI only in the test, a read that fails, and a feature's read while its feature is off.
func mcpSite() serve.Site {
	h := func(w http.ResponseWriter, r *http.Request) {}
	list := features.New([]features.Feature{{ID: "hear", Title: "Hear", Covers: "changes"}}, features.Store{
		Off:  func() ([]string, error) { return []string{"hear"}, nil },
		Keep: func(string, bool) error { return nil },
	})
	if err := list.Attach("hear", &commanded{}); err != nil {
		panic(err)
	}
	return serve.Site{Name: "shop", Features: list, Routes: []serve.Route{
		{Pattern: "GET /api/greeting", Command: "greeting show", Handler: h},
		{Pattern: "POST /api/greeting", Command: "greeting set", Action: ask.Action{Type: ask.Edit}, Handler: h},
		{Pattern: "DELETE /api/greeting", Command: "greeting remove", Action: ask.Action{Type: ask.Delete}, Handler: h},
		{Pattern: "GET /api/greeting/broken", Command: "greeting fail", Handler: h},
	}}
}

// mcpRoot is the app of the MCP tests: serve's commands, and the commands its routes name, as a real app's tree has them.
func mcpRoot() *cobra.Command {
	r := root(func(*cobra.Command) (serve.Site, error) { return mcpSite(), nil })
	thing := &cobra.Command{Use: "greeting", Short: "The greeting"}

	show := &cobra.Command{Use: "show", Short: "Show the greeting", Args: cobra.NoArgs}
	showOut := app.Printer(show)
	var loud bool
	show.Flags().BoolVar(&loud, "loud", false, "in capitals")
	show.RunE = func(cmd *cobra.Command, _ []string) error {
		text := "hello"
		if b, err := os.ReadFile(greetingFile()); err == nil {
			text = string(b)
		}
		if loud {
			text = strings.ToUpper(text)
		}
		return showOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: text}, func(w io.Writer) { fmt.Fprintln(w, text) })
	}

	set := &cobra.Command{Use: "set <text>", Short: "Change the greeting", Args: cobra.ExactArgs(1)}
	setOut := app.Printer(set)
	var times int
	set.Flags().IntVar(&times, "times", 1, "how many times to say it")
	ask.Flag(set)
	set.RunE = func(cmd *cobra.Command, args []string) error {
		if _, err := ask.Change(cmd, ask.Action{Type: ask.Edit, What: "change the greeting"}, ask.YesNo); err != nil {
			return err
		}
		text := strings.TrimSpace(strings.Repeat(args[0]+" ", times))
		if err := os.WriteFile(greetingFile(), []byte(text), 0o600); err != nil {
			return err
		}
		return setOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: text}, func(w io.Writer) { fmt.Fprintln(w, text) })
	}

	remove := &cobra.Command{Use: "remove", Short: "Remove the greeting", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return os.Remove(greetingFile()) }}
	ask.Flag(remove)

	fail := &cobra.Command{Use: "fail", Short: "Fail as a missing greeting", Args: cobra.NoArgs}
	app.Printer(fail)
	fail.RunE = func(cmd *cobra.Command, _ []string) error {
		err := problem.Fail(problem.TypeNotFound, "", "no greeting is here")
		contract, _ := app.Contract("")
		if encErr := serve.Encode(cmd.OutOrStdout(), app.Failure("shop", contract, err)); encErr != nil {
			return encErr
		}
		return helpout.Printed{Err: err}
	}

	heard := &cobra.Command{Use: "heard", Short: "What was heard"}
	heard.AddCommand(&cobra.Command{Use: "show", Short: "Show what was heard", RunE: func(*cobra.Command, []string) error { return nil }})
	thing.AddCommand(show, set, remove, fail)
	r.AddCommand(thing, heard)
	return r
}

// runMCPChild runs the app as this process was started, when it was started as one; it never returns then.
func runMCPChild() {
	if os.Getenv(mcpChild) != "1" {
		return
	}
	code, err := helpout.Execute(context.Background(), mcpRoot())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

// mcpSession starts `e-designer mcp` as an assistant app does, over its standard input and output, and connects to it.
func mcpSession(t *testing.T) *mcp.ClientSession {
	t.Helper()
	machine(t)
	t.Setenv(mcpChild, "1")
	t.Setenv("NW_E_DESIGNER_COMMAND_GREETING_REMOVE_CLI_ONLY", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: exec.Command(os.Args[0], "mcp")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

// call calls tool with in and gives its result and the envelope it carries.
func callTool(t *testing.T, s *mcp.ClientSession, tool string, in map[string]any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("content %v", res.Content)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content %T", res.Content[0])
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(text.Text), &env); err != nil {
		t.Fatalf("%v: %s", err, text.Text)
	}
	return res, env
}

// A round trip over standard input and output: the tools are the commands the HTTP door serves, minus the CLI-only one and the one whose feature is off, each with its input from its flags and words.
func TestMCPListsTheServedCommandsAsTools(t *testing.T) {
	s := mcpSession(t)
	if got := s.InitializeResult().ServerInfo.Name; got != "e-designer" {
		t.Fatalf("server %q", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	var names []string
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	if got := strings.Join(names, ","); got != "greeting_fail,greeting_set,greeting_show" {
		t.Fatalf("tools %s", got)
	}
	show, set := tools["greeting_show"], tools["greeting_set"]
	if !show.Annotations.ReadOnlyHint || !strings.Contains(show.Description, "Changes nothing.") {
		t.Fatalf("show %+v %q", show.Annotations, show.Description)
	}
	if set.Annotations.ReadOnlyHint || set.Annotations.DestructiveHint == nil || *set.Annotations.DestructiveHint || !strings.Contains(set.Description, "Changes data:") {
		t.Fatalf("set %+v %q", set.Annotations, set.Description)
	}
	schema, _ := json.Marshal(set.InputSchema)
	var in struct {
		Type       string                    `json:"type"`
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(schema, &in); err != nil {
		t.Fatal(err)
	}
	var props []string
	for name := range in.Properties {
		props = append(props, name)
	}
	slices.Sort(props)
	// No -o, --contract, --yes or help: mcp gives the first two, the person's yes the third.
	if got := strings.Join(props, ","); in.Type != "object" || got != "args,times" {
		t.Fatalf("schema %s", schema)
	}
	if in.Properties["times"]["type"] != "integer" || in.Properties["times"]["default"] != 1.0 || in.Properties["args"]["type"] != "array" {
		t.Fatalf("schema %s", schema)
	}
	showSchema, _ := json.Marshal(show.InputSchema)
	if !strings.Contains(string(showSchema), `"loud":{"default":false,"description":"in capitals","type":"boolean"}`) || strings.Contains(string(showSchema), `"args"`) {
		t.Fatalf("show schema %s", showSchema)
	}
}

// A read answers with the command's -o json answer; a change runs with --yes, as the person's yes in the assistant app, and the next read sees it.
func TestMCPCallsAReadAndAChange(t *testing.T) {
	s := mcpSession(t)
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
	_, env = callTool(t, s, "greeting_show", map[string]any{"loud": true})
	if env["data"].(map[string]any)["text"] != "HI HI" {
		t.Fatalf("show %v", env)
	}
}

// A command that fails is a tool error carrying its answer, whose errors say why; an input the command does not take, and a wrong count of words, are refused as the CLI refuses them.
func TestMCPAnswersAFailureAsAToolError(t *testing.T) {
	s := mcpSession(t)
	res, env := callTool(t, s, "greeting_fail", nil)
	if !res.IsError || env["kind"] != "Error" || !strings.Contains(fmt.Sprint(env["errors"]), "no greeting is here") {
		t.Fatalf("fail %v %v", res.IsError, env)
	}
	res, env = callTool(t, s, "greeting_set", map[string]any{"args": []string{"hi"}, "yes": false})
	if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), "takes no yes") {
		t.Fatalf("yes %v %v", res.IsError, env)
	}
	res, env = callTool(t, s, "greeting_set", map[string]any{"args": []string{"a", "b"}})
	if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), "refused") {
		t.Fatalf("count %v %v", res.IsError, env)
	}
	if _, err := os.Stat(greetingFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused call changed the greeting: %v", err)
	}
}
