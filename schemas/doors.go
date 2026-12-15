package schemas

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
)

// Path is the root of the files' schemas over HTTP.
const Path = "/api/schemas"

// Body is what POST Path/{file}/check takes: the text to check.
type Body struct {
	Text string `json:"text"`
}

// Routes are the thing schema on the app's server, which an app adds to its Site's routes beside mounting Command with the same door and files: files, and the config when door names its Schema (word Config).
// GET Path/{file} answers FileSchema as `schema show <file>` does; POST Path/{file}/check takes Body and answers FileCheck as `schema check <file>` does.
// Both only read: the check is a POST because a text is too long for an address, marked Reads, so it never asks and its tool changes nothing (G-STACK-13). An unknown file is not_found; a bad body refused.
// A word or path that is wrong is refused here, so the app does not start with it.
func Routes(door settings.Door, files Files) ([]serve.Route, error) {
	s, err := load(door, files)
	if err != nil {
		return nil, err
	}
	return []serve.Route{
		{Pattern: http.MethodGet + " " + Path + "/{file}", Command: "schema show", Handler: func(w http.ResponseWriter, r *http.Request) {
			answer, err := s.show(r.PathValue("file"))
			if err != nil {
				serve.WriteError(w, r, serve.StatusOf(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, SchemaKind, answer)
		}},
		{
			Pattern: http.MethodPost + " " + Path + "/{file}/check",
			Command: "schema check",
			Reads:   true,
			Handler: func(w http.ResponseWriter, r *http.Request) {
				answer, err := checkBody(s, r)
				if err != nil {
					serve.WriteError(w, r, serve.StatusOf(err), err)
					return
				}
				serve.Write(w, r, http.StatusOK, CheckKind, answer)
			},
		},
	}, nil
}

// checkBody is the check of the request's file and body, an unknown file found before the body is read.
func checkBody(s set, r *http.Request) (Check, error) {
	name := r.PathValue("file")
	if _, err := s.find(name); err != nil {
		return Check{}, err
	}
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
	return s.check(name, b.Text)
}

// Command is the thing schema of app a, printed through serve's Printer: `schema show <file>` and `schema check <file>`, the text from --text, --text-file or standard input; both only read, so neither asks.
// A check that finds problems answers them and fails as helpout.Printed, so the app exits 1.
// A word or path that is wrong is refused here, as Routes refuses it.
func Command(a serve.App, door settings.Door, files Files) (*cobra.Command, error) {
	s, err := load(door, files)
	if err != nil {
		return nil, err
	}
	cmd := &cobra.Command{Use: "schema", Short: "Show the schema of a file kept by hand, or check a text against it"}

	show := &cobra.Command{Use: "show <file>", Short: "Show a file's schema and every schema it reaches", Args: cobra.ExactArgs(1)}
	showOut := a.Printer(show)
	show.RunE = func(c *cobra.Command, args []string) error {
		if err := showOut.Check(); err != nil {
			return err
		}
		answer, err := s.show(args[0])
		if err != nil {
			return err
		}
		w := c.OutOrStdout()
		return showOut.Print(w, "", SchemaKind, answer, func(tw io.Writer) {
			fmt.Fprintf(w, "file: %s\nschema: %s\n", answer.File, answer.Schema)
			fmt.Fprintln(tw, "SCHEMAS")
			for _, id := range slices.Sorted(maps.Keys(answer.Schemas)) {
				fmt.Fprintln(tw, id)
			}
		})
	}

	var text, textFile string
	check := &cobra.Command{Use: "check <file>", Short: "Check a text as the file, from --text, --text-file or standard input, and list its problems by line", Args: cobra.ExactArgs(1)}
	check.Flags().StringVar(&text, "text", "", "the text to check")
	// The route's body text, so a tool over /mcp, which reads no file of the server's, takes the text.
	serve.RemoteFlag(check.Flags().Lookup("text"))
	check.Flags().StringVar(&textFile, "text-file", "", "the file whose text to check; standard input when neither is given")
	// A file it only reads, so the tool over standard input and output stays read-only.
	serve.ReadsFlag(check.Flags().Lookup("text-file"))
	check.MarkFlagsMutuallyExclusive("text", "text-file")
	checkOut := a.Printer(check)
	check.RunE = func(c *cobra.Command, args []string) error {
		if err := checkOut.Check(); err != nil {
			return err
		}
		if _, err := s.find(args[0]); err != nil {
			return err
		}
		if !c.Flags().Changed("text") {
			var err error
			if text, err = readText(c, textFile); err != nil {
				return err
			}
		}
		answer, err := s.check(args[0], text)
		if err != nil {
			return err
		}
		w := c.OutOrStdout()
		if err := checkOut.Print(w, "", CheckKind, answer, func(tw io.Writer) {
			if len(answer.Problems) == 0 {
				fmt.Fprintf(w, "%s: no problems\n", answer.File)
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
		return helpout.Printed{Err: problem.Fail(problem.TypeRefused, "", fmt.Sprintf("%s: %d problems", answer.File, len(answer.Problems)))}
	}
	cmd.AddCommand(show, check)
	return cmd, nil
}

// readText is the file at path, or standard input when path is empty.
func readText(c *cobra.Command, path string) (string, error) {
	if path != "" {
		b, err := os.ReadFile(path)
		return string(b), err
	}
	b, err := io.ReadAll(c.InOrStdin())
	return string(b), err
}
