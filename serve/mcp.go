package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
)

// argsProperty is the tool input that holds a command's words after its flags, as its Use line names them.
const argsProperty = "args"

// textProperty is the tool input that holds the text a command reads through its flag marked TextFlag, given to it on standard input.
const textProperty = "text"

// notTool are the flags a tool never takes: mcp gives -o json and the contract itself, --yes follows the person's yes in the assistant app, and help prints no answer.
var notTool = []string{outputFlag, contractFlag, "yes", "help"}

// toolNames are the tool names assistant apps take.
var toolNames = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// waitDelay is how long a call waits for its command's output once the command ends or the call is cancelled.
const waitDelay = 5 * time.Second

// mcpArgs is the args of the Claude Desktop entry mcp's help gives: mcp, and the app's DataFlag with a path when it has one.
func (a App) mcpArgs() string {
	if a.DataFlag == "" {
		return `["mcp"]`
	}
	return `["mcp", "--` + a.DataFlag + `", "<path>"]`
}

func (a App) mcpCommand(open func(*cobra.Command) (Site, error)) *cobra.Command {
	var contract string
	c := &cobra.Command{
		Use:   "mcp",
		Short: "Serve the Model Context Protocol on standard input and output, for a local assistant app",
		Long: `Serve the Model Context Protocol (MCP) on standard input and output, so a local
assistant app, such as Claude Desktop, can use ` + a.command() + `.
It is the enterprise feature mcp: it needs a license or the trial that opens it.

Every command the HTTP door serves is one tool, with its flags and words as the
tool's input; a command this machine makes CLI only, or the app keeps off MCP,
is no tool, and a tool whose feature is off answers as the command would. A
tool answers with the command's -o json answer, in the contract --contract
names (the newest by default); one that fails is a tool error carrying that
answer, whose errors say why.

A tool that changes data says so, and is marked as changing data: the assistant
app asks you before each call, and your yes counts as --yes, as an agent's does
on the CLI. It runs on this machine, as you: it opens no port and needs no token.

Flags given to mcp itself are given to every command it runs, and a tool cannot
change them. The assistant app starts mcp in a folder you do not choose, so an
app that finds its data by the folder it runs in needs the flag that names where
its data is, such as a project folder, given here.

From an assistant elsewhere (such as Claude voice mode), which reaches remote
servers only: serve gives the same tools at /mcp, behind its token, without this
machine's own commands, which stay on the CLI and here.

  Once:
    1. a license or the trial names the feature mcp
    2. a tunnel with a fixed https address (ngrok, Cloudflare Tunnel, Tailscale
       Funnel, any), or a hosted server; the tunnel must pass on that the
       request came over https (X-Forwarded-Proto: https), as most do
    3. ` + a.command() + ` server link --base https://<address> prints the links; the MCP
       block has the URL, the request header and the sign-in
    4. in the assistant, add a custom connector with those values; a second
       header, NW-Actor: <your name>, makes its changes name you, not the server
  Each time:
    1. cd <project> && ` + a.command() + ` serve --detach --host <address>
    2. start the tunnel to the port ` + a.command() + ` server list shows
    3. use the assistant; changes land in the local files, which you review
       and commit as usual
    4. stop the tunnel, and ` + a.command() + ` server stop

Anyone with the URL and the token can change data. ` + a.command() + ` server token renew
makes the old header useless: paste the new one into the connector.

To add it to Claude Desktop, open Settings, Developer, Edit Config, and add
under "mcpServers" (the full path of ` + a.command() + ` when Claude Desktop does not
find it on its PATH; its config has no field for the folder to start in):

  "` + a.command() + `": {"command": "` + a.command() + `", "args": ` + a.mcpArgs() + `}`,
		Args: cobra.NoArgs,
	}
	c.Flags().StringVar(&contract, contractFlag, "", "the contract version every tool answers in, such as v1 (default: the newest)")
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := a.check(); err != nil {
			return err
		}
		chosen, err := a.Contract(contract)
		if err != nil {
			return err
		}
		site, err := open(cmd)
		if err != nil {
			return err
		}
		if err := a.mcpOpen(site.Features); err != nil {
			return err
		}
		parts, err := attached(site.Features)
		if err != nil {
			return err
		}
		all, err := mount(site, parts)
		if err != nil {
			return err
		}
		given, names := givenFlags(cmd)
		r, err := a.mcpRunner(site, chosen, given, names)
		if err != nil {
			return err
		}
		server, err := a.mcpServer(cmd.Root(), all, r, asksTheAssistant)
		if err != nil {
			return err
		}
		t := &mcp.IOTransport{Reader: io.NopCloser(cmd.InOrStdin()), Writer: nopCloser{cmd.OutOrStdout()}}
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		return server.Run(ctx, t)
	}
	return c
}

// What a tool that changes data says of a call to it, by the way mcp is served: on standard input and output the assistant app asks the person, over /mcp the token is the guard (ADR-S24).
const (
	asksTheAssistant = "Changes data: the assistant app asks you before each call, and your yes counts as --yes."
	takesTheToken    = "Changes data: a call counts as --yes, and only the holder of the server's token can call it."
)

// mcpRunner runs the tools of site in the contract chosen, on this binary again, giving every command the flags given, as words, whose names no tool takes.
func (a App) mcpRunner(site Site, chosen string, given, names []string) (runner, error) {
	exe, err := os.Executable()
	if err != nil {
		return runner{}, fmt.Errorf("cannot find this binary to run its commands: %w", err)
	}
	return runner{app: a, site: site, exe: exe, contract: chosen, given: given, givenNames: names, tree: &sync.Mutex{}}, nil
}

// mcpServer is the MCP server of the commands the routes in all name, each a tool of the command root has, saying changes of a tool that changes data.
// A command this machine makes CLI only gives no tool, nor does one whose feature is off, or cannot run, now; one that goes off later refuses its calls.
// A command for the machine itself (Route.Machine) is no tool over /mcp, nor is a flag the HTTP route does not take (ADR-S24); a command kept off MCP (Route.NoTool) is no tool at all.
func (a App) mcpServer(root *cobra.Command, all []mounted, r runner, changes string) (*mcp.Server, error) {
	server := mcp.NewServer(&mcp.Implementation{Name: a.command(), Version: a.Version}, nil)
	for _, sc := range a.served(all) {
		if sc.cliOnly || sc.noTool || sc.machine && r.remote {
			continue
		}
		found, _, err := root.Find(strings.Fields(sc.name))
		if err != nil || found == root || found.CommandPath() != root.Name()+" "+sc.name {
			return nil, fmt.Errorf("serve: a route names the command %q, which %s does not have", sc.name, a.command())
		}
		if sc.feature != "" {
			if on, err := r.site.Features.On(sc.feature); err != nil || !on {
				continue
			}
		}
		if n := len(textFlags(found)); n > 1 {
			return nil, fmt.Errorf("serve: the command %q has %d flags marked TextFlag; a tool takes one text", sc.name, n)
		} else if n == 1 && found.Flag(textProperty) != nil {
			return nil, fmt.Errorf("serve: the command %q has a flag named %s beside its flag marked TextFlag, whose text is the tool's input %s", sc.name, textProperty, textProperty)
		}
		tool := toolOf(a, sc, found, r.givenNames, r.remote, changes)
		if !toolNames.MatchString(tool.Name) {
			return nil, fmt.Errorf("serve: the command %q gives the tool name %q, which assistant apps do not take: letters, digits, _ and -, at most 64", sc.name, tool.Name)
		}
		server.AddTool(tool, r.handler(sc, found))
	}
	return server, nil
}

// mcpOpen refuses mcp while its feature is closed: a lock or this machine's variable as Closed says, else what else closes it, such as the owner's switch; mcp asks it as it starts and before each call, so a license or trial that ends closes it within the session (ADR-S24).
func (a App) mcpOpen(list *features.List) error {
	id := features.MCP.ID
	// No list is the app's wiring mistake, not a closed feature, so it is a plain error like serve's other wiring checks, never a Problem a person acts on.
	if list == nil {
		return fmt.Errorf("serve: %s serves no feature list, so nothing opens the feature %s that mcp is", a.command(), id)
	}
	if err := a.Closed(list, id, "mcp cannot run"); err != nil {
		return err
	}
	on, err := list.On(id)
	if err != nil {
		return err
	}
	if !on {
		return problem.Fail(problem.TypeRefused, "", fmt.Sprintf("the feature %s is off, so mcp cannot run; `%s feature enable %s` switches it on", id, a.command(), id))
	}
	return nil
}

// mcpPath is where serve answers the Model Context Protocol over HTTP, for a remote assistant, behind its guard and token as the API is (ADR-S24).
const mcpPath = "/mcp"

type mcpServerKey struct{}

// mcpHTTP is the MCP door at mcpPath of the server that runs serve: the tools of the commands the routes in all name, as mcp on standard input and output gives them, run by r.
// It keeps no session: each request builds its tools again, so a feature that goes off, or a license that ends, counts at the next request, and each call checks again too.
func (a App) mcpHTTP(root *cobra.Command, all []mounted, r runner) http.Handler {
	r.remote = true
	r.slots = make(chan struct{}, maxRemoteCalls)
	door := mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server {
		s, _ := req.Context().Value(mcpServerKey{}).(*mcp.Server)
		return s
	}, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The guard checks the Host against this machine and the names serve --host gives, such as a tunnel's, which the SDK's own check refuses.
		DisableLocalhostProtection: true,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if err := a.mcpOpen(r.site.Features); err != nil {
			WriteError(w, req, StatusOf(err), err)
			return
		}
		r.tree.Lock()
		server, err := a.mcpServer(root, all, r, takesTheToken)
		r.tree.Unlock()
		if err != nil {
			WriteError(w, req, http.StatusInternalServerError, err)
			return
		}
		door.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), mcpServerKey{}, server)))
	})
}

// servedFlags is every flag serve inherits from the app, such as where its data is, but those a tool never takes: the words each command /mcp runs is given, for those set, and every name, set or not, which no tool takes,
// so /mcp reaches the folder serve serves and no other, as the HTTP door does.
// serve's own flags, such as --addr, are serve's alone.
func servedFlags(cmd *cobra.Command) (words, names []string) {
	cmd.InheritedFlags().VisitAll(func(f *pflag.Flag) {
		if slices.Contains(notTool, f.Name) {
			return
		}
		names = append(names, f.Name)
		if f.Changed {
			words = append(words, flagWords(f.Name, f.Value)...)
		}
	})
	return words, names
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// givenFlags is every flag set on the mcp command but --contract: the words each command it runs is given, and their names, which no tool takes.
func givenFlags(cmd *cobra.Command) (words, names []string) {
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if f.Name == contractFlag {
			return
		}
		words = append(words, flagWords(f.Name, f.Value)...)
		names = append(names, f.Name)
	})
	return words, names
}

// flagWords is a flag set to v, one word per value of a list.
func flagWords(name string, v pflag.Value) []string {
	if s, ok := v.(pflag.SliceValue); ok {
		var out []string
		for _, one := range s.GetSlice() {
			out = append(out, "--"+name+"="+one)
		}
		return out
	}
	return []string{"--" + name + "=" + v.String()}
}

// toolName is command's words joined by _, as config_apply, within the names assistant apps take.
func toolName(command string) string { return strings.ReplaceAll(command, " ", "_") }

// toolOf is the tool of sc, whose cobra command is c, saying changes when it changes data: its input and words come from c alone, so no tool is written by hand.
func toolOf(a App, sc servedCommand, c *cobra.Command, given []string, remote bool, changes string) *mcp.Tool {
	changing := changesOf(sc, c, given, remote)
	about := "Changes nothing."
	if changing {
		about = changes
	}
	desc := strings.TrimSpace(c.Short + "\n\n" + about + "\n\n" + c.Long)
	closed := false
	ann := &mcp.ToolAnnotations{Title: a.command() + " " + sc.name, ReadOnlyHint: !changing, IdempotentHint: !changing, OpenWorldHint: &closed}
	if changing {
		// A flag that writes, on a route that only reads, overwrites what it names; an unmarked flag makes a tool changing, not destructive.
		destructive := sc.destructive || writesTaken(c, given, remote)
		ann.DestructiveHint = &destructive
	}
	return &mcp.Tool{Name: toolName(sc.name), Title: ann.Title, Description: desc, InputSchema: inputOf(c, given, remote), Annotations: ann}
}

// inputOf is the JSON Schema of c's tool input: one property per flag c takes but those given to mcp, text for its flag marked TextFlag, and args for its words when its Use line names any.
// cobra's Args checks are functions, so how many words it takes is not in the schema: the command's own usage mistake answers a wrong count.
func inputOf(c *cobra.Command, given []string, remote bool) map[string]any {
	props := map[string]any{}
	add := func(f *pflag.Flag) {
		if !takes(f, given, remote) {
			return
		}
		p := schemaOf(f)
		p["description"] = f.Usage
		props[f.Name] = p
	}
	c.NonInheritedFlags().VisitAll(add)
	c.InheritedFlags().VisitAll(add)
	if f := textOf(c, given); f != nil {
		about := "the text to read, in place of a file: the command reads it on standard input, as --" + f.Name + " - does"
		if takes(f, given, remote) {
			about += "; not with " + f.Name
		}
		props[textProperty] = map[string]any{"type": "string", "description": about}
	}
	if words := strings.Fields(c.Use); len(words) > 1 {
		props[argsProperty] = map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "the words after the command, as its usage names them: " + strings.Join(words[1:], " "),
		}
	}
	return map[string]any{"type": "object", "properties": props, "additionalProperties": false}
}

// schemaOf is the JSON Schema of f's value, from its pflag type, with its default when it has one.
func schemaOf(f *pflag.Flag) map[string]any {
	t := f.Value.Type()
	switch {
	case t == "bool":
		p := map[string]any{"type": "boolean"}
		if d, err := strconv.ParseBool(f.DefValue); err == nil {
			p["default"] = d
		}
		return p
	case t == "count" || strings.HasPrefix(t, "int") || strings.HasPrefix(t, "uint"):
		if strings.HasSuffix(t, "Slice") {
			return map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}
		}
		p := map[string]any{"type": "integer"}
		if d, err := strconv.ParseInt(f.DefValue, 10, 64); err == nil {
			p["default"] = d
		}
		return p
	case strings.HasPrefix(t, "float"):
		p := map[string]any{"type": "number"}
		if d, err := strconv.ParseFloat(f.DefValue, 64); err == nil {
			p["default"] = d
		}
		return p
	case strings.HasSuffix(t, "Slice") || strings.HasSuffix(t, "Array"):
		return map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	}
	p := map[string]any{"type": "string"}
	if f.DefValue != "" {
		p["default"] = f.DefValue
	}
	return p
}

// takes reports whether a tool takes the flag f: not hidden, not one mcp gives, and not one given to mcp itself.
// Over /mcp it takes only a flag marked RemoteFlag, the flags the HTTP route takes too.
func takes(f *pflag.Flag, given []string, remote bool) bool {
	return !f.Hidden && !slices.Contains(notTool, f.Name) && !slices.Contains(given, f.Name) && (!remote || f.Annotations[remoteAnnotation] != nil)
}

// remoteAnnotation marks a flag the HTTP route of its command takes too, so /mcp gives it to a tool; writesAnnotation marks a flag that makes its command write beyond its answer, such as a file;
// readsAnnotation marks a flag of the CLI alone that only reads, such as a file to read; textAnnotation marks one that reads a file or - for standard input, for which a tool takes a text.
const (
	remoteAnnotation = "mankit-remote"
	writesAnnotation = "mankit-writes"
	readsAnnotation  = "mankit-reads"
	textAnnotation   = "mankit-text"
)

// RemoteFlag marks f as a flag the HTTP route of its command takes too: /mcp gives it to the tool, which otherwise takes no flag, as the HTTP door takes nothing the route does not (ADR-S24).
// Unmarked, a flag is for the CLI and standard input and output alone, where the person's own machine is the reach.
func RemoteFlag(f *pflag.Flag) {
	if f == nil {
		panic("serve: RemoteFlag of a flag that is not there")
	}
	annotate(f, remoteAnnotation)
}

// WritesFlag marks f as a flag that makes its command write beyond its answer, such as export's --file: a tool that takes it is marked as changing data, whatever the route's method is.
// An unmarked flag does the same unless RemoteFlag marks it, so a flag never makes a writing tool look read-only; WritesFlag is for one the route takes too.
func WritesFlag(f *pflag.Flag) {
	if f == nil {
		panic("serve: WritesFlag of a flag that is not there")
	}
	annotate(f, writesAnnotation)
}

// ReadsFlag marks f as a flag of the CLI alone that only reads, such as a file whose text the command takes: a tool over standard input and output takes it and stays read-only when its route reads; /mcp does not take it, as the route does not.
func ReadsFlag(f *pflag.Flag) {
	if f == nil {
		panic("serve: ReadsFlag of a flag that is not there")
	}
	annotate(f, readsAnnotation)
}

// TextFlag marks f as a flag that reads a file, or - for standard input, such as -f: the tool takes the text itself as its input text, on both doors, and runs the command with f set to - and the text on standard input.
// The flag itself only reads, as ReadsFlag; whether the tool changes data stays its route's, so a TextFlag on a writing route, such as apply -f, gives a changing tool that runs with --yes.
// Over standard input and output the tool takes f too, and a call giving both text and f is refused with ReasonWrongArgs. A command has one such flag at most, and no flag named text beside it.
func TextFlag(f *pflag.Flag) {
	if f == nil {
		panic("serve: TextFlag of a flag that is not there")
	}
	annotate(f, readsAnnotation)
	annotate(f, textAnnotation)
}

// textFlags are c's flags marked TextFlag, inherited or its own, but hidden ones.
func textFlags(c *cobra.Command) []*pflag.Flag {
	var out []*pflag.Flag
	visit := func(f *pflag.Flag) {
		if !f.Hidden && f.Annotations[textAnnotation] != nil {
			out = append(out, f)
		}
	}
	c.NonInheritedFlags().VisitAll(visit)
	c.InheritedFlags().VisitAll(visit)
	return out
}

// textOf is the flag a tool of c takes a text for, nil when it has none or mcp was given that flag itself, which then always wins.
func textOf(c *cobra.Command, given []string) *pflag.Flag {
	for _, f := range textFlags(c) {
		if !slices.Contains(given, f.Name) {
			return f
		}
	}
	return nil
}

func annotate(f *pflag.Flag, key string) {
	if f.Annotations == nil {
		f.Annotations = map[string][]string{}
	}
	f.Annotations[key] = []string{"true"}
}

// writesTaken reports whether c has a flag marked WritesFlag that a tool takes, inherited or its own.
func writesTaken(c *cobra.Command, given []string, remote bool) bool {
	writes := false
	check := func(f *pflag.Flag) {
		writes = writes || f.Annotations[writesAnnotation] != nil && takes(f, given, remote)
	}
	c.NonInheritedFlags().VisitAll(check)
	c.InheritedFlags().VisitAll(check)
	return writes
}

// changesOf reports whether a tool of sc changes data, which it does unless it is safe to say it does not: its route is a read, no flag marked WritesFlag is taken, and every flag of the command itself that the tool takes is marked RemoteFlag, the route's own, or ReadsFlag.
// An unmarked flag makes the tool a changing one, so the assistant asks; WritesFlag says outright that a flag writes.
// The app's own flags it inherits, such as where its data is, are not the command's, unless marked WritesFlag.
func changesOf(sc servedCommand, c *cobra.Command, given []string, remote bool) bool {
	if sc.changes || writesTaken(c, given, remote) {
		return true
	}
	changes := false
	c.NonInheritedFlags().VisitAll(func(f *pflag.Flag) {
		changes = changes || takes(f, given, remote) && f.Annotations[remoteAnnotation] == nil && f.Annotations[readsAnnotation] == nil
	})
	return changes
}

// maxRemoteCalls is how many tool calls run at once over /mcp; one past it is a tool error saying busy, as each call runs this binary again.
const maxRemoteCalls = 4

// runner runs a tool's command as the CLI runs it: this binary again, in the folder and the environment mcp has.
type runner struct {
	app        App
	site       Site
	exe        string
	contract   string
	given      []string      // the flags set on mcp itself, as words, given before the tool's own
	givenNames []string      // their names, which a tool cannot set
	remote     bool          // over /mcp: no command of the machine, and only the flags the HTTP route takes too (RemoteFlag)
	slots      chan struct{} // over /mcp: one for each call that runs now
	tree       *sync.Mutex   // held while the command tree is read: cobra writes as it finds a command and lists its flags, and calls and /mcp requests run at once
}

func (r runner) handler(sc servedCommand, c *cobra.Command) mcp.ToolHandler {
	takesYes := c.Flag("yes") != nil
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := r.app.mcpOpen(r.site.Features); err != nil {
			return r.failed(err), nil
		}
		if sc.feature != "" {
			if err := r.featureOn(sc); err != nil {
				return r.failed(err), nil
			}
		}
		if r.slots != nil {
			select {
			case r.slots <- struct{}{}:
				defer func() { <-r.slots }()
			default:
				return r.failed(problem.Fail(problem.TypeFailed, ReasonBusy, "too many tool calls are running; try again in a moment")), nil
			}
		}
		r.tree.Lock()
		flags, args, stdin, err := wordsOf(c, req.Params.Arguments, r.givenNames, r.remote)
		changes := err == nil && changesOf(sc, c, r.givenNames, r.remote)
		r.tree.Unlock()
		if err != nil {
			return r.failed(err), nil
		}
		// Every flag before --, so no word of args is read as one, and none after it as a word.
		argv := append(strings.Fields(sc.name), r.given...)
		argv = append(argv, "--"+outputFlag+"=json", "--"+contractFlag+"="+r.contract)
		if changes && takesYes {
			argv = append(argv, "--yes")
		}
		argv = append(argv, flags...)
		if len(args) > 0 {
			argv = append(append(argv, "--"), args...)
		}
		var stdout, stderr bytes.Buffer
		run := exec.CommandContext(ctx, r.exe, argv...)
		// A call over /mcp, past the guard, that names its actor in the NW-Actor header runs as that actor, so what the command changes names them, not who runs the server; the command reads it as NW_ACTOR, its source still header.
		if r.remote && req.Extra != nil {
			if who, ok := actor.Header(req.Extra.Header.Get(actor.HeaderName)); ok {
				run.Env = append(os.Environ(), actor.Variable+"="+who.Name, actor.SourceVariable(r.app.ID)+"="+actor.FromHeader)
			}
		}
		run.Stdin, run.Stdout, run.Stderr = stdin, &stdout, &stderr
		run.WaitDelay = waitDelay
		runErr := run.Run()
		answer := bytes.TrimSpace(stdout.Bytes())
		var env map[string]any
		if json.Unmarshal(answer, &env) != nil {
			env = nil
		}
		if env != nil {
			// The envelope is the answer, so it alone says whether the call failed: a check that finds problems is a good read, though its command exits 1.
			errs, _ := env["errors"].([]any)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(answer)}}, StructuredContent: env, IsError: len(errs) > 0}, nil
		}
		// No answer in the envelope: what the command said on stderr is the Problem, a usage mistake (exit 2) refused.
		said := strings.TrimSpace(stderr.String())
		if said == "" && runErr != nil {
			said = runErr.Error()
		}
		if said == "" {
			said = "the command answered no envelope"
		}
		kind := problem.TypeFailed
		var exit *exec.ExitError
		if errors.As(runErr, &exit) && exit.ExitCode() == 2 {
			kind = problem.TypeRefused
		}
		return r.failed(problem.Fail(kind, "", said)), nil
	}
}

// featureOn refuses a call to sc while its feature is off, as the HTTP door does, or names the values it misses while it cannot run.
func (r runner) featureOn(sc servedCommand) error {
	on, err := r.site.Features.On(sc.feature)
	var nv *features.NeedsValues
	switch {
	case errors.As(err, &nv):
		return problem.Fail(problem.TypeFailed, features.ReasonNeedsValues, nv.Error())
	case err != nil:
		return problem.Fail(problem.TypeFailed, ReasonConfigUnreadable, fmt.Sprintf("the feature %s cannot be read: %v", sc.feature, err))
	case !on:
		return problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s has no %s: the feature %s is off", r.app.command(), sc.name, sc.feature))
	}
	return nil
}

// failed is the tool error carrying err in the envelope, in the contract mcp answers.
func (r runner) failed(err error) *mcp.CallToolResult {
	env := r.app.Failure(r.site.Name, r.contract, err)
	var b bytes.Buffer
	if encErr := Encode(&b, env); encErr != nil {
		b.Reset()
		b.WriteString(err.Error())
	}
	text := strings.TrimSpace(b.String())
	var structured map[string]any
	_ = json.Unmarshal([]byte(text), &structured)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, StructuredContent: structured, IsError: true}
}

// wordsOf is a tool call's input as c's flags, each as --name=value, one per value of a list, its words, and the standard input its text gives, nil without one; a flag given to mcp itself is refused, so it always wins.
func wordsOf(c *cobra.Command, raw json.RawMessage, given []string, remote bool) (flags, args []string, stdin io.Reader, err error) {
	in := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, nil, nil, problem.Fail(problem.TypeRefused, "", "the tool's input is not an object: "+err.Error())
		}
	}
	text := textOf(c, given)
	if _, hasText := in[textProperty]; hasText && text != nil {
		if _, both := in[text.Name]; both {
			return nil, nil, nil, problem.Fail(problem.TypeRefused, ReasonWrongArgs, fmt.Sprintf("give %s or %s, not both", textProperty, text.Name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(in)) {
		value := in[name]
		switch {
		case name == argsProperty:
			if err := json.Unmarshal(value, &args); err != nil {
				return nil, nil, nil, problem.Fail(problem.TypeRefused, "", "args is a list of words: "+err.Error())
			}
			// Over /mcp a word that opens with a dash is refused, so none passes for a flag the tool does not take.
			if i := slices.IndexFunc(args, func(w string) bool { return strings.HasPrefix(w, "-") }); remote && i >= 0 {
				return nil, nil, nil, problem.Fail(problem.TypeRefused, "", c.CommandPath()+" takes no word that opens with a dash here")
			}
			continue
		case name == textProperty && text != nil:
			var s string
			if err := json.Unmarshal(value, &s); err != nil {
				return nil, nil, nil, problem.Fail(problem.TypeRefused, "", "text is a string: "+err.Error())
			}
			flags = append(flags, "--"+text.Name+"=-")
			stdin = strings.NewReader(s)
			continue
		}
		f := c.Flag(name)
		if f == nil || !takes(f, given, remote) {
			return nil, nil, nil, problem.Fail(problem.TypeRefused, "", fmt.Sprintf("%s takes no %s here", c.CommandPath(), name))
		}
		var list []json.RawMessage
		if json.Unmarshal(value, &list) != nil {
			list = []json.RawMessage{value}
		}
		for _, one := range list {
			flags = append(flags, "--"+name+"="+plain(one))
		}
	}
	return flags, args, stdin, nil
}

// plain is a JSON value as a word: a string without its quotes, anything else as written.
func plain(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	return string(bytes.TrimSpace(v))
}
