package diagnose_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/diagnose"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/internal/testhome"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/settings"
)

// TestMain runs the tests in a home of their own (testhome.Run), as lantern, an invented app that tells the report who it is and adds its facts.
func TestMain(m *testing.M) {
	diagnose.Use(diagnose.App{
		ID:      "lantern",
		Version: "1.4.0",
		Keys:    settings.Keys("lantern", settings.Key{Name: "colour", Default: "amber"}, settings.Key{Name: "api-token", Secret: true}, settings.Key{Name: "dsn", Secret: true}),
		Project: func() string { return "/srv/lantern-project" },
	})
	diagnose.Facts(lanternForm, lanternFacts)
	testhome.Run(m)
}

// lanternForm and lanternFacts are lantern's facts.
const lanternForm = "naywee/lantern/diagnose-facts/v1"

func lanternFacts() any { return map[string]int{"lamps": 3} }

// lantern is nw-lantern: `lamp light` marks two steps, and with --fail it fails with a problem whose detail holds its --token, its arguments and a path in the home folder; `lamp register <key>` takes a secret argument.
func lantern() *cobra.Command {
	root := &cobra.Command{Use: "nw-lantern"}
	root.CompletionOptions.DisableDefaultCmd = true
	lamp := &cobra.Command{Use: "lamp", Short: "The lamps"}
	light := &cobra.Command{Use: "light [<url>...]", Short: "Light a lamp", Args: cobra.ArbitraryArgs}
	fail := light.Flags().Bool("fail", false, "fail on purpose")
	token := light.Flags().String("token", "", "a token")
	light.Flags().String("client-secret", "", "a secret")
	light.Flags().String("auth", "", "an auth header")
	light.Flags().String("credential", "", "a credential")
	light.Flags().String("dsn", "", "where the lamps are kept, a secret setting")
	light.Flags().String("header", "", "a header to send")
	light.Flags().StringArrayP("add-header", "H", nil, "a header to send, again for each")
	light.Flags().StringSlice("api-token", nil, "a token, again for each")
	note := light.Flags().String("note", "", "a note the failure quotes")
	stepErr := light.Flags().String("step-error", "", "an error a third step fails with")
	light.Flags().String("colour", "", "the colour")
	light.Flags().StringP("output", "o", "table", "output format")
	light.RunE = func(_ *cobra.Command, args []string) error {
		diagnose.Step("warm up")(nil)
		diagnose.Step("glow")(errors.New("dim"))
		if *stepErr != "" {
			diagnose.Step("fetch")(errors.New(*stepErr))
		}
		if *fail {
			home, _ := os.UserHomeDir()
			return problem.Fail(problem.TypeFailed, "bulb", "lamp broke at "+filepath.Join(home, "lamps")+" with "+*token+" "+strings.Join(args, " ")+" dsn "+os.Getenv("NW_LANTERN_DSN")+" note "+*note)
		}
		return nil
	}
	register := &cobra.Command{Use: "register <key>", Short: "Register a lamp", Args: cobra.ExactArgs(1)}
	register.RunE = func(_ *cobra.Command, args []string) error {
		diagnose.Step("look up")(errors.New(args[0]))
		return problem.Fail(problem.TypeRefused, "unknown_key", "no lamp has the key "+args[0])
	}
	diagnose.SecretArgs(register)
	lamp.AddCommand(light, register)
	root.AddCommand(lamp)
	helpout.Apply(root, helpout.Info{What: "an invented lamp app"})
	return root
}

type ran struct {
	out, errOut string
	code        int
	err         error
}

// run runs a fresh nw-lantern with args through helpout.Execute, with its reports in a data folder of the test's own.
func run(t *testing.T, args ...string) ran {
	t.Helper()
	root := lantern()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	code, err := helpout.Execute(context.Background(), root)
	return ran{out.String(), errOut.String(), code, err}
}

// reportPath is the path the run named after "diagnostics report: ", in its error or on stderr.
func reportPath(t *testing.T, r ran) string {
	t.Helper()
	text := r.errOut
	if r.err != nil {
		text += r.err.Error()
	}
	_, after, ok := strings.Cut(text, "diagnostics report: ")
	if !ok {
		t.Fatalf("no report named: stderr %q, err %v", r.errOut, r.err)
	}
	return strings.TrimSpace(after)
}

// read is the report at path, checked against its schema in contracts, and its bytes with the summary's.
func read(t *testing.T, path string) (diagnose.Report, []byte) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v5/diagnostics-report.schema.json", body); err != nil {
		t.Fatalf("not a DiagnosticsReport: %v\n%s", err, body)
	}
	summary, err := os.ReadFile(strings.TrimSuffix(path, ".json") + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	var rep diagnose.Report
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatalf("%v\n%s", err, body)
	}
	return rep, append(body, summary...)
}

func TestAReportOnSuccess(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := run(t, "lamp", "light", "--diagnose")
	if r.code != 0 || r.err != nil || r.out != "" || !strings.HasPrefix(r.errOut, "diagnostics report: ") {
		t.Fatalf("code %d, err %v, stdout %q, stderr %q", r.code, r.err, r.out, r.errOut)
	}
	path := reportPath(t, r)
	if filepath.Base(filepath.Dir(path)) != diagnose.Folder || !strings.HasSuffix(path, "-nw-lantern-lamp-light.json") {
		t.Errorf("path %s", path)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("only this user reads a report: %v, %v", info.Mode(), err)
	}
	rep, _ := read(t, path)
	m, spec := rep.Metadata, rep.Spec
	if rep.APIVersion != diagnose.APIVersion || rep.Kind != diagnose.Kind || m.Tool != "lantern" || m.Version != "1.4.0" || filepath.Base(path) != m.ID+".json" {
		t.Errorf("head %s %s %+v", rep.APIVersion, rep.Kind, m)
	}
	if spec.Environment.OS != runtime.GOOS || spec.Environment.Arch != runtime.GOARCH {
		t.Errorf("environment %+v", spec.Environment)
	}
	c := spec.Command
	if c.Program != "nw-lantern" || c.Line != "nw-lantern lamp light --diagnose" || c.End.Before(c.Start) || c.Millis < 0 {
		t.Errorf("command %+v", c)
	}
	if !spec.Result.OK || spec.Result.Exit != 0 {
		t.Errorf("result %+v", spec.Result)
	}
	if s := spec.Steps; len(s) != 2 || s[0].Name != "warm up" || s[0].Error != "" || s[1].Name != "glow" || s[1].Error != "dim" || s[1].Start.Before(s[0].Start) {
		t.Errorf("steps %+v", s)
	}
	if p := spec.Paths; p.Project != "/srv/lantern-project" || p.Data == "" || p.Config == "" || p.Logs == "" {
		t.Errorf("paths %+v", p)
	}
	if f, ok := spec.Facts["lantern"].(map[string]any); !ok || len(spec.Facts) != 1 || f["lamps"] != 3.0 || f["form"] != "naywee/lantern/diagnose-facts/v1" {
		t.Errorf("facts %+v", spec.Facts)
	}
	if len(spec.LeftOut) == 0 {
		t.Error("the report says what it left out")
	}
	if want := "the values of flags whose name holds a secret word: " + redact.Rule(); !slices.Contains(spec.LeftOut, want) {
		t.Errorf("left out %q, want the line %q", spec.LeftOut, want)
	}
}

func TestAReportOnFailure(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := run(t, "lamp", "light", "--fail", "--diagnose")
	var p *problem.Problem
	if r.code != 1 || !errors.As(r.err, &p) || p.Reason != "bulb" || r.errOut != "" {
		t.Fatalf("code %d, err %v, stderr %q", r.code, r.err, r.errOut)
	}
	if lines := strings.Split(r.err.Error(), "\n"); len(lines) != 2 || !strings.HasPrefix(lines[1], "diagnostics report: ") {
		t.Errorf("the error ends with the report's path: %q", r.err.Error())
	}
	rep, _ := read(t, reportPath(t, r))
	if res := rep.Spec.Result; res.OK || res.Exit != 1 || len(res.Codes) != 1 || res.Codes[0] != (diagnose.Code{Type: problem.TypeFailed, Reason: "bulb"}) {
		t.Errorf("result %+v", res)
	}
}

func TestSettingsShowWhereTheirValueCameFrom(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("NW_LANTERN_THEME", "nord")
	rep, _ := read(t, reportPath(t, run(t, "lamp", "light", "--colour", "teal", "--diagnose")))
	got := map[string]diagnose.Setting{}
	for _, s := range rep.Spec.Settings {
		got[s.Key] = s
	}
	for key, want := range map[string]struct{ value, source string }{
		"colour": {"teal", diagnose.SourceFlag},
		"theme":  {"nord", diagnose.SourceEnvironment},
	} {
		if g := got[key]; g.Redacted || g.Value == nil || *g.Value != want.value || g.Source != want.source {
			t.Errorf("%s: %+v, want %+v", key, g, want)
		}
	}
	if g := got["api-token"]; !g.Redacted || g.Value != nil || g.Source != diagnose.SourceDefault {
		t.Errorf("api-token: %+v, want redacted", g)
	}
}

func TestNoSecretIsInTheReport(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	secrets := map[string]string{
		"a token on a flag":          "tok-invented-flag-0001",
		"a secret flag":              "shh-invented-secret-0002",
		"a license key":              "LIC-INVENTED-KEY-0003",
		"a token in the environment": "tok-invented-env-0004",
		"an auth flag":               "Bearer-invented-auth-0005",
		"a credential flag":          "cred-invented-0006",
		"a URL's password":           "pw-invented-url-0007",
	}
	t.Setenv("NW_LICENSE_KEY", secrets["a license key"])
	t.Setenv("NW_LANTERN_API_TOKEN", secrets["a token in the environment"])
	t.Setenv("NW_ACTOR", "sample-actor")
	t.Setenv("NW_LANTERN_DEBUG", "verbose")
	r := run(t, "lamp", "light", "--fail", "--diagnose", "--token", secrets["a token on a flag"], "--client-secret", secrets["a secret flag"],
		"--auth", secrets["an auth flag"], "--credential", secrets["a credential flag"], "https://lamp-user:"+secrets["a URL's password"]+"@lamps.example.com/sample")
	rep, both := read(t, reportPath(t, r))
	for what, s := range secrets {
		if bytes.Contains(both, []byte(s)) {
			t.Errorf("%s is in the report:\n%s", what, both)
		}
	}
	home, _ := os.UserHomeDir()
	if bytes.Contains(both, []byte(home)) || !strings.Contains(rep.Spec.Result.Error, filepath.Join("~", "lamps")) {
		t.Errorf("the home folder is written as ~: %q", rep.Spec.Result.Error)
	}
	line := rep.Spec.Command.Line
	for _, flag := range []string{"token", "client-secret", "auth", "credential"} {
		if !strings.Contains(line, "--"+flag+"="+diagnose.Redacted) {
			t.Errorf("--%s is not redacted: %q", flag, line)
		}
	}
	if !strings.Contains(line, " https://lamps.example.com/sample") || strings.Contains(line, "lamp-user") {
		t.Errorf("a URL keeps its host and path, not its user: %q", line)
	}
	vars := map[string]diagnose.Variable{}
	for _, v := range rep.Spec.Variables {
		vars[v.Name] = v
	}
	for name, want := range map[string]string{"NW_ACTOR": "sample-actor", "NW_LANTERN_DEBUG": "verbose"} {
		if v := vars[name]; v.Redacted || v.Value == nil || *v.Value != want {
			t.Errorf("%s: %+v, want %q", name, v, want)
		}
	}
	for _, name := range []string{"NW_LICENSE_KEY", "NW_LANTERN_API_TOKEN"} {
		if v := vars[name]; !v.Redacted || v.Value != nil {
			t.Errorf("%s: %+v, want redacted", name, v)
		}
	}
}

func TestASecretArgumentIsRedacted(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	key := "LIC-INVENTED-ARG-0008"
	r := run(t, "lamp", "register", key, "--diagnose")
	if r.code != 1 {
		t.Fatalf("code %d, err %v", r.code, r.err)
	}
	rep, both := read(t, reportPath(t, r))
	if bytes.Contains(both, []byte(key)) || rep.Spec.Command.Line != "nw-lantern lamp register --diagnose "+diagnose.Redacted {
		t.Errorf("the key is in the report: %q\n%s", rep.Spec.Command.Line, both)
	}
}

func TestOnlyTheLastTenAreKept(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var paths []string
	for range diagnose.Kept + 2 {
		paths = append(paths, reportPath(t, run(t, "lamp", "light", "--diagnose")))
	}
	entries, err := os.ReadDir(filepath.Dir(paths[0]))
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") || strings.HasSuffix(e.Name(), ".txt") {
			files++
		}
	}
	if files != 2*diagnose.Kept {
		t.Errorf("%d files, want %d reports and their summaries", files, diagnose.Kept)
	}
	for i, p := range paths {
		_, err := os.Stat(p)
		if gone := i < 2; gone != errors.Is(err, os.ErrNotExist) {
			t.Errorf("report %d: %v", i, err)
		}
	}
}

func TestTheHintIsInHumanOutputOnly(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := run(t, "lamp", "light", "--fail")
	var p *problem.Problem
	if r.code != 1 || !errors.As(r.err, &p) || !strings.HasSuffix(r.err.Error(), "\n"+diagnose.Hint) || r.errOut != "" {
		t.Errorf("human: code %d, err %q, stderr %q", r.code, r.err, r.errOut)
	}
	r = run(t, "lamp", "light", "--fail", "-o", "json")
	if r.code != 1 || r.err == nil || r.err.Error() != p.Error() || r.errOut != "" {
		t.Errorf("-o json: code %d, err %q, stderr %q", r.code, r.err, r.errOut)
	}
	if entries, _ := os.ReadDir(filepath.Join(os.Getenv("XDG_DATA_HOME"))); len(entries) != 0 {
		t.Errorf("no report without --diagnose: %v", entries)
	}
}

func TestJSONOutputWithDiagnoseKeepsTheErrorAndNamesTheReportOnStderr(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := run(t, "lamp", "light", "--fail", "-o", "json", "--diagnose")
	var p *problem.Problem
	if r.code != 1 || !errors.As(r.err, &p) || r.err.Error() != p.Error() || !strings.HasPrefix(r.errOut, "diagnostics report: ") {
		t.Fatalf("code %d, err %q, stderr %q", r.code, r.err, r.errOut)
	}
	if _, err := os.Stat(reportPath(t, ran{errOut: r.errOut})); err != nil {
		t.Error(err)
	}
}

func TestWSLIsDetected(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, on := range []bool{true, false} {
		restore := diagnose.FakeWSL(on)
		rep, _ := read(t, reportPath(t, run(t, "lamp", "light", "--diagnose")))
		restore()
		if rep.Spec.Environment.WSL != on {
			t.Errorf("wsl %v, want %v", rep.Spec.Environment.WSL, on)
		}
	}
}

func TestTheRootHelpNamesTheFlag(t *testing.T) {
	r := run(t, "help")
	if r.code != 0 || !strings.Contains(r.out, "--diagnose") {
		t.Errorf("code %d:\n%s", r.code, r.out)
	}
	r = run(t, "lamp", "light", "--help")
	if strings.Contains(r.out, "--diagnose") {
		t.Errorf("a verb's help leaves it to the root's:\n%s", r.out)
	}
}

func TestAStepOutsideARunDoesNothing(t *testing.T) {
	diagnose.Step("alone")(errors.New("nobody records it"))
}

func TestASecretSettingsFlagIsRedactedByItsKey(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dsn := "lamps-invented-dsn-0011"
	rep, both := read(t, reportPath(t, run(t, "lamp", "light", "--dsn", dsn, "--diagnose")))
	if bytes.Contains(both, []byte(dsn)) || !strings.Contains(rep.Spec.Command.Line, "--dsn="+diagnose.Redacted) {
		t.Errorf("the secret setting's flag shows: %q", rep.Spec.Command.Line)
	}
	for _, s := range rep.Spec.Settings {
		if s.Key == "dsn" && (!s.Redacted || s.Value != nil || s.Source != diagnose.SourceFlag) {
			t.Errorf("dsn: %+v", s)
		}
	}
}

func TestASecretOfFourOrMoreIsTakenOutOfOtherText(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	_, both := read(t, reportPath(t, run(t, "lamp", "light", "--fail", "--token", "Tk4x", "--diagnose")))
	if bytes.Contains(both, []byte("Tk4x")) {
		t.Errorf("Tk4x is in the report:\n%s", both)
	}
}

// A secret of one to three characters would match ordinary words, so it is taken out only where a field holds it whole.
func TestAShortSecretIsTakenOutOnlyWhereItStandsWhole(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	rep, _ := read(t, reportPath(t, run(t, "lamp", "register", "a", "--diagnose")))
	spec := rep.Spec
	if spec.Command.Line != "nw-lantern lamp register --diagnose "+diagnose.Redacted || spec.Command.Program != "nw-lantern" {
		t.Errorf("command %+v", spec.Command)
	}
	if len(spec.Steps) != 1 || spec.Steps[0].Name != "look up" || spec.Steps[0].Error != diagnose.Redacted {
		t.Errorf("a step error that is the secret whole: %+v", spec.Steps)
	}
	if spec.Result.Error != "no lamp has the key a" || rep.Metadata.Tool != "lantern" {
		t.Errorf("ordinary text keeps its letters: %q, %q", spec.Result.Error, rep.Metadata.Tool)
	}
}

func TestASecretKeptOnlyInTheConfigFileIsTakenOutOfOtherText(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dsn := "lamps-file-dsn-0014"
	path := settings.Path("lantern", "")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("dsn: "+dsn+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, both := read(t, reportPath(t, run(t, "lamp", "light", "--fail", "--note", dsn, "--diagnose")))
	if bytes.Contains(both, []byte(dsn)) {
		t.Errorf("the config file's secret is in the report:\n%s", both)
	}
	for _, s := range rep.Spec.Settings {
		if s.Key == "dsn" && (!s.Redacted || s.Source != diagnose.SourceFile) {
			t.Errorf("dsn: %+v", s)
		}
	}
}

func TestACredentialHeaderIsRedacted(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	headers := []string{"X-Api-Token: tok-invented-0015", "Api-Key: key-invented-0016", "Client-Secret: shh-invented-0017"}
	rep, both := read(t, reportPath(t, run(t, append([]string{"lamp", "light", "--diagnose", "Accept: text/plain"}, headers...)...)))
	if bytes.Contains(both, []byte("invented")) {
		t.Errorf("a credential header shows:\n%s", both)
	}
	r := diagnose.Redacted
	if want := "nw-lantern lamp light --diagnose Accept: text/plain " + r + " " + r + " " + r; rep.Spec.Command.Line != want {
		t.Errorf("command %q, want %q", rep.Spec.Command.Line, want)
	}
}

func TestACredentialValueIsRedactedWhateverItsFlag(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	header, bearer := "Authorization: Bearer tok-invented-hdr-0012", "Bearer tok-invented-arg-0013"
	rep, both := read(t, reportPath(t, run(t, "lamp", "light", "--header", header, bearer, "--diagnose")))
	if bytes.Contains(both, []byte("tok-invented")) || rep.Spec.Command.Line != "nw-lantern lamp light --diagnose --header="+diagnose.Redacted+" "+diagnose.Redacted {
		t.Errorf("command %q\n%s", rep.Spec.Command.Line, both)
	}
}

// A secret no flag or setting names is taken out of error text too: a URL's user and password and a bearer token.
func TestASecretInsideAnErrorIsRedacted(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	failure := "fetch https://bot:pw-invented-0030@lamps.example/x: 403, sent Bearer tok-invented-0031"
	rep, both := read(t, reportPath(t, run(t, "lamp", "light", "--fail", "--step-error", failure, "--note", failure, "--diagnose")))
	if bytes.Contains(both, []byte("invented")) {
		t.Errorf("a secret inside an error shows:\n%s", both)
	}
	if s := rep.Spec.Steps; len(s) != 3 || !strings.Contains(s[2].Error, "https://lamps.example/x") {
		t.Errorf("steps %+v", s)
	}
}

func TestFactsThatCannotBeWrittenAreLeftOut(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	diagnose.Facts(lanternForm, func() any { return make(chan int) })
	t.Cleanup(func() { diagnose.Facts(lanternForm, lanternFacts) })
	r := run(t, "lamp", "light", "--diagnose")
	if r.code != 0 {
		t.Fatalf("code %d, err %v", r.code, r.err)
	}
	rep, _ := read(t, reportPath(t, r))
	said := false
	for _, l := range rep.Spec.LeftOut {
		said = said || strings.HasPrefix(l, "the app's facts")
	}
	if len(rep.Spec.Facts) != 0 || !said {
		t.Errorf("facts %+v, left out %q", rep.Spec.Facts, rep.Spec.LeftOut)
	}
}

func TestARepeatableHeaderFlagIsRedacted(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	token := "tok-invented-arr-0018"
	r := run(t, "lamp", "light", "--fail", "-H", "Accept: text/plain", "-H", "Authorization: Bearer "+token, "--note", token, "--diagnose")
	rep, both := read(t, reportPath(t, r))
	if bytes.Contains(both, []byte(token)) || !strings.Contains(rep.Spec.Command.Line, "--add-header="+diagnose.Redacted) {
		t.Errorf("command %q\n%s", rep.Spec.Command.Line, both)
	}
}

func TestAHiddenHeadersTokenIsTakenOutOfOtherText(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	for _, c := range []struct{ header, token string }{
		{"apikey: key-invented-0019", "key-invented-0019"},
		{"token: tok-invented-0020", "tok-invented-0020"},
		{"Cookie: session=ses-invented-0021", "session=ses-invented-0021"},
		{"Set-Cookie: id=ses-invented-0022", "id=ses-invented-0022"},
		{"Bearer tok-invented-0023", "tok-invented-0023"},
		{"Authorization: BEARER tok-invented-0024", "tok-invented-0024"},
		{"bearer tok-invented-0025", "tok-invented-0025"},
	} {
		rep, both := read(t, reportPath(t, run(t, "lamp", "light", "--fail", "--note", c.token, c.header, "--diagnose")))
		if bytes.Contains(both, []byte(c.token)) || !strings.HasSuffix(rep.Spec.Command.Line, " "+diagnose.Redacted) {
			t.Errorf("%s: command %q\n%s", c.header, rep.Spec.Command.Line, both)
		}
	}
}

func TestEachItemOfARepeatedSecretFlagIsTakenOutOfOtherText(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	first, second := "tok-invented-rep-0026", "tok-invented-rep-0027"
	r := run(t, "lamp", "light", "--fail", "--api-token", first, "--api-token", second, "--note", first+" and "+second, "--diagnose")
	rep, both := read(t, reportPath(t, r))
	if bytes.Contains(both, []byte(first)) || bytes.Contains(both, []byte(second)) || !strings.Contains(rep.Spec.Command.Line, "--api-token="+diagnose.Redacted) {
		t.Errorf("command %q\n%s", rep.Spec.Command.Line, both)
	}
}

// What a run is given as a secret never reaches a log record: a secret setting from the config file and from its flag, an argument SecretArgs marks and a license key in the environment.
// A flag only named like a secret is not taken out of every log, so a common word it holds stays.
func TestNoSecretTheRunWasGivenReachesALogRecord(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	secrets := map[string]string{
		"a secret setting":  "lamps-log-dsn-0030",
		"a license key":     "LIC-INVENTED-LOG-0031",
		"a secret argument": "LIC-INVENTED-ARG-0032",
		"a secret flag":     "tok-invented-log-0033",
		"a bearer token":    "tok-invented-log-0034",
	}
	path := settings.Path("lantern", "")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("dsn: "+secrets["a secret setting"]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NW_LICENSE_KEY", secrets["a license key"])
	var logged bytes.Buffer
	root := lantern()
	enrol := &cobra.Command{Use: "enrol <key>", Short: "Enrol a lamp", Args: cobra.ExactArgs(1)}
	token := enrol.Flags().String("api-token", "", "a token, the secret setting api-token")
	// Only named like a secret: its value is a word every log may hold, so it is left in the log.
	shade := enrol.Flags().String("token-shade", "", "the shade of the lamp's token light")
	enrol.RunE = func(_ *cobra.Command, args []string) error {
		logs.New(&logged, "lantern", "1.4.0").Info("enrolled "+args[0]+" from "+secrets["a secret setting"]+" under "+os.Getenv("NW_LICENSE_KEY")+" with "+*token+" in "+*shade,
			"header", "Authorization: Bearer "+secrets["a bearer token"])
		return nil
	}
	diagnose.SecretArgs(enrol)
	lamp, _, _ := root.Find([]string{"lamp"})
	lamp.AddCommand(enrol)
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"lamp", "enrol", secrets["a secret argument"], "--api-token", secrets["a secret flag"], "--token-shade", "amber-glow"})
	if code, err := helpout.Execute(context.Background(), root); code != 0 {
		t.Fatalf("code %d, err %v", code, err)
	}
	for what, s := range secrets {
		if strings.Contains(logged.String(), s) {
			t.Errorf("%s is in the log:\n%s", what, logged.String())
		}
	}
	if !strings.Contains(logged.String(), "enrolled "+diagnose.Redacted+" from "+diagnose.Redacted) || !strings.Contains(logged.String(), " in amber-glow") {
		t.Errorf("the record says what happened without the secrets:\n%s", logged.String())
	}
}
