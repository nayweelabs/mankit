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

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// mcpChild marks this test binary started again as the app of the MCP tests: as mcp itself, and as each command a tool runs.
const mcpChild = "NW_MANKIT_TEST_MCP_CHILD"

// mcpEarlyLog, set to 1, makes the child make a logger before its commands, as store does when it logs before an app's root is built.
const mcpEarlyLog = "NW_MANKIT_TEST_MCP_EARLY_LOG"

// greetingFile is where greeting set writes, so the test sees the change a tool made.
func greetingFile() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "greeting") }

// hearOff is the file whose being there switches the feature hear off, so a test switches it while mcp runs.
func hearOff() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "hear-off") }

// mcpLocked is the file whose being there makes the license close mcp, so a test ends the license while mcp runs.
func mcpLocked() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "mcp-locked") }

// slowRelease is the file whose being there lets greeting slow answer, so a test holds calls running without a clock.
func slowRelease() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "slow-release") }

// machineFile is where machine set writes, so the test sees whether a tool ran it.
func machineFile() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "machine") }

// mcpEnvOff is the file whose being there makes this machine's variable switch mcp off, and mcpSwitchedOff the one that makes the owner's switch hold it off.
func mcpModeLocked() string  { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "mcp-mode-locked") }
func mcpEnvOff() string      { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "mcp-env-off") }
func mcpSwitchedOff() string { return filepath.Join(os.Getenv("XDG_DATA_HOME"), "mcp-switched-off") }

// writeFile leaves an empty marker file at path.
func writeFile(path string) error { return os.WriteFile(path, nil, 0o600) }

// mcpSite names a command on every route: a read, a change, a delete, a read this machine makes CLI only in the tests, a read that fails, a feature's read, and a read and a change for the machine itself.
func mcpSite() serve.Site {
	h := func(w http.ResponseWriter, r *http.Request) {}
	list := features.New([]features.Feature{{ID: "hear", Title: "Hear", Covers: "changes"}}, features.Store{
		Off: func() ([]string, error) {
			var off []string
			if _, err := os.Stat(hearOff()); err == nil {
				off = append(off, "hear")
			}
			if _, err := os.Stat(mcpSwitchedOff()); err == nil {
				off = append(off, features.MCP.ID)
			}
			return off, nil
		},
		Keep: func(string, bool) error { return nil },
	}, features.Closer{By: features.License, Closed: func() ([]string, error) {
		if _, err := os.Stat(mcpLocked()); err == nil {
			return []string{features.MCP.ID}, nil
		}
		return nil, nil
	}}, features.Closer{By: "mode", Lock: true, Closed: func() ([]string, error) {
		if _, err := os.Stat(mcpModeLocked()); err == nil {
			return []string{features.MCP.ID}, nil
		}
		return nil, nil
	}}, features.Closer{By: features.Env, Closed: func() ([]string, error) {
		if _, err := os.Stat(mcpEnvOff()); err == nil {
			return []string{features.MCP.ID}, nil
		}
		return nil, nil
	}})
	if err := list.Attach("hear", &commanded{}); err != nil {
		panic(err)
	}
	return serve.Site{Name: "shop", Features: list, Routes: []serve.Route{
		{Pattern: "GET /api/greeting", Command: "greeting show", Handler: h},
		{Pattern: "POST /api/greeting", Command: "greeting set", Action: ask.Action{Type: ask.Edit}, Handler: h},
		{Pattern: "DELETE /api/greeting", Command: "greeting remove", Action: ask.Action{Type: ask.Delete}, Handler: h},
		{Pattern: "GET /api/greeting/hidden", Command: "greeting hide", Handler: h},
		{Pattern: "POST /api/greeting/migrate", Command: "greeting migrate", NoTool: true, Action: ask.Action{Type: ask.Edit}, Handler: h},
		{Pattern: "GET /api/greeting/broken", Command: "greeting fail", Handler: h},
		{Pattern: "GET /api/greeting/export", Command: "greeting export", Handler: h},
		{Pattern: "GET /api/greeting/slow", Command: "greeting slow", Handler: h},
		{Pattern: "POST /api/greeting/check", Command: "greeting check", Reads: true, Handler: h},
		{Pattern: "PUT /api/greeting", Command: "greeting load", Action: ask.Action{Type: ask.Edit}, Handler: h},
		{Pattern: "GET /api/machine", Command: "machine show", Machine: true, Handler: h},
		{Pattern: "POST /api/machine", Command: "machine set", Machine: true, Action: ask.Action{Type: ask.Settings}, Handler: h},
	}}
}

// mcpRoot is the app of the MCP tests: serve's commands, and the commands its routes name, as a real app's tree has them.
func mcpRoot() *cobra.Command {
	r := root(func(*cobra.Command) (serve.Site, error) { return mcpSite(), nil })
	// --place names where the greeting is, as a folder-based app's flag names where its data is.
	var place string
	r.PersistentFlags().StringVar(&place, "place", "", "the file the greeting is in")
	file := func() string {
		if place != "" {
			return place
		}
		return greetingFile()
	}
	thing := &cobra.Command{Use: "greeting", Short: "The greeting"}

	show := &cobra.Command{Use: "show", Short: "Show the greeting", Args: cobra.NoArgs}
	showOut := app.Printer(show)
	var loud bool
	show.Flags().BoolVar(&loud, "loud", false, "in capitals")
	serve.RemoteFlag(show.Flags().Lookup("loud"))
	show.RunE = func(cmd *cobra.Command, _ []string) error {
		text := "hello"
		if b, err := os.ReadFile(file()); err == nil {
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
	serve.RemoteFlag(set.Flags().Lookup("times"))
	ask.Flag(set)
	set.RunE = func(cmd *cobra.Command, args []string) error {
		if _, err := ask.Change(cmd, ask.Action{Type: ask.Edit, What: "change the greeting"}, ask.YesNo); err != nil {
			return err
		}
		text := strings.TrimSpace(strings.Repeat(args[0]+" ", times))
		if err := os.WriteFile(file(), []byte(text), 0o600); err != nil {
			return err
		}
		// Who set it, so a test sees the actor the command ran as.
		if err := os.WriteFile(greetingFile()+".actor", []byte(actor.Who().Name+" "+actor.Who().Source), 0o600); err != nil {
			return err
		}
		return setOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: text}, func(w io.Writer) { fmt.Fprintln(w, text) })
	}

	remove := &cobra.Command{Use: "remove", Short: "Remove the greeting", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return os.Remove(file()) }}
	ask.Flag(remove)
	hide := &cobra.Command{Use: "hide", Short: "Never a tool: CLI only in the tests", RunE: func(*cobra.Command, []string) error { return nil }}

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
	// A flag heard show inherits, and that writes: it counts as one of the tool's own.
	heard.PersistentFlags().String("log", "", "write what was heard to this file")
	serve.WritesFlag(heard.PersistentFlags().Lookup("log"))
	heard.AddCommand(&cobra.Command{Use: "show", Short: "Show what was heard", RunE: func(*cobra.Command, []string) error { return nil }})
	// export reads the greeting, and writes it to --file when given: a flag of the CLI the HTTP route does not take. --filename only names a file to read, and is no more the route's.
	var file2, filename string
	export := &cobra.Command{Use: "export", Short: "Export the greeting", Args: cobra.NoArgs}
	exportOut := app.Printer(export)
	export.Flags().StringVar(&file2, "file", "", "write the greeting to this file")
	serve.WritesFlag(export.Flags().Lookup("file"))
	export.Flags().StringVar(&filename, "filename", "", "read the greeting from this file")
	export.RunE = func(cmd *cobra.Command, _ []string) error {
		if file2 != "" {
			if err := os.WriteFile(file2, []byte("exported"), 0o600); err != nil {
				return err
			}
		}
		return exportOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: "exported"}, func(w io.Writer) { fmt.Fprintln(w, "exported") })
	}
	slow := &cobra.Command{Use: "slow", Short: "Answer once released", Args: cobra.NoArgs}
	slowOut := app.Printer(slow)
	// An unmarked flag of the CLI: a tool that takes it is never read-only.
	slow.Flags().String("note", "", "a note only the CLI takes")
	slow.RunE = func(cmd *cobra.Command, _ []string) error {
		// Wait for the test to release it: the file's being there.
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(slowRelease()); err == nil {
				break
			}
		}
		return slowOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: "slow"}, func(w io.Writer) { fmt.Fprintln(w, "slow") })
	}
	// check is a POST that only reads: its tool changes nothing on either door, and --from, a file it reads or - for standard input, keeps it so; its answer is the greeting it read.
	check := &cobra.Command{Use: "check", Short: "Check a greeting", Args: cobra.NoArgs}
	var from string
	check.Flags().StringVar(&from, "from", "-", "the file whose greeting to check, or - for standard input")
	serve.TextFlag(check.Flags().Lookup("from"))
	checkOut := app.Printer(check)
	check.RunE = func(cmd *cobra.Command, _ []string) error {
		var b []byte
		var err error
		if from == "-" {
			b, err = io.ReadAll(cmd.InOrStdin())
		} else {
			b, err = os.ReadFile(from)
		}
		if err != nil {
			return err
		}
		if err := checkOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: string(b)}, func(w io.Writer) { fmt.Fprintln(w, string(b)) }); err != nil {
			return err
		}
		// A greeting found bad is in the answer already, so the check only exits 1, as schema check does.
		if string(b) == "bad" {
			return helpout.Printed{Err: problem.Fail(problem.TypeRefused, "", "a bad greeting")}
		}
		return nil
	}
	// load is a change that reads its greeting from --from, a file or - for standard input, as apply -f does: a TextFlag on a writing route.
	load := &cobra.Command{Use: "load", Short: "Load the greeting from a text", Args: cobra.NoArgs}
	var loadFrom string
	load.Flags().StringVar(&loadFrom, "from", "-", "the file to load the greeting from, or - for standard input")
	serve.TextFlag(load.Flags().Lookup("from"))
	ask.Flag(load)
	loadOut := app.Printer(load)
	load.RunE = func(cmd *cobra.Command, _ []string) error {
		if _, err := ask.Change(cmd, ask.Action{Type: ask.Edit, What: "load the greeting"}, ask.YesNo); err != nil {
			return err
		}
		var b []byte
		var err error
		if loadFrom == "-" {
			b, err = io.ReadAll(cmd.InOrStdin())
		} else {
			b, err = os.ReadFile(loadFrom)
		}
		if err != nil {
			return err
		}
		if err := os.WriteFile(file(), b, 0o600); err != nil {
			return err
		}
		return loadOut.Print(cmd.OutOrStdout(), "shop", "Greeting", greeting{Text: string(b)}, func(w io.Writer) { fmt.Fprintln(w, string(b)) })
	}
	migrate := &cobra.Command{Use: "migrate", Short: "Never a tool: kept off MCP", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return os.WriteFile(machineFile(), nil, 0o600) }}
	thing.AddCommand(show, set, remove, hide, fail, export, slow, check, load, migrate)
	machine := &cobra.Command{Use: "machine", Short: "The machine itself"}
	machineSet := &cobra.Command{Use: "set", Short: "Change the machine", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return os.WriteFile(machineFile(), nil, 0o600) }}
	ask.Flag(machineSet)
	machine.AddCommand(&cobra.Command{Use: "show", Short: "Show the machine", RunE: func(*cobra.Command, []string) error { return nil }}, machineSet)
	r.AddCommand(thing, heard, machine)
	return r
}

// runMCPChild runs the app as this process was started, when it was started as one; it never returns then.
func runMCPChild() {
	if os.Getenv(mcpChild) != "1" {
		return
	}
	if os.Getenv(mcpEarlyLog) == "1" {
		logs.New(io.Discard, app.ID, app.Version)
	}
	code, err := helpout.Execute(context.Background(), mcpRoot())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

// mcpMachine gives the test its own machine, on which greeting hide is CLI only, and makes this test binary the app when started again.
func mcpMachine(t *testing.T) {
	t.Helper()
	machine(t)
	t.Setenv(mcpChild, "1")
	t.Setenv("NW_E_DESIGNER_COMMAND_GREETING_HIDE_CLI_ONLY", "true")
}

// mcpSession starts `e-designer mcp` with flags as an assistant app does, over its standard input and output, and connects to it; mcpMachine comes first.
func mcpSession(t *testing.T, flags ...string) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: exec.Command(os.Args[0], append([]string{"mcp"}, flags...)...)}, nil)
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
	mcpMachine(t)
	if err := os.WriteFile(hearOff(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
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
	if got := strings.Join(names, ","); got != "greeting_check,greeting_export,greeting_fail,greeting_load,greeting_remove,greeting_set,greeting_show,greeting_slow,machine_set,machine_show" {
		t.Fatalf("tools %s", got)
	}
	show, set, remove := tools["greeting_show"], tools["greeting_set"], tools["greeting_remove"]
	if a := tools["greeting_check"].Annotations; !a.ReadOnlyHint || !a.IdempotentHint || !strings.Contains(tools["greeting_check"].Description, "Changes nothing.") {
		t.Fatalf("check, a POST that reads: %+v", a)
	}
	if schema, _ := json.Marshal(tools["greeting_check"].InputSchema); !strings.Contains(string(schema), `"from"`) {
		t.Fatalf("check does not take its flag marked ReadsFlag: %s", schema)
	}
	if a := show.Annotations; !a.ReadOnlyHint || !a.IdempotentHint || a.OpenWorldHint == nil || *a.OpenWorldHint || !strings.Contains(show.Description, "Changes nothing.") {
		t.Fatalf("show %+v %q", a, show.Description)
	}
	if a := set.Annotations; a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || *a.OpenWorldHint || !strings.Contains(set.Description, "Changes data:") {
		t.Fatalf("set %+v %q", a, set.Description)
	}
	// A delete, as a change to the system itself, is destructive.
	if a := remove.Annotations; a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint || !strings.Contains(remove.Description, "Changes data:") {
		t.Fatalf("remove %+v %q", a, remove.Description)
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
	if got := strings.Join(props, ","); in.Type != "object" || got != "args,place,times" {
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
	mcpMachine(t)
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

// A check that finds a problem answers it and exits 1, yet its answer has no errors: a good read, never a tool error, as its envelope alone says.
func TestMCPACheckFindingAProblemIsNoToolError(t *testing.T) {
	mcpMachine(t)
	bad := filepath.Join(t.TempDir(), "greeting")
	if err := os.WriteFile(bad, []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, env := callTool(t, mcpSession(t), "greeting_check", map[string]any{"from": bad})
	if res.IsError || env["kind"] != "Greeting" || len(env["errors"].([]any)) != 0 {
		t.Fatalf("check %v %v", res.IsError, env)
	}
}

// A command that fails is a tool error carrying its answer, whose errors say why; an input the command does not take, and a wrong count of words, are refused as the CLI refuses them.
func TestMCPAnswersAFailureAsAToolError(t *testing.T) {
	mcpMachine(t)
	s := mcpSession(t)
	res, env := callTool(t, s, "greeting_fail", nil)
	if !res.IsError || env["kind"] != "Error" || !strings.Contains(fmt.Sprint(env["errors"]), "no greeting is here") {
		t.Fatalf("fail %v %v", res.IsError, env)
	}
	res, env = callTool(t, s, "greeting_set", map[string]any{"args": []string{"hi"}, "yes": false})
	if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), "takes no yes here") {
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

// A word that starts with a dash is a word: every flag mcp gives goes before --, and the words after it.
func TestMCPPassesADashWordAsAWord(t *testing.T) {
	mcpMachine(t)
	s := mcpSession(t)
	res, env := callTool(t, s, "greeting_set", map[string]any{"args": []string{"-draft"}})
	if res.IsError || env["data"].(map[string]any)["text"] != "-draft" {
		t.Fatalf("set %v %v", res.IsError, env)
	}
	if b, err := os.ReadFile(greetingFile()); err != nil || string(b) != "-draft" {
		t.Fatalf("file %q %v", b, err)
	}
}

// A flag given to mcp itself goes to every command it runs, and no tool takes it: it is not in the input, and a call that sets it is refused.
func TestMCPGivesItsOwnFlagsAndKeepsThem(t *testing.T) {
	mcpMachine(t)
	place := filepath.Join(t.TempDir(), "elsewhere")
	s := mcpSession(t, "--place", place)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if schema, _ := json.Marshal(tool.InputSchema); strings.Contains(string(schema), `"place"`) {
			t.Fatalf("%s takes place: %s", tool.Name, schema)
		}
	}
	if res, env := callTool(t, s, "greeting_set", map[string]any{"args": []string{"hi"}}); res.IsError {
		t.Fatalf("set %v", env)
	}
	if b, err := os.ReadFile(place); err != nil || string(b) != "hi" {
		t.Fatalf("place %q %v", b, err)
	}
	other := filepath.Join(t.TempDir(), "other")
	res, env := callTool(t, s, "greeting_set", map[string]any{"args": []string{"no"}, "place": other})
	if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), "takes no place here") {
		t.Fatalf("place %v %v", res.IsError, env)
	}
	if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a tool changed a flag given to mcp: %v", err)
	}
}

// A feature on as mcp starts gives its tool; switched off later, a call is refused as the HTTP door refuses it, and nothing runs.
func TestMCPRefusesAToolWhoseFeatureWentOff(t *testing.T) {
	mcpMachine(t)
	s := mcpSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := s.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(list.Tools, func(tool *mcp.Tool) bool { return tool.Name == "heard_show" }) {
		t.Fatal("no heard_show while hear is on")
	}
	if err := os.WriteFile(hearOff(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res, env := callTool(t, s, "heard_show", nil)
	if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), "the feature hear is off") || !strings.Contains(fmt.Sprint(env["errors"]), "not_found") {
		t.Fatalf("heard %v %v", res.IsError, env)
	}
}

// mcp is the enterprise feature mcp (ADR-S24): while a lock, this machine's variable or the owner's switch closes it, mcp is refused as it starts, before it serves, with the refusal `feature enable mcp` gives.
func TestMCPIsRefusedWhileItsFeatureIsClosed(t *testing.T) {
	store := func(off ...string) features.Store {
		return features.Store{Off: func() ([]string, error) { return off, nil }, Keep: func(string, bool) error { return nil }}
	}
	closing := func(by string, lock bool) features.Closer {
		return features.Closer{By: by, Lock: lock, Closed: func() ([]string, error) { return []string{features.MCP.ID}, nil }}
	}
	for name, c := range map[string]struct {
		list   func(t *testing.T) *features.List
		typ    string
		reason string
		says   string
	}{
		"license": {func(*testing.T) *features.List { return features.New(nil, store(), closing(features.License, false)) }, problem.TypeRefused, features.ReasonLocked, "closed by the license"},
		"mode":    {func(*testing.T) *features.List { return features.New(nil, store(), closing("mode", true)) }, problem.TypeRefused, features.ReasonLocked, "locked by mode"},
		"env": {func(t *testing.T) *features.List {
			t.Setenv("NW_E_DESIGNER_FEATURE_MCP_OFF", "true")
			return features.New(nil, store(), features.EnvOff(nil, app.FeatureOffVariable))
		}, problem.TypeRefused, features.ReasonEnvOff, "NW_E_DESIGNER_FEATURE_MCP_OFF=true"},
		"switch": {func(*testing.T) *features.List { return features.New(nil, store(features.MCP.ID)) }, problem.TypeRefused, "", "feature enable mcp"},
	} {
		t.Run(name, func(t *testing.T) {
			machine(t)
			list := c.list(t)
			r := root(func(*cobra.Command) (serve.Site, error) { return serve.Site{Name: "shop", Features: list}, nil })
			r.SetIn(strings.NewReader(""))
			r.SetOut(io.Discard)
			r.SetArgs([]string{"mcp"})
			var p *problem.Problem
			if err := r.Execute(); !errors.As(err, &p) || p.Type != c.typ || p.Reason != c.reason || !strings.Contains(p.Detail, c.says) || !strings.Contains(p.Detail, "mcp cannot run") {
				t.Fatalf("err = %v, want %s %q saying %q", err, c.typ, c.reason, c.says)
			}
		})
	}
	machine(t)
	r := root(func(*cobra.Command) (serve.Site, error) { return serve.Site{Name: "shop"}, nil })
	r.SetIn(strings.NewReader(""))
	r.SetArgs([]string{"mcp"})
	if err := r.Execute(); err == nil || !strings.Contains(err.Error(), "no feature list") {
		t.Fatalf("no list: %v", err)
	}
}

// A license or trial that ends while mcp runs closes it: every call is then refused as feature_locked, and nothing runs.
func TestMCPRefusesEveryCallOnceTheLicenseCloses(t *testing.T) {
	mcpMachine(t)
	s := mcpSession(t)
	if err := os.WriteFile(mcpLocked(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res, env := callTool(t, s, "greeting_set", map[string]any{"args": []string{"hi"}})
	if !res.IsError || !strings.Contains(fmt.Sprint(env["errors"]), features.ReasonLocked) {
		t.Fatalf("set %v %v", res.IsError, env)
	}
	if _, err := os.Stat(greetingFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a call ran while mcp was closed: %v", err)
	}
}

// A contract the app does not answer is refused as mcp starts, before it serves.
func TestMCPRefusesAnUnknownContract(t *testing.T) {
	mcpMachine(t)
	out, err := exec.Command(os.Args[0], "mcp", "--contract", "v9").CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || !strings.Contains(string(out), "v9") {
		t.Fatalf("err %v: %s", err, out)
	}
}

// mcp's help gives the Claude Desktop entry with the app's DataFlag, so an app adds no help of its own (H-2), and an app that needs none gives no flag.
func TestMCPHelpNamesTheAppsDataFlag(t *testing.T) {
	open := func(*cobra.Command) (serve.Site, error) { return serve.Site{}, nil }
	confirm := func(*cobra.Command, ask.Action) error { return nil }
	for flag, want := range map[string]string{"project": `"args": ["mcp", "--project", "<path>"]`, "": `"args": ["mcp"]}`} {
		a := app
		a.DataFlag = flag
		cmds, err := a.Commands(open, confirm)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(cmds, func(c *cobra.Command) bool { return c.Name() == "mcp" })
		if i < 0 || !strings.Contains(cmds[i].Long, want) || strings.Contains(cmds[i].Long, "data-location") {
			t.Errorf("DataFlag %q: mcp's help is\n%s\nwant %s", flag, cmds[i].Long, want)
		}
	}
}

// The steps for an assistant elsewhere live in mcp's help alone; serve's and server link's help point there.
func TestMCPHelpHasTheStepsAndTheOthersPointToIt(t *testing.T) {
	r := mcpRoot()
	help := func(args ...string) string {
		c, _, err := r.Find(args)
		if err != nil || c == r {
			t.Fatalf("no command %v: %v", args, err)
		}
		return c.Long
	}
	if got := help("mcp"); !strings.Contains(got, "e-designer server link --base https://<address>") || !strings.Contains(got, "serve --detach --host <address>") || !strings.Contains(got, "/mcp") {
		t.Errorf("mcp's help has no steps:\n%s", got)
	}
	for _, args := range [][]string{{"serve"}, {"server", "link"}} {
		if got := help(args...); !strings.Contains(got, "`mcp --help`") || strings.Contains(got, "ngrok") {
			t.Errorf("%v's help should point to mcp --help and hold no steps:\n%s", args, got)
		}
	}
}
