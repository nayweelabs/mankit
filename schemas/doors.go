package schemas

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// Path is the root of the schemas over HTTP; CheckPath is the check of a text.
const (
	Path      = "/api/schemas"
	CheckPath = Path + "/check"
)

// Body is what POST CheckPath takes: the text to check.
type Body struct {
	Text string `json:"text"`
}

// DocumentRoutes are the thing schema on the app a's server, which an app adds to its Site's routes beside mounting DocumentCommand with the same door, docs and commands.
// GET Path?command=<command> answers what the command prints and GET Path?kind=[<apiVersion>:]<kind> a document's schema, as `schema show` does; POST CheckPath takes Body, and ?kind= for a text without a header, and answers DocumentCheck as `schema check` does.
// The document is one kind query, the --kind flag's value as typed, so both doors read it with the same function and a link reads like the command.
// Both only read: the check is a POST because a text is too long for an address, marked Reads, so it never asks and its tool changes nothing (G-STACK-13).
// A document or path that is wrong is refused here, so the app does not start with it.
func DocumentRoutes(a serve.App, door settings.Door, docs Documents, commands Commands) ([]serve.Route, error) {
	s, err := load(a.ID, door, docs, commands)
	if err != nil {
		return nil, err
	}
	return []serve.Route{
		{Pattern: http.MethodGet + " " + Path, Command: "schema show", Handler: func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			kind, answer, err := s.show(q.Get("command"), q.Get("kind"))
			if err != nil {
				serve.WriteError(w, r, serve.StatusOf(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, kind, answer)
		}},
		{
			Pattern: http.MethodPost + " " + CheckPath,
			Command: "schema check",
			Reads:   true,
			Handler: func(w http.ResponseWriter, r *http.Request) {
				answer, err := checkBody(s, r)
				if err != nil {
					serve.WriteError(w, r, serve.StatusOf(err), err)
					return
				}
				serve.Write(w, r, http.StatusOK, DocumentCheckKind, answer)
			},
		},
	}, nil
}

// Routes are DocumentRoutes of files, with the app's ID read from door's path.
//
// Deprecated: use DocumentRoutes, which names each document by apiVersion and kind and asks the app for its commands' schemas.
func Routes(door settings.Door, files Files) ([]serve.Route, error) {
	docs, err := documentsOf(files)
	if err != nil {
		return nil, err
	}
	id := ""
	if door.Path != nil {
		id = configdoc.IDOf(door.Path())
	}
	return DocumentRoutes(serve.App{ID: id}, door, docs, nil)
}

// checkBody is the check of the request's body as the document its header, or its kind query, names.
func checkBody(s set, r *http.Request) (Check, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return Check{}, problem.Fail(problem.TypeFailed, "", "the request body could not be read: "+err.Error())
	}
	var b Body
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return Check{}, problem.Fail(problem.TypeRefused, "", `the body is not {"text": "…"}: `+err.Error())
	}
	return s.check(b.Text, r.URL.Query().Get("kind"))
}

// kindUsage is the help of --kind on both commands.
const kindUsage = "a document kind, such as Config: alone the version this release writes, <apiVersion>:<kind> exactly that version"

// DocumentCommand is the thing schema of app a, printed through serve's Printer: `schema show --command <command>` or `--kind [<apiVersion>:]<kind>`, and `schema check [-f <file>|-] [--kind ...]` reading the document from the text's header; both only read, so neither asks.
// A check that finds problems answers them and fails as helpout.Printed, so the app exits 1.
// A document or path that is wrong is refused here, as DocumentRoutes refuses it.
func DocumentCommand(a serve.App, door settings.Door, docs Documents, commands Commands) (*cobra.Command, error) {
	s, err := load(a.ID, door, docs, commands)
	if err != nil {
		return nil, err
	}
	cmd := &cobra.Command{Use: "schema", Short: "Show a schema, or check a text against one"}

	var command, showKind string
	show := &cobra.Command{
		Use:   "show (--command <command> | --kind [<apiVersion>:]<kind>)",
		Short: "Show what a command prints with -o json, or the rules of a document and every schema they reach",
		Args:  cobra.NoArgs,
	}
	show.Flags().StringVar(&command, "command", "", "a command, as typed, such as \"config set\": the schema of what it prints with -o json")
	show.Flags().StringVar(&showKind, "kind", "", kindUsage)
	// The route's queries, so a tool over /mcp takes them.
	serve.RemoteFlag(show.Flags().Lookup("command"))
	serve.RemoteFlag(show.Flags().Lookup("kind"))
	showOut := a.Printer(show)
	show.RunE = func(c *cobra.Command, _ []string) error {
		if err := showOut.Check(); err != nil {
			return err
		}
		kind, answer, err := s.show(command, showKind)
		if err != nil {
			return err
		}
		w := c.OutOrStdout()
		return showOut.Print(w, "", kind, answer, func(tw io.Writer) {
			doc, ok := answer.(Schema)
			if !ok {
				body, _ := json.MarshalIndent(answer, "", "  ")
				fmt.Fprintf(w, "%s\n", body)
				return
			}
			fmt.Fprintf(w, "apiVersion: %s\nkind: %s\nschema: %s\n", doc.APIVersion, doc.Kind, doc.Schema)
			fmt.Fprintln(tw, "SCHEMAS")
			for _, id := range slices.Sorted(maps.Keys(doc.Schemas)) {
				fmt.Fprintln(tw, id)
			}
		})
	}

	var filename, checkKind string
	check := &cobra.Command{
		Use:   "check [-f <file>|-] [--kind [<apiVersion>:]<kind>]",
		Short: "Check a text against the schema of the document its header names, and list its problems by line",
		Long:  "check reads apiVersion and kind from the text itself; --kind is for a text that does not say them, and must agree with one that does.",
		Args:  cobra.NoArgs,
	}
	check.Flags().StringVarP(&filename, "filename", "f", "-", "the text to check: a file, or - for standard input")
	// A file or standard input: a tool on either door takes the text itself; the route, a read, keeps the tool read-only.
	serve.TextFlag(check.Flags().Lookup("filename"))
	check.Flags().StringVar(&checkKind, "kind", "", kindUsage)
	// The route's query, so a tool over /mcp takes it.
	serve.RemoteFlag(check.Flags().Lookup("kind"))
	checkOut := a.Printer(check)
	check.RunE = func(c *cobra.Command, _ []string) error {
		if err := checkOut.Check(); err != nil {
			return err
		}
		text, err := readText(c, filename)
		if err != nil {
			return err
		}
		answer, err := s.check(text, checkKind)
		if err != nil {
			return err
		}
		name := Document{answer.APIVersion, answer.Kind}.String()
		w := c.OutOrStdout()
		if err := checkOut.Print(w, "", DocumentCheckKind, answer, func(tw io.Writer) {
			if len(answer.Problems) == 0 {
				fmt.Fprintf(w, "%s: no problems\n", name)
				return
			}
			fmt.Fprintln(tw, "LINE\tPATH\tDETAIL")
			for _, p := range answer.Problems {
				fmt.Fprintf(tw, "%d\t%s\t%s\n", p.Line, p.Path, strings.ReplaceAll(p.Detail, "\n", " "))
			}
		}); err != nil || len(answer.Problems) == 0 {
			return err
		}
		// The answer lists the problems already, so the command only exits 1, as a script tells a good text from a bad one by it.
		return helpout.Printed{Err: problem.Fail(problem.TypeRefused, "", fmt.Sprintf("%s: %d problems", name, len(answer.Problems)))}
	}
	cmd.AddCommand(show, check)
	return cmd, nil
}

// Command is DocumentCommand of files.
//
// Deprecated: use DocumentCommand, which names each document by apiVersion and kind and asks the app for its commands' schemas.
func Command(a serve.App, door settings.Door, files Files) (*cobra.Command, error) {
	docs, err := documentsOf(files)
	if err != nil {
		return nil, err
	}
	return DocumentCommand(a, door, docs, nil)
}

// readText is the file at path, or standard input for -.
func readText(c *cobra.Command, path string) (string, error) {
	if path != "-" {
		b, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "", problem.Fail(problem.TypeNotFound, "", "no file "+path)
		}
		return string(b), err
	}
	b, err := io.ReadAll(c.InOrStdin())
	return string(b), err
}
