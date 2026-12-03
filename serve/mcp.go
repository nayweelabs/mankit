package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
)

// argsProperty is the tool input that holds a command's words after its flags, as its Use line names them.
const argsProperty = "args"

// notTool are the flags a tool never takes: mcp gives -o json and the contract itself, --yes follows the person's yes in the assistant app, and help prints no answer.
var notTool = []string{"output", "contract", "yes", "help"}

func (a App) mcpCommand(open func(*cobra.Command) (Site, error)) *cobra.Command {
	var contract string
	c := &cobra.Command{
		Use:   "mcp",
		Short: "Serve the Model Context Protocol on standard input and output, for a local assistant app",
		Long: `Serve the Model Context Protocol (MCP) on standard input and output, so a local
assistant app, such as Claude Desktop, can use ` + a.command() + `.

Every command the HTTP door serves is one tool, with its flags and words as the
tool's input; a command this machine makes CLI only is no tool, and a tool whose
feature is off answers as the command would. A tool answers with the command's
-o json answer, in the contract --contract names (the newest by default); one
that fails is a tool error carrying that answer, whose errors say why.

A tool that changes data says so, and is marked as changing data: the assistant
app asks you before each call, and your yes counts as --yes, as an agent's does
on the CLI. It runs on this machine, as you, in the folder the assistant app
starts it in: it opens no port and needs no token. Flags given to mcp itself,
such as one naming where the data is, are given to every command it runs.

To add it to Claude Desktop, open Settings, Developer, Edit Config, and add
under "mcpServers" (the full path of ` + a.command() + ` when Claude Desktop does not
find it on its PATH):

  "` + a.command() + `": {"command": "` + a.command() + `", "args": ["mcp"]}`,
		Args: cobra.NoArgs,
	}
	c.Flags().StringVar(&contract, "contract", "", "the contract version every tool answers in, such as v1 (default: the newest)")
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
		parts, err := attached(site.Features)
		if err != nil {
			return err
		}
		all, err := mount(site, parts)
		if err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("cannot find this binary to run its commands: %w", err)
		}
		r := runner{app: a, site: site, exe: exe, contract: chosen, given: givenFlags(cmd)}
		server := mcp.NewServer(&mcp.Implementation{Name: a.command(), Version: a.Version}, nil)
		root := cmd.Root()
		for _, sc := range a.served(all) {
			if sc.cliOnly {
				continue
			}
			found, _, err := root.Find(strings.Fields(sc.name))
			if err != nil || found == root || found.CommandPath() != root.Name()+" "+sc.name {
				return fmt.Errorf("serve: a route names the command %q, which %s does not have", sc.name, a.command())
			}
			// A feature that is off, or cannot run, as mcp starts gives no tool; one that goes off later refuses its calls.
			if sc.feature != "" {
				if on, err := site.Features.On(sc.feature); err != nil || !on {
					continue
				}
			}
			server.AddTool(toolOf(a, sc, found), r.handler(sc, found))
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

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// givenFlags is every flag set on the mcp command but --contract, as the words each command it runs is given first.
func givenFlags(cmd *cobra.Command) []string {
	var out []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if f.Name == "contract" {
			return
		}
		out = append(out, flagWords(f.Name, f.Value)...)
	})
	return out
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

// toolOf is the tool of sc, whose cobra command is c: its input and words come from c alone, so no tool is written by hand.
func toolOf(a App, sc command, c *cobra.Command) *mcp.Tool {
	about := "Changes nothing."
	if sc.changes {
		about = "Changes data: the assistant app asks you before each call, and your yes counts as --yes."
	}
	desc := strings.TrimSpace(c.Short + "\n\n" + about + "\n\n" + c.Long)
	ann := &mcp.ToolAnnotations{Title: a.command() + " " + sc.name, ReadOnlyHint: !sc.changes}
	if sc.changes {
		destructive := sc.destructive
		ann.DestructiveHint = &destructive
	}
	return &mcp.Tool{Name: toolName(sc.name), Title: ann.Title, Description: desc, InputSchema: inputOf(c), Annotations: ann}
}

// inputOf is the JSON Schema of c's tool input: one property per flag c takes, and args for its words when its Use line names any.
// cobra's Args checks are functions, so how many words it takes is not in the schema: the command's own usage mistake answers a wrong count.
func inputOf(c *cobra.Command) map[string]any {
	props := map[string]any{}
	add := func(f *pflag.Flag) {
		if f.Hidden || slices.Contains(notTool, f.Name) {
			return
		}
		p := schemaOf(f)
		p["description"] = f.Usage
		props[f.Name] = p
	}
	c.NonInheritedFlags().VisitAll(add)
	c.InheritedFlags().VisitAll(add)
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

// runner runs a tool's command as the CLI runs it: this binary again, in the folder and the environment mcp has.
type runner struct {
	app      App
	site     Site
	exe      string
	contract string
	given    []string // the flags set on mcp itself, given first
}

func (r runner) handler(sc command, c *cobra.Command) mcp.ToolHandler {
	takesYes := c.Flag("yes") != nil
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if sc.feature != "" {
			if err := r.featureOn(sc); err != nil {
				return r.failed(err), nil
			}
		}
		words, err := wordsOf(c, req.Params.Arguments)
		if err != nil {
			return r.failed(err), nil
		}
		argv := append(strings.Fields(sc.name), r.given...)
		argv = append(argv, words...)
		argv = append(argv, "--output=json", "--contract="+r.contract)
		if sc.changes && takesYes {
			argv = append(argv, "--yes")
		}
		var stdout, stderr bytes.Buffer
		run := exec.CommandContext(ctx, r.exe, argv...)
		run.Stdout, run.Stderr = &stdout, &stderr
		runErr := run.Run()
		answer := bytes.TrimSpace(stdout.Bytes())
		var env map[string]any
		if json.Unmarshal(answer, &env) != nil {
			env = nil
		}
		if runErr == nil && env != nil {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(answer)}}, StructuredContent: env}, nil
		}
		if env != nil {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(answer)}}, StructuredContent: env, IsError: true}, nil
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
func (r runner) featureOn(sc command) error {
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

// wordsOf is a tool call's input as c's words: each flag as --name=value, one per value of a list, then args, after -- when one starts with a dash.
func wordsOf(c *cobra.Command, raw json.RawMessage) ([]string, error) {
	in := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(raw)) > 0 && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, problem.Fail(problem.TypeRefused, "", "the tool's input is not an object: "+err.Error())
		}
	}
	var flags, args []string
	for _, name := range slices.Sorted(maps.Keys(in)) {
		value := in[name]
		if name == argsProperty {
			if err := json.Unmarshal(value, &args); err != nil {
				return nil, problem.Fail(problem.TypeRefused, "", "args is a list of words: "+err.Error())
			}
			continue
		}
		f := c.Flag(name)
		if f == nil || f.Hidden || slices.Contains(notTool, name) {
			return nil, problem.Fail(problem.TypeRefused, "", fmt.Sprintf("%s takes no %s", c.CommandPath(), name))
		}
		var list []json.RawMessage
		if json.Unmarshal(value, &list) != nil {
			list = []json.RawMessage{value}
		}
		for _, one := range list {
			flags = append(flags, "--"+name+"="+plain(one))
		}
	}
	if slices.ContainsFunc(args, func(w string) bool { return strings.HasPrefix(w, "-") }) {
		args = append([]string{"--"}, args...)
	}
	return append(flags, args...), nil
}

// plain is a JSON value as a word: a string without its quotes, anything else as written.
func plain(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	return string(bytes.TrimSpace(v))
}
