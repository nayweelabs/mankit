package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/report"
	"go.naywee.com/mankit/v5/store"
)

// ConfigPath is the app's config.yaml over HTTP, the config door (ADR-S04).
const ConfigPath = "/api/config"

// ValuesPath is the values in use of the app's keys over HTTP, the read-only part of Settings that says where each came from.
const ValuesPath = ConfigPath + "/values"

// CheckPath is what config migrate would do to the app's config.yaml over HTTP, the answer `config check -o json` gives.
const CheckPath = ConfigPath + "/check"

// ReportsPath is the app's saved config migrate reports over HTTP, oldest first; ReportsPath/{name} is one of them.
const ReportsPath = ConfigPath + "/reports"

// The kinds of a saved migrate report's answer and of the list of them (contracts mankit/v7 migrate-report and migrate-report-list).
const (
	MigrateReportKind     = "MigrateReport"
	MigrateReportListKind = "MigrateReportList"
)

// MigrateReport is one saved config migrate report as contracts mankit/v7 migrate-report answers it: its folder's name beside the Report's fields.
type MigrateReport struct {
	Name string `json:"name"`
	report.Report
}

// MigrateReportList is every saved migrate report of the app, oldest first (contracts mankit/v7 migrate-report-list): each a MigrateReport, or an unreadableReport.
type MigrateReportList struct {
	Items []any `json:"items"`
}

// unreadableReport is a report List could not read, by its name and why.
type unreadableReport struct {
	Name    string `json:"name"`
	Problem string `json:"problem"`
}

// reportOf is rec as the answers give it: a MigrateReport, or an unreadableReport when its report.json could not be read.
func reportOf(rec report.Record) any {
	if rec.Problem != "" {
		return unreadableReport{Name: rec.Name, Problem: rec.Problem}
	}
	return MigrateReport{Name: rec.Name, Report: rec.Report}
}

// Routes are the config door on the app's server, which every app adds to its Site's routes with its settings.Door:
// GET ConfigPath answers ConfigFile, the file's text with each secret Hidden and its version; PUT ConfigPath takes {"text", "version"} and writes the text, whole, through the door's Write, the one the app's `config apply` takes too, and answers ConfigFile again.
// A PUT is checked before it is asked: one the door refuses (not a config it takes, the app's check, a Hidden with no value to keep) is answered 400 at its line, one sent on a file that changed since it was read 409 with reason changed, so a page offers to reload, and one that fails otherwise with its failure; none is asked, and nothing is written.
// Every other PUT asks, as a change to the system itself: serve asks it whatever the user's styles say, even never, and never remembers the answer, because the config holds those styles itself. It is Gated, so an app whose Styles say Never still has it asked.
// A request answered without a question writes nothing, refused with reason changed when it would now go through.
// GET CheckPath answers CheckKind, the Check `config check -o json` answers (contracts mankit/v5 and mankit/v7 config-check), for the app the config's folder names (configdoc.IDOf), each of the door's secret Keys and each secret-looking name Hidden; it writes nothing, and a file a newer release moved is refused as the CLI refuses it.
// GET ReportsPath answers MigrateReportListKind, the reports config migrate saved for the app the config's folder names (settings/report.List), and GET ReportsPath/{name} answers MigrateReportKind, one of them (report.Read): not_found for none of that name, refused for a name that is not one folder; each value is as migrate saved it, a secret's Hidden.
// GET ValuesPath answers ListKind as `config list` does in the app's mankit set (contracts mankit/v5 config-list, mankit/v6 with each row's group): each of the door's Keys with its value, its source and its default, a secret's value left out; the variables read are those of the app the config's folder names (settings.Door.Values), and no flag shows, as the server's own flags are not the config's.
func Routes(d settings.Door) []serve.Route {
	fallback := ask.Action{Type: ask.Settings, What: "replace this app's config.yaml with the text sent", Name: "config.yaml"}
	return []serve.Route{
		{Pattern: http.MethodGet + " " + ConfigPath, Handler: func(w http.ResponseWriter, r *http.Request) {
			f, err := d.Read()
			if err != nil {
				serve.WriteError(w, r, status(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, settings.FileKind, f)
		}},
		{Pattern: http.MethodGet + " " + ValuesPath, Handler: func(w http.ResponseWriter, r *http.Request) {
			path, rows, err := d.Values()
			if err != nil {
				serve.WriteError(w, r, status(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, ListKind, List{File: path, Rows: rows})
		}},
		{Pattern: http.MethodGet + " " + CheckPath, Handler: func(w http.ResponseWriter, r *http.Request) {
			c, err := checked(d, "", secrets(d.Keys))
			if err != nil {
				serve.WriteError(w, r, status(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, CheckKind, c)
		}},
		{Pattern: http.MethodGet + " " + ReportsPath, Handler: func(w http.ResponseWriter, r *http.Request) {
			id, err := reportsOf(d)
			var list []report.Record
			if err == nil {
				list, err = report.List(id)
			}
			if err != nil {
				serve.WriteError(w, r, status(err), err)
				return
			}
			out := MigrateReportList{Items: make([]any, len(list))}
			for i, rec := range list {
				out.Items[i] = reportOf(rec)
			}
			serve.Write(w, r, http.StatusOK, MigrateReportListKind, out)
		}},
		{Pattern: http.MethodGet + " " + ReportsPath + "/{name}", Handler: func(w http.ResponseWriter, r *http.Request) {
			id, err := reportsOf(d)
			var rec report.Record
			if err == nil {
				rec, err = report.Read(id, r.PathValue("name"))
			}
			if err != nil {
				serve.WriteError(w, r, status(err), err)
				return
			}
			serve.Write(w, r, http.StatusOK, MigrateReportKind, reportOf(rec))
		}},
		{
			Pattern: http.MethodPut + " " + ConfigPath,
			Command: "config apply",
			Machine: true,
			// Not a change to the system itself here, which would ask even a request the door refuses; ActionFor makes every PUT it takes one.
			Action: fallback,
			Gated:  true,
			ActionFor: func(r *http.Request) (ask.Action, bool) {
				// Any body the door does not take is answered before a question, as nothing would be written after it.
				if _, err := preparing(d, r); err != nil {
					return fallback, false
				}
				path := ""
				if d.Path != nil {
					path = d.Path()
				}
				return asking(fallback, path), true
			},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				p, err := preparing(d, r)
				if !serve.Asked(r) {
					err = serve.Unasked("the config", err)
				}
				if err == nil {
					err = d.Write(r.Context(), []byte(p.Text), p.Version)
				}
				if err != nil {
					serve.WriteError(w, r, status(err), err)
					return
				}
				f, err := d.Read()
				if err != nil {
					err = problem.Fail(problem.TypeFailed, "", "the config was written, but reading it back failed: "+err.Error())
					serve.WriteError(w, r, status(err), err)
					return
				}
				serve.Write(w, r, http.StatusOK, settings.FileKind, f)
			},
		},
	}
}

// reportsOf is the product ID whose migrate reports d's routes serve: the one the config's folder names (configdoc.IDOf).
func reportsOf(d settings.Door) (string, error) {
	path := ""
	if d.Path != nil {
		path = d.Path()
	}
	if path == "" {
		return "", settings.ErrNoConfigDir
	}
	return configdoc.IDOf(path), nil
}

// asking is the question of a PUT the door takes: a change to the system itself, naming the file when it is known.
func asking(a ask.Action, path string) ask.Action {
	a.System = true
	if path != "" {
		a.What = fmt.Sprintf("replace this app's config %s with the text sent, whole", path)
	}
	return a
}

// preparing is the PUT's body and the door's Prepare of it; a body that is not {"text", "version"} is refused.
func preparing(d settings.Door, r *http.Request) (settings.Put, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return settings.Put{}, problem.Fail(problem.TypeFailed, "", "nothing was written: the request body could not be read: "+err.Error())
	}
	var p settings.Put
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, problem.Fail(problem.TypeRefused, "", `nothing was written: the body is not {"text": "…", "version": "…"}: `+err.Error())
	}
	// The door's PUT always names the version it read, so a change made meanwhile is never written over.
	if p.Version == settings.AnyVersion {
		return p, problem.Fail(problem.TypeRefused, "", "nothing was written: send the version the config was read at, as GET "+ConfigPath+" gives it")
	}
	_, err = d.Prepare([]byte(p.Text), p.Version)
	return p, err
}

// status is the HTTP status of the door's err: 409 for a file that changed since it was read, else serve's.
func status(err error) int {
	var p *problem.Problem
	if errors.As(err, &p) && p.Type == problem.TypeRefused && p.Reason == store.ReasonChanged {
		return http.StatusConflict
	}
	return serve.StatusOf(err)
}
