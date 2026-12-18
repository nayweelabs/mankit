package diagnose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/build"
	"go.naywee.com/mankit/v5/desktop"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/store"
)

// Redacted stands in for every value the report leaves out.
const Redacted = "[redacted]"

// Folder is the folder in the app's data folder that holds its reports.
const Folder = "diagnostics"

// Report is what one run's report holds; its JSON is the .json file.
type Report struct {
	Tool        Tool       `json:"tool"`
	System      System     `json:"system"`
	Command     string     `json:"command"`
	Start       time.Time  `json:"start"`
	End         time.Time  `json:"end"`
	Millis      int64      `json:"durationMs"`
	Steps       []StepTime `json:"steps"`
	StepsLeft   int        `json:"stepsLeftOut,omitempty"` // steps past the cap, not kept
	Result      Result     `json:"result"`
	Paths       Paths      `json:"paths"`
	Settings    []Setting  `json:"settings"`
	Environment []Variable `json:"environment"`
	Facts       []any      `json:"facts"`
	LeftOut     []string   `json:"leftOut"`
}

// Tool is the program that ran.
type Tool struct {
	Name     string `json:"name"`
	ID       string `json:"id"`
	Version  string `json:"version"`
	Line     int    `json:"line"`
	Released bool   `json:"released"`
	Commit   string `json:"commit,omitempty"`
	Mankit   string `json:"mankit,omitempty"`
}

// System is the machine the program ran on.
type System struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
	WSL  bool   `json:"wsl"`
	Go   string `json:"go"`
}

// StepTime is one step a command marked with Step.
type StepTime struct {
	Name   string    `json:"name"`
	Start  time.Time `json:"start"`
	Millis int64     `json:"durationMs"`
	Error  string    `json:"error,omitempty"`
}

// Result is how the run ended: ok, or its error with the codes a program decides by (G-STACK-15).
type Result struct {
	OK    bool   `json:"ok"`
	Exit  int    `json:"exit"`
	Error string `json:"error,omitempty"`
	Codes []Code `json:"codes,omitempty"`
}

// Code is one problem's type and reason (contracts problem/v2).
type Code struct {
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

// Paths are the folders the app uses.
type Paths struct {
	Config  string `json:"config,omitempty"`
	Data    string `json:"data,omitempty"`
	Logs    string `json:"logs,omitempty"`
	File    string `json:"configFile,omitempty"`
	Project string `json:"project,omitempty"`
}

// Setting is one setting's value and where it came from, in G-STACK-19's order: flag, environment, config file, default.
type Setting struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

// Variable is one NW_ environment variable.
type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// leftOut is what every report says it does not hold.
var leftOut = []string{
	"the contents of every file",
	"the values of flags whose name holds token, key, secret or password",
	"the values of NW_ variables outside the safe list",
	"license keys and the license text",
	"the values of secret settings",
	"the home folder, written as ~",
}

// secretName is a flag, variable or setting name whose value is never written.
var secretName = regexp.MustCompile(`(?i)token|key|secret|password`)

// safeVariable says whether an NW_ variable's value is written as it is.
func safeVariable(name string) bool {
	if secretName.MatchString(name) {
		return false
	}
	return name == "NW_ACTOR" || strings.HasSuffix(name, "_DEBUG") || strings.HasSuffix(name, "_THEME") || strings.HasSuffix(name, "_BACKGROUND")
}

// wsl is the WSL check, a seam for tests.
var wsl = desktop.IsWSL

// Write writes r's report for cmd, which ended with exit code and err, to the app's data folder, keeps the last Kept, and gives the .json file's path.
func (r *Run) Write(cmd *cobra.Command, code int, err error) (string, error) {
	end := time.Now()
	a, hooks := current()
	root := cmd.Root()
	id := a.ID
	if id == "" {
		id = strings.TrimPrefix(root.Name(), "nw-")
	}
	rep := Report{
		Tool:        tool(root, a, id),
		System:      System{OS: runtime.GOOS, Arch: runtime.GOARCH, WSL: wsl(), Go: runtime.Version()},
		Start:       r.start.UTC(),
		End:         end.UTC(),
		Millis:      end.Sub(r.start).Milliseconds(),
		Result:      result(code, err),
		Paths:       paths(id, a),
		Environment: []Variable{},
		Facts:       []any{},
		LeftOut:     leftOut,
	}
	var hidden []string
	rep.Command, hidden = commandLine(cmd)
	r.mu.Lock()
	rep.Steps, rep.StepsLeft = slices.Clone(r.steps), r.dropped
	r.mu.Unlock()
	if rep.Steps == nil {
		rep.Steps = []StepTime{}
	}
	rep.Settings = settingsOf(cmd, id, a.Keys)
	vars, more := environment()
	rep.Environment, hidden = vars, append(hidden, more...)
	for _, f := range hooks {
		rep.Facts = append(rep.Facts, f())
	}
	body, jerr := json.MarshalIndent(rep, "", "  ")
	if jerr != nil {
		return "", jerr
	}
	body = scrub(append(body, '\n'), hidden)
	summary := scrub([]byte(summaryOf(rep)), hidden)
	return save(id, rep.Tool.Version, fileName(end, cmd), body, summary)
}

// tool is the program as its build says it.
func tool(root *cobra.Command, a App, id string) Tool {
	t := Tool{Name: root.Name(), ID: id, Version: a.Version, Line: build.Line(), Released: build.Released()}
	info, ok := debug.ReadBuildInfo()
	if t.Version == "" {
		t.Version = root.Version
	}
	if t.Version == "" && ok {
		t.Version = info.Main.Version
	}
	if !ok {
		return t
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			t.Commit = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				t.Commit += "+dirty"
			}
		}
	}
	for _, m := range info.Deps {
		if strings.HasPrefix(m.Path, "go.naywee.com/mankit/") {
			t.Mankit = m.Version
		}
	}
	return t
}

// result is the run's end, with the type and reason of every problem in err.
func result(code int, err error) Result {
	res := Result{OK: code == 0 && err == nil, Exit: code}
	if err == nil {
		return res
	}
	res.Error = err.Error()
	var many problem.Problems
	var one *problem.Problem
	switch {
	case errors.As(err, &many):
		for _, p := range many {
			res.Codes = append(res.Codes, Code{Type: p.Type, Reason: p.Reason})
		}
	case errors.As(err, &one):
		res.Codes = []Code{{Type: one.Type, Reason: one.Reason}}
	}
	return res
}

// paths are the app's folders; a folder that cannot be named is left empty.
func paths(id string, a App) Paths {
	var p Paths
	p.Config, _ = home.Product(id)
	p.Data, _ = home.ProductData(id)
	p.Logs, _ = home.ProductLogs(id)
	p.File = settings.Path(id, "")
	if a.Project != nil {
		p.Project = a.Project()
	}
	return p
}

// commandLine is the command as it was parsed, with the value of every flag named like a secret redacted, and the values it redacted.
func commandLine(cmd *cobra.Command) (string, []string) {
	words := []string{cmd.CommandPath()}
	var hidden []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		v := f.Value.String()
		switch {
		case secretName.MatchString(f.Name):
			hidden = append(hidden, v)
			words = append(words, "--"+f.Name+"="+Redacted)
		case f.Value.Type() == "bool" && v == "true":
			words = append(words, "--"+f.Name)
		default:
			words = append(words, "--"+f.Name+"="+v)
		}
	})
	return strings.Join(append(words, cmd.Flags().Args()...), " "), hidden
}

// settingsOf is every key of the app with its value and source; a secret's value is never written.
func settingsOf(cmd *cobra.Command, id string, keys []settings.Key) []Setting {
	out := []Setting{}
	if len(keys) == 0 {
		return out
	}
	rows, err := settings.Load(settings.Path(id, ""), keys)
	if err != nil {
		return append(out, Setting{Key: "config.yaml", Value: err.Error(), Source: "unread"})
	}
	prefix := "NW_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_"
	for i, row := range rows {
		s := Setting{Key: row.Key, Value: row.Value, Source: "default"}
		flag := cmd.Flags().Lookup(strings.ReplaceAll(row.Key, ".", "-"))
		variable := prefix + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(row.Key))
		if v, ok := os.LookupEnv(variable); ok {
			s.Value, s.Source = v, "environment"
		}
		switch {
		case flag != nil && flag.Changed:
			s.Value, s.Source = flag.Value.String(), "flag"
		case s.Source == "environment":
		case row.Set:
			s.Source = "config file"
		}
		if keys[i].Secret || secretName.MatchString(row.Key) {
			s.Value = Redacted
		}
		out = append(out, s)
	}
	return out
}

// environment is every NW_ variable, its value redacted unless the name is safe, and the values it redacted.
func environment() ([]Variable, []string) {
	out := []Variable{}
	var hidden []string
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, "NW_") {
			continue
		}
		if !safeVariable(name) {
			hidden = append(hidden, value)
			value = Redacted
		}
		out = append(out, Variable{Name: name, Value: value})
	}
	slices.SortFunc(out, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
	return out, hidden
}

// scrub takes every redacted value out of body wherever else it shows, such as inside an error, and writes the home folder as ~.
func scrub(body []byte, hidden []string) []byte {
	// Home first, so a hidden value that holds a path does not hide the paths around it; each hidden value is then looked for as home made it.
	short := func(b []byte) []byte { return b }
	if h, err := os.UserHomeDir(); err == nil && len(h) > 1 {
		short = func(b []byte) []byte { return bytes.ReplaceAll(b, []byte(filepath.Clean(h)), []byte("~")) }
	}
	body = short(body)
	for _, v := range hidden {
		// A short value would match ordinary text; only a value long enough to be a secret is searched for.
		if len(v) < 8 {
			continue
		}
		quoted, _ := json.Marshal(v)
		for _, form := range [][]byte{[]byte(v), bytes.Trim(quoted, `"`)} {
			body = bytes.ReplaceAll(body, form, []byte(Redacted))
			if s := short(form); len(s) >= 8 {
				body = bytes.ReplaceAll(body, s, []byte(Redacted))
			}
		}
	}
	return body
}

// summaryOf is the short .txt beside the report.
func summaryOf(r Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s (line %d, commit %s, mankit %s)\n", r.Tool.Name, r.Tool.Version, r.Tool.Line, r.Tool.Commit, r.Tool.Mankit)
	fmt.Fprintf(&b, "system: %s/%s wsl=%t\n", r.System.OS, r.System.Arch, r.System.WSL)
	fmt.Fprintf(&b, "command: %s\n", r.Command)
	fmt.Fprintf(&b, "took: %dms, %d steps\n", r.Millis, len(r.Steps))
	if r.Result.OK {
		fmt.Fprintln(&b, "result: ok")
	} else {
		fmt.Fprintf(&b, "result: failed (exit %d): %s\n", r.Result.Exit, r.Result.Error)
	}
	return b.String()
}

// unsafeName is what a report's file name never holds.
var unsafeName = regexp.MustCompile(`[^a-z0-9-]+`)

// fileName is the report's file name without its extension: the time, so names sort oldest first, then the command's words.
func fileName(at time.Time, cmd *cobra.Command) string {
	words := unsafeName.ReplaceAllString(strings.ToLower(strings.ReplaceAll(cmd.CommandPath(), " ", "-")), "")
	return at.UTC().Format("20060102-150405.000000000") + "-" + words
}

// save puts the report and its summary in the app's data folder, this user's alone, removes all but the last Kept, and gives the .json's path.
func save(id, version, base string, body, summary []byte) (string, error) {
	scope, err := store.Data(store.App{ID: id, Version: version})
	if err != nil {
		return "", err
	}
	defer scope.Close()
	dir, err := home.ProductData(id)
	if err != nil {
		return "", err
	}
	keys, err := scope.List(Folder)
	if err != nil {
		return "", err
	}
	var reports []string
	listed := map[store.Key]bool{}
	for _, k := range keys {
		listed[k] = true
		if s := string(k); strings.HasSuffix(s, ".json") {
			reports = append(reports, strings.TrimSuffix(s, ".json"))
		}
	}
	slices.Sort(reports)
	var drop []string
	if n := len(reports) - (Kept - 1); n > 0 {
		drop = reports[:n]
	}
	key := Folder + "/" + base
	err = scope.Change(context.Background(), Folder, "diagnose", func(tx store.Tx) error {
		for _, old := range drop {
			for _, ext := range []string{".json", ".txt"} {
				if k := store.Key(old + ext); listed[k] {
					if err := tx.Remove(k, store.Anything()); err != nil {
						return err
					}
				}
			}
		}
		if err := tx.Put(store.Key(key+".json"), body, store.Absent()); err != nil {
			return err
		}
		return tx.Put(store.Key(key+".txt"), summary, store.Absent())
	})
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.FromSlash(key)+".json"), nil
}
