package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
)

// The kinds of the answers the commands print with -o json or yaml.
const (
	ServerKind     = "Server"
	ServerListKind = "ServerList"
	StoppedKind    = "StoppedList"
	LinkKind       = "Link"
)

// Commands are serve, the thing server and mcp for the app's root: open builds what serve and mcp serve, confirm (such as prefs.Asker.Ask) asks before a change.
func (a App) Commands(open func(*cobra.Command) (Site, error), confirm func(*cobra.Command, ask.Action) error) ([]*cobra.Command, error) {
	if err := a.check(); err != nil {
		return nil, err
	}
	// The app is named before any command runs, so the actor reads the app's own NW_{APP}_ACTOR_SOURCE (/mcp's child).
	actor.SetApp(a.ID)
	if open == nil || confirm == nil {
		return nil, errors.New("serve: Commands needs open, which builds what serve serves, and confirm, which asks before server stop and server token renew")
	}
	return []*cobra.Command{a.serveCommand(open), a.serverCommand(open, confirm), a.mcpCommand(open)}, nil
}

// The flags of a command that prints an answer: its format and the contract it answers in; mcp gives both to every command it runs.
const (
	outputFlag   = "output"
	contractFlag = "contract"
)

// printing are the flags of a command that prints an answer.
type printing struct {
	app      App
	output   string
	contract string
}

func (a App) printing(c *cobra.Command) *printing { return a.printingShort(c, "o") }

// printingShort is printing with -o's shorthand short, "" for none.
func (a App) printingShort(c *cobra.Command, short string) *printing {
	p := &printing{app: a}
	c.Flags().StringVarP(&p.output, outputFlag, short, "table", "output format: table, json or yaml")
	c.Flags().StringVar(&p.contract, contractFlag, "", "the contract version to answer with -o json or yaml, such as v1")
	return p
}

// print writes data as kind in the envelope for json and yaml, else as the table rows draws.
func (p *printing) print(w io.Writer, name, kind string, data any, rows func(io.Writer)) error {
	return p.printWith(w, name, kind, data, nil, rows)
}

// printWith is print with the problems the answer carries beside its data, in the envelope's errors; a table leaves them to the caller.
func (p *printing) printWith(w io.Writer, name, kind string, data any, problems []error, rows func(io.Writer)) error {
	if p.output == "table" {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		rows(tw)
		return tw.Flush()
	}
	if err := p.app.check(); err != nil {
		return err
	}
	contract, err := p.app.Contract(p.contract)
	if err != nil {
		return err
	}
	env := p.app.Answer(name, contract, kind, data)
	for _, err := range problems {
		env.Errors = append(env.Errors, problemOf(err))
	}
	return p.write(w, env)
}

// fail writes err as kind Error with json and yaml, in the contract asked; a table writes nothing and gives err back.
func (p *printing) fail(w io.Writer, name string, err error) error {
	if p.output == "table" {
		return err
	}
	if cerr := p.app.check(); cerr != nil {
		return cerr
	}
	contract, cerr := p.app.Contract(p.contract)
	if cerr != nil {
		return cerr
	}
	return p.write(w, p.app.Failure(name, contract, err))
}

// write writes env as JSON, or as YAML through its JSON.
func (p *printing) write(w io.Writer, env Envelope) error {
	if p.output == "json" {
		return Encode(w, env)
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	// Through its JSON, so the YAML has the envelope its contract names.
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	return helpout.Encode(w, "yaml", doc)
}

// check refuses an App serve cannot answer for, an unknown -o or a contract the app does not answer, before anything happens.
func (p *printing) check() error {
	if err := p.app.check(); err != nil {
		return err
	}
	if !slices.Contains([]string{"table", "json", "yaml"}, p.output) {
		return fmt.Errorf("unknown output %q (want table, json or yaml)", p.output)
	}
	_, err := p.app.Contract(p.contract)
	return err
}

func (a App) serveCommand(open func(*cobra.Command) (Site, error)) *cobra.Command {
	var (
		addr        string
		hosts       []string
		allowRemote bool
		detach      bool
	)
	c := &cobra.Command{
		Use:   "serve",
		Short: "Serve the web page and the API on one port",
		Long: `Serve the web page and the HTTP API on one port, on this machine's own address.

It answers only to this machine's own address (--host names another), and every
API request carries this machine's token, as Authorization: Bearer <token>. The
page opens from the link serve prints (` + "`server link`" + ` prints it again), which
leaves the token in a cookie. ` + "`server token renew`" + ` replaces the token without a
restart.

--addr binds this machine's own address only; another needs --allow-remote, as
every machine that reaches it can then try the token.

--detach returns to the prompt with the server still up, in its own session. It
waits until the server serves, so an address in use fails the command. ` + "`server list`" + `
lists the detached servers and ` + "`server stop`" + ` stops one.

It also serves the Model Context Protocol at /mcp, behind the same token, as the
enterprise feature mcp: ` + "`mcp --help`" + ` says how to use it from an assistant elsewhere.
The app's flags given to serve, such as where its data is, are given to every
command a tool runs, and no tool can change them.`,
		Args: cobra.NoArgs,
	}
	out := a.printing(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.check(); err != nil {
			return err
		}
		if !allowRemote && !loopback(addr) {
			return fmt.Errorf("%s is reachable from other machines; serve binds this machine's own address only, unless --allow-remote", addr)
		}
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		child := os.Getenv(detachedEnv) != ""
		// Only a detached child logs to a file; any other server logs to stdout, so it has no log path.
		logPath := ""
		if child {
			logPath = os.Getenv(logEnv)
		}
		// Read once, so a server this child starts later is not taken for a detached child itself.
		os.Unsetenv(detachedEnv)
		os.Unsetenv(logEnv)
		if detach && !child {
			return a.detach(cmd, out, dir, addr)
		}
		site, err := open(cmd)
		if err != nil {
			return err
		}
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("cannot listen on %s: %w", addr, err)
		}
		bound := ln.Addr().String()
		if logPath != "" {
			// The log was named for the address asked for; port 0 binds another, and the log follows the address bound.
			if named := filepath.Join(filepath.Dir(logPath), logName(bound)); named != logPath && os.Rename(logPath, named) == nil {
				logPath = named
			}
		}
		log, closeLog, err := a.logger(cmd, site, child, logPath, dir)
		if err != nil {
			ln.Close()
			return err
		}
		defer closeLog()
		if site.Log == nil {
			site.Log = logs.Writer(log, slog.LevelError)
		}
		newest, _ := a.Contract("")
		given, names := servedFlags(cmd)
		r, err := a.mcpRunner(site, newest, given, names)
		if err != nil {
			ln.Close()
			return err
		}
		handler, err := a.handler(site, hosts, func(all []mounted) http.Handler { return a.mcpHTTP(cmd.Root(), all, r) }, logPath)
		if err != nil {
			ln.Close()
			return err
		}
		if err := a.logBroken(log, site.Features); err != nil {
			ln.Close()
			return err
		}
		// Only a server keeps an event history, never a CLI process (ADR-E10); stopped before the log closes, so what it says at the end is written.
		unrecord, err := a.record(site, log, bound)
		if err != nil {
			ln.Close()
			return err
		}
		defer unrecord()
		if site.Logged != nil {
			site.Logged(log, logPath)
		}
		if site.Started != nil {
			site.Started(log)
		}
		defer running(cmd.Context(), site.Running, log)()
		// Every server leaves a record, in the foreground too (ADR-S12); a crash leaves it behind, which is why nothing believes one without asking its address.
		rec := record{
			APIVersion: recordAPIVersion(), Kind: recordKind,
			Metadata: recordMetadata{App: a.ID, Addr: bound, PID: os.Getpid()},
			Spec:     recordSpec{Name: site.Name, Version: a.Version, StartedAt: time.Now().UTC(), Log: logPath, Detached: child},
		}
		if err := a.save(dir, rec); err != nil {
			ln.Close()
			return err
		}
		// The record goes before the listener closes, so once its address refuses, the server writes nothing more: a server stop that saw it stop finds the record gone.
		var forget sync.Once
		drop := func() { forget.Do(func() { _ = a.removeRecord(dir, bound) }) }
		defer drop()
		log.Info("serving on "+bound, "url", "http://"+bound, "detached", child, "stop", a.command()+" server stop "+bound)
		// The link carries the token, so it goes only to a person at a terminal, never into a log.
		if w := cmd.OutOrStdout(); !child && logs.Terminal(w) {
			token, err := a.readToken(dir)
			if err != nil {
				ln.Close()
				return err
			}
			fmt.Fprintf(w, "open: %s\npress ctrl-c to stop\n", a.openHint(bound, token))
		} else if !child {
			log.Info(a.linkCommandFor(bound)+" prints the link that opens the page", "link", strings.Trim(a.linkCommandFor(bound), "`"))
		}
		return run(cmd.Context(), &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
			// What net/http says, a broken request say, goes to the log without a secret.
			ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError)}, ln, drop)
	}
	c.Flags().StringVar(&addr, "addr", a.Addr, "address to bind (this machine's own address by default)")
	c.Flags().StringSliceVar(&hosts, "host", nil, "a name besides localhost this server answers to, such as a tunnel's host name; a name given here is taken over https only")
	c.Flags().BoolVar(&allowRemote, "allow-remote", false, "let --addr be an address other machines reach; they still need the token, sent over https, as plain http from another machine is refused")
	c.Flags().BoolVarP(&detach, "detach", "d", false, "run in the background and return to the prompt; see server list")
	return c
}

// logBroken says at start, one record each, which features are on but miss values, so the owner sees why they answer feature_needs_values.
func (a App) logBroken(log *slog.Logger, list *features.List) error {
	if list == nil {
		return nil
	}
	broken, err := list.Broken()
	if err != nil {
		return err
	}
	for _, s := range broken {
		missing := &features.NeedsValues{ID: s.ID, Missing: s.Missing}
		log.Warn("a feature is on but cannot run; the rest serves", "problem", problem.Fail(problem.TypeFailed, features.ReasonNeedsValues, missing.Error()))
	}
	return nil
}

// logger is where a server logs (G-STACK-8): its file in the logs folder when detached, else stdout; with the Site's Telemetry, every record is also sent there (ADR-E5). close flushes and closes both.
func (a App) logger(cmd *cobra.Command, site Site, child bool, logPath, servers string) (*slog.Logger, func(), error) {
	var w io.Writer = cmd.OutOrStdout()
	var file *logs.File
	var lim retention.Limits
	if child && logPath != "" {
		var err error
		if lim, err = a.LogLimits(); err != nil {
			return nil, nil, err
		}
		f, err := logs.Open(logPath)
		if err != nil {
			return nil, nil, fmt.Errorf("cannot open the log %s: %w", logPath, err)
		}
		file, w = f, f
		// What the server says before it logs, a crash say, follows the file across its rotations.
		if err := f.TakeStd(); err != nil {
			f.Close()
			return nil, nil, err
		}
	}
	ctx := context.Background()
	var exp slog.Handler
	stop := func(context.Context) error { return nil }
	if site.Telemetry != nil {
		var err error
		if exp, stop, err = site.Telemetry(ctx); err != nil {
			if file != nil {
				file.Close()
			}
			return nil, nil, err
		}
	}
	var more []slog.Handler
	if exp != nil {
		more = append(more, exp)
	}
	log := logs.New(w, a.ID, a.Version, more...)
	// Only a server that writes a log file keeps the logs folder within its limits (ADR-E10).
	unkeep := func() {}
	if file != nil {
		unkeep = keepLogs(log, file, lim, servers)
	}
	return log, func() {
		unkeep()
		_ = stop(ctx)
		if file != nil {
			file.Close()
		}
	}, nil
}

// runningStopFor is how long serve waits at its stop for Site.Running to return, so one that never returns cannot hold the server open.
const runningStopFor = 5 * time.Second

// running starts fn beside the server, nil starting nothing, a panic in it logged so the rest serves; the stop it gives ends fn's context and waits up to runningStopFor for fn to return.
func running(ctx context.Context, fn func(context.Context, *slog.Logger), log *slog.Logger) (stop func()) {
	if fn == nil {
		return func() {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if p := recover(); p != nil {
				log.Error("what runs beside the server stopped on a panic; the rest serves", "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			}
		}()
		fn(ctx, log)
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(runningStopFor):
			log.Warn("what runs beside the server did not return within " + runningStopFor.String() + " of the stop; the server stops without it")
		}
	}
}

// run serves on ln until ctx ends or a signal comes, then runs before and shuts down gracefully so no write is cut off.
func run(ctx context.Context, srv *http.Server, ln net.Listener, before func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	StopOnShutdown(srv)
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		before()
		shutdown, cancel := context.WithTimeout(context.Background(), shutdownFor)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

// detach starts this binary again with the same command and the flags this process parsed, and reports the server once it serves.
func (a App) detach(cmd *cobra.Command, out *printing, dir, addr string) error {
	recs, err := readRecords(dir)
	if err != nil {
		return err
	}
	if held, err := a.find(recs, addr); err == nil && !a.probe(addr, probeWait).refused {
		return fmt.Errorf("a server is already on %s (pid %d); `%s server stop %s` stops it", addr, held.Metadata.PID, a.command(), addr)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot find this binary to start it again: %w", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	logDir, err := a.LogsFolder()
	if err != nil {
		return err
	}
	logPath := filepath.Join(logDir, logName(addr))
	rec, err := spawn(exe, childArgs(cmd), wd, dir, logPath)
	if err != nil {
		return err
	}
	// The link carries the token, so it goes only to a person at a terminal; elsewhere the table names the command that prints it.
	open := a.linkCommandFor(rec.Metadata.Addr) + " prints the link"
	if logs.Terminal(cmd.OutOrStdout()) {
		token, err := a.readToken(dir)
		if err != nil {
			return err
		}
		open = a.openHint(rec.Metadata.Addr, token)
	}
	return out.print(cmd.OutOrStdout(), rec.Spec.Name, ServerKind, rec, func(w io.Writer) {
		fmt.Fprintf(w, "%s serving on http://%s\n", a.command(), rec.Metadata.Addr)
		fmt.Fprintf(w, "open:\t%s\npid:\t%d\nlog:\t%s\nstop:\t%s server stop %s\n", open, rec.Metadata.PID, rec.Spec.Log, a.command(), rec.Metadata.Addr)
	})
}

// childArgs is cmd's path under the root and every flag set on it but --detach and the printing ones.
func childArgs(cmd *cobra.Command) []string {
	args := strings.Fields(cmd.CommandPath())[1:]
	cmd.Flags().Visit(func(f *pflag.Flag) {
		switch f.Name {
		case "detach", outputFlag, contractFlag:
			return
		}
		if s, ok := f.Value.(pflag.SliceValue); ok {
			for _, v := range s.GetSlice() {
				args = append(args, "--"+f.Name+"="+v)
			}
			return
		}
		args = append(args, "--"+f.Name+"="+f.Value.String())
	})
	return args
}

// serverCommand is the thing server: list, stop, link, logs, events and token renew.
func (a App) serverCommand(open func(*cobra.Command) (Site, error), confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	server := &cobra.Command{Use: "server", Short: "The servers of this app on this machine"}
	token := a.tokenCommand(open, confirm)
	server.AddCommand(a.listCommand(), a.stopCommand(confirm), a.linkCommand(open), a.logsCommand(), a.eventsCommand(), token)
	return server
}

func (a App) listCommand() *cobra.Command {
	c := &cobra.Command{
		Use:   "list",
		Short: "List the servers on this machine",
		Long: `List every server of this app on this machine, in the foreground or detached
(serve --detach), and say which, with where each detached one logs
(` + "`server logs`" + ` prints it).

A record is a claim, not proof, so every one is asked as it is listed, and a
record whose address refuses a connection is removed.

--check, for a health check, fails unless at least one server is listed and every
one listed answers: the list is the same, and the answer's errors say why.

--check <addr> asks only the server at addr, at loopback when it is on every
address, and removes no record: for a container's health check, where the
records folder is shared with servers it cannot reach. It lists the records for
that address and fails unless the server answers.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
				return err
			}
			if len(args) == 0 {
				return nil
			}
			if on, _ := cmd.Flags().GetBool("check"); !on {
				return fmt.Errorf("an address is taken only with --check, as in `%s server list --check %s`", a.command(), args[0])
			}
			if _, port, err := net.SplitHostPort(args[0]); err != nil || port == "" {
				return fmt.Errorf("%q is not an address: --check takes host:port, as in `%s server list --check 127.0.0.1:5173`", args[0], a.command())
			}
			return nil
		},
	}
	out := a.printing(c)
	var check bool
	c.Flags().BoolVar(&check, "check", false, "fail unless at least one server is listed and every one answers, or, with an address, unless that server answers")
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := out.check(); err != nil {
			return err
		}
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		var live []status
		var problems []error
		if len(args) == 1 {
			var answering bool
			if live, answering, err = a.one(dir, args[0]); err != nil {
				return err
			}
			if !answering {
				problems = []error{problem.Fail(problem.TypeNotFound, ReasonNotAnswering, fmt.Sprintf("%s does not answer", args[0]))}
			}
		} else {
			if live, err = a.live(dir); err != nil {
				return err
			}
			if check {
				if failed := checked(live); failed != nil {
					problems = []error{failed}
				}
			}
		}
		if err := out.printWith(cmd.OutOrStdout(), "", ServerListKind, statuses(live), problems, func(w io.Writer) {
			if len(live) == 0 && len(args) == 1 {
				fmt.Fprintf(w, "no record names %s\n", args[0])
				return
			}
			if len(live) == 0 {
				fmt.Fprintf(w, "no server is running; `%s serve --detach` starts one\n", a.command())
				return
			}
			fmt.Fprintln(w, "ADDRESS\tNAME\tPID\tUP\tVERSION\tDETACHED\tANSWERING\tLOG")
			for _, s := range live {
				r := s.Record
				// A foreground server logs to its own terminal, so it has no file to show.
				log := r.Spec.Log
				if log == "" {
					log = "-"
				}
				fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\t%t\t%t\t%s\n", r.Metadata.Addr, r.Spec.Name, r.Metadata.PID,
					time.Since(r.Spec.StartedAt).Round(time.Second), r.Spec.Version, r.Spec.Detached, s.Answering, log)
			}
		}); err != nil || len(problems) == 0 {
			return err
		}
		if out.output == "table" {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s server list --check: %v\n", a.command(), problems[0])
		}
		return helpout.Printed{Err: problems[0]}
	}
	return c
}

// checked is why server list --check fails on live: no server listed, or one that does not answer; nil when every listed one answers.
func checked(live []status) error {
	var silent []string
	for _, s := range live {
		if !s.Answering {
			silent = append(silent, s.Record.Metadata.Addr)
		}
	}
	switch {
	case len(live) == 0:
		return problem.Fail(problem.TypeNotFound, ReasonNoneListed, "no server is listed")
	case len(silent) > 0:
		return problem.Fail(problem.TypeNotFound, ReasonNotAnswering, fmt.Sprintf("%d of %d servers do not answer: %s", len(silent), len(live), strings.Join(silent, ", ")))
	}
	return nil
}

func (a App) stopCommand(confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "stop [addr|name]",
		Short: "Stop a server",
		Long: `Stop a server, detached or in the foreground, named by its address or by the
name of what it serves; --all stops every one.

It sends SIGTERM, which serve answers by shutting down gracefully, and never
escalates to a kill. A record whose server is already gone is removed and said
so. It asks first, as a change of type run.`,
		Args: cobra.MaximumNArgs(1),
	}
	out := a.printing(c)
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := out.check(); err != nil {
			return err
		}
		if all == (len(args) == 1) {
			return errors.New("give an address or a name, or --all, not both")
		}
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		targets, err := readRecords(dir)
		if err != nil {
			return err
		}
		if !all {
			one, err := a.find(targets, args[0])
			if err != nil {
				return err
			}
			targets = []record{one}
		}
		if len(targets) == 0 {
			return fmt.Errorf("no server is recorded; `%s server list` lists them", a.command())
		}
		addrs := make([]string, 0, len(targets))
		for _, r := range targets {
			addrs = append(addrs, r.Metadata.Addr)
		}
		if err := confirm(cmd, ask.Action{Type: ask.Run, What: "stop the " + a.command() + " server at " + strings.Join(addrs, ", ")}); err != nil {
			return err
		}
		// Every target is tried even when one fails, so no one has to work out which are still up.
		results := []stopped{}
		var failures []error
		for _, r := range targets {
			res, err := a.stop(dir, r)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			results = append(results, res)
		}
		if err := out.print(cmd.OutOrStdout(), "", StoppedKind, results, func(w io.Writer) {
			for _, res := range results {
				if res.Stale {
					fmt.Fprintf(w, "%s\twas not running; its record is removed\n", res.Addr)
					continue
				}
				fmt.Fprintf(w, "%s\tstopped (pid %d)\n", res.Addr, res.PID)
			}
		}); err != nil {
			return err
		}
		return errors.Join(failures...)
	}
	c.Flags().BoolVar(&all, "all", false, "stop every server")
	ask.Flag(c)
	return c
}

func (a App) tokenCommand(open func(*cobra.Command) (Site, error), confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	c := &cobra.Command{
		Use:   "token",
		Short: "The token every server of this app on this machine asks for",
		Long: `The token every server of this app on this machine asks for. It stays in this
app's data folder and is never printed alone: every page and client gets in
through the link ` + "`server link`" + ` prints.`,
		Args: cobra.NoArgs,
	}
	c.AddCommand(a.renewCommand(open, confirm))
	return c
}

func (a App) renewCommand(open func(*cobra.Command) (Site, error), confirm func(*cobra.Command, ask.Action) error) *cobra.Command {
	c := &cobra.Command{
		Use:   "renew",
		Short: "Replace the token with a new one, without restarting the servers",
		Long: `Replace this machine's token with a new one and print the links into every
running server with it, as ` + "`server link`" + ` prints them: its page and its MCP door,
the server on ` + a.Addr + ` first. A server on an address other machines reach gets
no link, only why, since the token would travel unencrypted:
` + "`server link --base https://<address>`" + ` prints its links. With no server
running, or none a link can reach, the links are for ` + a.Addr + `, and a line says why.
--base starts the links as server link's does, and the same rule holds:
a link that would send the token unencrypted is refused.

Every running server takes the new token on its next request and refuses the
old one from then on, so every open page and every client needs the new link.
It asks for the name first, as a change to the system itself; --yes skips the
question.`,
		Args: cobra.NoArgs,
	}
	out := a.printing(c)
	var base string
	c.Flags().StringVar(&base, "base", "", "the scheme and host the link starts with, such as https://board.example.com (default: http:// and the app's address)")
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.check(); err != nil {
			return err
		}
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		// Before anything changes: a link that would show the token unencrypted is refused, and the token stays as it is.
		starts, notes, err := a.liveStarts(dir, base)
		if err != nil {
			return err
		}
		if err := confirm(cmd, ask.Action{
			Type:   ask.Connect,
			What:   "renew the token of every " + a.command() + " server on this machine: every open page and client needs the new link",
			Name:   a.command(),
			System: true,
		}); err != nil {
			return err
		}
		token, err := a.renewToken(dir)
		if err != nil {
			return err
		}
		links := a.links(cmd, open, starts, token)
		return out.print(cmd.OutOrStdout(), "", LinkKind, linkData{Links: links}, func(w io.Writer) {
			printLinks(w, links)
			for _, n := range notes {
				fmt.Fprintln(w, n)
			}
		})
	}
	ask.Flag(c)
	return c
}

// loopback reports whether addr binds this machine's own address only.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Printer prints a command's answer the way serve's own commands do: rows as a table, or the envelope with -o json or yaml, in the contract asked with --contract; another package's command, such as `queue show`, uses it.
type Printer struct{ p *printing }

// Printer gives c the -o and --contract flags and prints its answer.
func (a App) Printer(c *cobra.Command) Printer { return Printer{a.printing(c)} }

// PrinterShort is Printer with -o's shorthand short, "" for none, for a command under a parent that already has another -o.
func (a App) PrinterShort(c *cobra.Command, short string) Printer {
	return Printer{a.printingShort(c, short)}
}

// Check refuses an App serve cannot answer for, such as one whose contract names no Org, an unknown -o or a contract the app does not answer, before anything happens.
func (p Printer) Check() error { return p.p.check() }

// Print writes data as kind in the envelope for json and yaml, else as the table rows draws.
func (p Printer) Print(w io.Writer, name, kind string, data any, rows func(io.Writer)) error {
	return p.p.print(w, name, kind, data, rows)
}

// Asked writes the Question an *ask.Asked err carries with -o json or yaml, the same answer a 428 carries, and gives err back, so the command still exits 3; any other err, or a table, it gives back untouched, the refusal's text saying how to answer.
// In a contract before envelope/v3, whose Question has no style choose, it writes nothing and gives the unsupported_contract Problem naming the contracts that can, as serve's 406 does.
func (p Printer) Asked(w io.Writer, err error) error {
	var asked *ask.Asked
	if !errors.As(err, &asked) || p.p.output == "table" {
		return err
	}
	if cerr := p.p.app.check(); cerr != nil {
		return cerr
	}
	contract, cerr := p.p.app.Contract(p.p.contract)
	if cerr != nil {
		return cerr
	}
	if cerr := p.p.app.choosable(contract); cerr != nil {
		return cerr
	}
	if werr := p.p.write(w, p.p.app.question("", contract, asked.Question)); werr != nil {
		return werr
	}
	return err
}

// Fail writes err as kind Error with -o json or yaml, in the contract asked with --contract, each problem of a problem.Problems in errors; nil once written, so the caller keeps err for its exit code.
// With a table it writes nothing and gives err back for the caller to report.
func (p Printer) Fail(w io.Writer, name string, err error) error {
	return p.p.fail(w, name, err)
}
