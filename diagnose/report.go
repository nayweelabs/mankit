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

// Redacted stands in for a value the report leaves out of its text: a secret flag's value or argument in the command line, and a redacted value wherever else it shows.
const Redacted = "[redacted]"

// Folder is the folder in the app's data folder that holds its reports.
const Folder = "diagnostics"

// APIVersion and Kind name the report's form: contracts mankit/v5 diagnostics-report.schema.json says what every field means.
const (
	APIVersion = "naywee/mankit/diagnostics/v1"
	Kind       = "DiagnosticsReport"
)

// Report is one run's report, the document DiagnosticsReport; its JSON is the .json file.
type Report struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
}

// Metadata names the report and the tool that wrote it.
type Metadata struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Tool    string    `json:"tool"`
	Version string    `json:"version"`
}

// Spec is the run.
type Spec struct {
	Environment  Environment    `json:"environment"`
	Command      Command        `json:"command"`
	Steps        []StepTime     `json:"steps"`
	StepsLeftOut int            `json:"stepsLeftOut,omitempty"`
	Result       Result         `json:"result"`
	Paths        Paths          `json:"paths"`
	Settings     []Setting      `json:"settings"`
	Variables    []Variable     `json:"variables"`
	Facts        map[string]any `json:"facts"`
	LeftOut      []string       `json:"leftOut"`
}

// Environment is the machine and the build the command ran on.
type Environment struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	WSL      bool   `json:"wsl"`
	Go       string `json:"go"`
	Line     int    `json:"line"`
	Released bool   `json:"released"`
	Commit   string `json:"commit,omitempty"`
	Mankit   string `json:"mankit,omitempty"`
}

// Command is the command that ran and how long it took.
type Command struct {
	Program string    `json:"program"`
	Line    string    `json:"line"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Millis  int64     `json:"durationMs"`
}

// StepTime is one step a command marked with Step.
type StepTime struct {
	Name   string    `json:"name"`
	Start  time.Time `json:"start"`
	Millis int64     `json:"durationMs"`
	Error  string    `json:"error,omitempty"`
}

// Result is how the run ended.
type Result struct {
	OK    bool   `json:"ok"`
	Exit  int    `json:"exit"`
	Error string `json:"error,omitempty"`
	Codes []Code `json:"codes,omitempty"`
}

// Code is one problem's type and reason.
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

// The sources of a setting's value, strongest first (G-STACK-19).
const (
	SourceFlag        = "flag"
	SourceEnvironment = "environment"
	SourceFile        = "file"
	SourceDefault     = "default"
)

// Setting is one setting's value and where it came from; Value is nil when it is redacted.
type Setting struct {
	Key      string  `json:"key"`
	Value    *string `json:"value,omitempty"`
	Source   string  `json:"source"`
	Redacted bool    `json:"redacted"`
}

// Variable is one NW_ environment variable; Value is nil when it is redacted.
type Variable struct {
	Name     string  `json:"name"`
	Value    *string `json:"value,omitempty"`
	Redacted bool    `json:"redacted"`
}

// leftOut is what every report says it does not hold.
var leftOut = []string{
	"the contents of every file",
	"the values of flags whose name holds token, key, secret, password, passwd, pass, auth, credential or license",
	"the arguments a command marks secret, such as a license key",
	"the user and password of a URL",
	"the values of NW_ variables outside the safe list",
	"license keys and the license text",
	"the values of secret settings",
	"the home folder, written as ~",
}

// secretName is a flag, variable or setting name whose value is never written.
var secretName = regexp.MustCompile(`(?i)token|key|secret|pass|auth|credential|license`)

// urlUser is the user and password of a URL, after its scheme.
var urlUser = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/?#@\s]+)@`)

// withoutUser is s with the user and password of every URL in it taken out, and what it took out.
func withoutUser(s string) (string, []string) {
	var taken []string
	for _, m := range urlUser.FindAllStringSubmatch(s, -1) {
		taken = append(taken, m[2])
	}
	return urlUser.ReplaceAllString(s, "$1"), taken
}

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
	a, hook := current()
	root := cmd.Root()
	id := a.ID
	if id == "" {
		id = strings.TrimPrefix(root.Name(), "nw-")
	}
	env, version := environmentOf(root, a)
	line, hidden := commandLine(cmd, a.Keys)
	spec := Spec{
		Environment: env,
		Command:     Command{Program: root.Name(), Line: line, Start: r.start.UTC(), End: end.UTC(), Millis: end.Sub(r.start).Milliseconds()},
		Result:      result(code, err),
		Paths:       paths(id, a),
		Facts:       map[string]any{},
		LeftOut:     slices.Clone(leftOut),
	}
	r.mu.Lock()
	spec.Steps, spec.StepsLeftOut = slices.Clone(r.steps), r.dropped
	r.mu.Unlock()
	if spec.Steps == nil {
		spec.Steps = []StepTime{}
	}
	set, fromSettings, unread := settingsOf(cmd, id, a.Keys)
	spec.Settings = set
	if unread != nil {
		spec.LeftOut = append(spec.LeftOut, "the settings, as config.yaml could not be read: "+unread.Error())
	}
	vars, fromVariables := variables()
	spec.Variables = vars
	hidden.values = append(hidden.values, fromSettings.values...)
	hidden.values = append(hidden.values, fromVariables.values...)
	if hook.f != nil {
		if f, ferr := factsOf(hook); ferr != nil {
			spec.LeftOut = append(spec.LeftOut, "the app's facts, as they could not be written: "+ferr.Error())
		} else {
			spec.Facts[id] = f
		}
	}
	base := fileName(end, cmd)
	rep := Report{APIVersion: APIVersion, Kind: Kind, Metadata: Metadata{ID: base, Time: end.UTC(), Tool: id, Version: version}, Spec: spec}
	body, jerr := scrub(rep, hidden)
	if jerr != nil {
		return "", jerr
	}
	summary := []byte(hidden.text(summaryOf(rep)))
	return save(id, version, base, body, summary)
}

// environmentOf is the machine and the build as the build information says them, and the app's version.
func environmentOf(root *cobra.Command, a App) (Environment, string) {
	e := Environment{OS: runtime.GOOS, Arch: runtime.GOARCH, WSL: wsl(), Go: runtime.Version(), Line: build.Line(), Released: build.Released()}
	version := a.Version
	if version == "" {
		version = root.Version
	}
	info, ok := debug.ReadBuildInfo()
	if version == "" && ok {
		version = info.Main.Version
	}
	if version == "" {
		version = "(devel)"
	}
	if !ok {
		return e, version
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			e.Commit = s.Value
		case "vcs.modified":
			if s.Value == "true" && e.Commit != "" {
				e.Commit += "+dirty"
			}
		}
	}
	for _, m := range info.Deps {
		if strings.HasPrefix(m.Path, "go.naywee.com/mankit/") {
			e.Mankit = m.Version
		}
	}
	return e, version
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

// authValue is a value that carries a credential whatever its flag is named: an Authorization or Cookie header, a header named like X-Api-Token, apikey, Client-Secret or Set-Cookie, or a bearer token.
var authValue = regexp.MustCompile(`(?i)^\s*([a-z0-9-]*(authorization|token|key|secret|cookie)\s*:|bearer\s)`)

// credential is v when it carries a credential (authValue), with its token part alone, the text after the colon or after Bearer, so an error that quotes only the token is scrubbed too; nil when it carries none.
func credential(v string) []string {
	if !authValue.MatchString(v) {
		return nil
	}
	out := []string{v}
	rest := v
	if _, after, ok := strings.Cut(v, ":"); ok {
		rest = strings.TrimSpace(after)
		out = append(out, rest)
	}
	if m := bearer.FindStringSubmatch(rest); m != nil {
		out = append(out, m[1])
	}
	return out
}

// bearer is a bearer token, the word in any case.
var bearer = regexp.MustCompile(`(?i)^\s*bearer\s+(\S+)`)

// items is each value of f: each item of a repeatable flag such as --token a --token b, else its one value.
func items(f *pflag.Flag) []string {
	if sv, ok := f.Value.(pflag.SliceValue); ok {
		return sv.GetSlice()
	}
	return []string{f.Value.String()}
}

// credentials are the credentials (credential) in f's value, each item of a repeatable flag such as -H looked at on its own.
func credentials(f *pflag.Flag) []string {
	var out []string
	for _, item := range items(f) {
		out = append(out, credential(item)...)
	}
	return out
}

// commandLine is the command as it was parsed, with the value of every flag named like a secret or naming a secret setting, every value that carries a credential, every argument the command marks secret and every URL's user and password left out, and the values it left out.
func commandLine(cmd *cobra.Command, keys []settings.Key) (string, secrets) {
	secretFlag := map[string]bool{}
	for _, k := range keys {
		if k.Secret {
			secretFlag[strings.ReplaceAll(k.Name, ".", "-")] = true
		}
	}
	words := []string{cmd.CommandPath()}
	var hidden secrets
	cmd.Flags().Visit(func(f *pflag.Flag) {
		v := f.Value.String()
		creds := credentials(f)
		switch {
		case secretFlag[f.Name], secretName.MatchString(f.Name):
			hidden.add(v)
			// A repeatable one prints its items as one value; each is taken out of other fields on its own.
			for _, item := range items(f) {
				hidden.add(item)
			}
		case len(creds) > 0:
			// The whole flag goes, as a repeatable one prints every item in one value.
			hidden.add(v)
			for _, c := range creds {
				hidden.add(c)
			}
		default:
			v, taken := withoutUser(v)
			for _, t := range taken {
				hidden.add(t)
			}
			if f.Value.Type() == "bool" && v == "true" {
				words = append(words, "--"+f.Name)
			} else {
				words = append(words, "--"+f.Name+"="+v)
			}
			return
		}
		words = append(words, "--"+f.Name+"="+Redacted)
	})
	secret := cmd.Annotations[secretArgs] != ""
	for _, arg := range cmd.Flags().Args() {
		switch {
		case secret:
			hidden.add(arg)
		case authValue.MatchString(arg):
			for _, c := range credential(arg) {
				hidden.add(c)
			}
		default:
			arg, taken := withoutUser(arg)
			for _, t := range taken {
				hidden.add(t)
			}
			words = append(words, arg)
			continue
		}
		words = append(words, Redacted)
	}
	return strings.Join(words, " "), hidden
}

// factsOf is the app's facts as the object the report writes: form, then the fields f gives.
func factsOf(h factsHook) (map[string]any, error) {
	out := map[string]any{}
	if v := h.f(); v != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(raw, &out) != nil {
			out = map[string]any{"value": v}
		}
	}
	out["form"] = h.form
	return out, nil
}

// settingsOf is every key of the app with its value and source, and the values it left out; a secret's value is never written.
func settingsOf(cmd *cobra.Command, id string, keys []settings.Key) ([]Setting, secrets, error) {
	out := []Setting{}
	var hidden secrets
	if len(keys) == 0 {
		return out, hidden, nil
	}
	rows, err := settings.Load(settings.Path(id, ""), keys)
	if err != nil {
		return out, hidden, err
	}
	inFile, err := settings.Secrets(settings.Path(id, ""), keys)
	if err != nil {
		return out, hidden, err
	}
	prefix := "NW_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_"
	for i, row := range rows {
		value := row.Value
		s := Setting{Key: row.Key, Source: SourceDefault}
		flag := cmd.Flags().Lookup(strings.ReplaceAll(row.Key, ".", "-"))
		variable := prefix + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(row.Key))
		if v, ok := os.LookupEnv(variable); ok {
			value, s.Source = v, SourceEnvironment
		}
		switch {
		case flag != nil && flag.Changed:
			value, s.Source = flag.Value.String(), SourceFlag
		case s.Source == SourceEnvironment:
		case row.Set:
			s.Source = SourceFile
		}
		if keys[i].Secret || secretName.MatchString(row.Key) {
			s.Redacted = true
			// Load shows the file's secret Hidden; its own value comes from Secrets, and is taken out of every other field too.
			if value == settings.Hidden {
				value = inFile[row.Key]
			}
			hidden.add(value)
		} else {
			s.Value = &value
		}
		out = append(out, s)
	}
	return out, hidden, nil
}

// variables is every NW_ variable, its value redacted unless the name is safe, and the values it redacted.
func variables() ([]Variable, secrets) {
	out := []Variable{}
	var hidden secrets
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(name, "NW_") {
			continue
		}
		if !safeVariable(name) {
			hidden.add(value)
			out = append(out, Variable{Name: name, Redacted: true})
			continue
		}
		out = append(out, Variable{Name: name, Value: &value})
	}
	slices.SortFunc(out, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
	return out, hidden
}

// secrets are the values the report left out, to be taken out of every other field too, such as an error that quotes them.
type secrets struct{ values []string }

// add keeps v.
func (h *secrets) add(v string) {
	if v != "" {
		h.values = append(h.values, v)
	}
}

// minSecret is the shortest value taken out of the middle of other text: a shorter one would match ordinary words, so it is taken out only where a field holds it whole.
const minSecret = 4

// text is s with the home folder written as ~ and every left-out value as [redacted].
func (h secrets) text(s string) string {
	short := func(s string) string { return s }
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		short = func(s string) string { return strings.ReplaceAll(s, filepath.Clean(home), "~") }
	}
	// Home first, so a value that holds a path does not hide the paths around it; each value is then looked for as home made it too.
	s = short(s)
	vals := slices.Clone(h.values)
	// Longest first, so a value inside another is not taken out of it first.
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	for _, v := range vals {
		if len(v) < minSecret {
			if s == v || s == short(v) {
				return Redacted
			}
			continue
		}
		s = strings.ReplaceAll(s, v, Redacted)
		if sv := short(v); sv != v && len(sv) >= minSecret {
			s = strings.ReplaceAll(s, sv, Redacted)
		}
	}
	return s
}

// scrub is the report with h.text applied to every string in it, the keys of objects left as they are, so the JSON stays whole whatever a value holds.
func scrub(rep Report, h secrets) ([]byte, error) {
	raw, err := json.Marshal(rep)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, err
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return h.text(v)
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			for k := range v {
				v[k] = walk(v[k])
			}
		}
		return v
	}
	body, err := json.MarshalIndent(walk(tree), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}

// summaryOf is the short .txt beside the report.
func summaryOf(r Report) string {
	var b strings.Builder
	e, c := r.Spec.Environment, r.Spec.Command
	fmt.Fprintf(&b, "%s %s (line %d, commit %s, mankit %s)\n", c.Program, r.Metadata.Version, e.Line, e.Commit, e.Mankit)
	fmt.Fprintf(&b, "system: %s/%s wsl=%t\n", e.OS, e.Arch, e.WSL)
	fmt.Fprintf(&b, "command: %s\n", c.Line)
	fmt.Fprintf(&b, "took: %dms, %d steps\n", c.Millis, len(r.Spec.Steps))
	if r.Spec.Result.OK {
		fmt.Fprintln(&b, "result: ok")
	} else {
		fmt.Fprintf(&b, "result: failed (exit %d): %s\n", r.Spec.Result.Exit, r.Spec.Result.Error)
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
