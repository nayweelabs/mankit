package diagnose_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/diagnose"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/internal/testhome"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// TestMain runs the tests in a home of their own (testhome.Run), as lantern, an invented app that tells the report who it is and adds its facts.
func TestMain(m *testing.M) {
	diagnose.Use(diagnose.App{
		ID:      "lantern",
		Version: "1.4.0",
		Keys:    settings.Keys("lantern", settings.Key{Name: "colour", Default: "amber"}, settings.Key{Name: "api-token", Secret: true}),
		Project: func() string { return "/srv/lantern-project" },
	})
	diagnose.Facts(func() any { return map[string]int{"lamps": 3} })
	testhome.Run(m)
}

// lantern is nw-lantern: `lamp light` marks two steps, and with --fail it fails with a problem whose detail holds its --token and a path in the home folder.
func lantern() *cobra.Command {
	root := &cobra.Command{Use: "nw-lantern"}
	root.CompletionOptions.DisableDefaultCmd = true
	lamp := &cobra.Command{Use: "lamp", Short: "The lamps"}
	light := &cobra.Command{Use: "light", Short: "Light a lamp", Args: cobra.NoArgs}
	fail := light.Flags().Bool("fail", false, "fail on purpose")
	token := light.Flags().String("token", "", "a token")
	light.Flags().String("client-secret", "", "a secret")
	light.Flags().String("colour", "", "the colour")
	light.Flags().StringP("output", "o", "table", "output format")
	light.RunE = func(*cobra.Command, []string) error {
		diagnose.Step("warm up")(nil)
		diagnose.Step("glow")(errors.New("dim"))
		if *fail {
			home, _ := os.UserHomeDir()
			return problem.Fail(problem.TypeFailed, "bulb", "lamp broke at "+filepath.Join(home, "lamps")+" with "+*token)
		}
		return nil
	}
	lamp.AddCommand(light)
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

// read is the report at path, and its bytes with the summary's.
func read(t *testing.T, path string) (diagnose.Report, []byte) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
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
	if rep.Tool.Name != "nw-lantern" || rep.Tool.ID != "lantern" || rep.Tool.Version != "1.4.0" {
		t.Errorf("tool %+v", rep.Tool)
	}
	if rep.System.OS != runtime.GOOS || rep.System.Arch != runtime.GOARCH {
		t.Errorf("system %+v", rep.System)
	}
	if rep.Command != "nw-lantern lamp light --diagnose" {
		t.Errorf("command %q", rep.Command)
	}
	if !rep.Result.OK || rep.Result.Exit != 0 || rep.End.Before(rep.Start) || rep.Millis < 0 {
		t.Errorf("result %+v, %v to %v", rep.Result, rep.Start, rep.End)
	}
	if len(rep.Steps) != 2 || rep.Steps[0].Name != "warm up" || rep.Steps[0].Error != "" || rep.Steps[1].Name != "glow" || rep.Steps[1].Error != "dim" || rep.Steps[1].Start.Before(rep.Steps[0].Start) {
		t.Errorf("steps %+v", rep.Steps)
	}
	if rep.Paths.Project != "/srv/lantern-project" || rep.Paths.Data == "" || rep.Paths.Config == "" || rep.Paths.Logs == "" {
		t.Errorf("paths %+v", rep.Paths)
	}
	if len(rep.Facts) != 1 || rep.Facts[0].(map[string]any)["lamps"] != 3.0 {
		t.Errorf("facts %+v", rep.Facts)
	}
	if len(rep.LeftOut) == 0 {
		t.Error("the report says what it left out")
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
	if rep.Result.OK || rep.Result.Exit != 1 || len(rep.Result.Codes) != 1 || rep.Result.Codes[0] != (diagnose.Code{Type: problem.TypeFailed, Reason: "bulb"}) {
		t.Errorf("result %+v", rep.Result)
	}
}

func TestSettingsShowWhereTheirValueCameFrom(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("NW_LANTERN_THEME", "nord")
	rep, _ := read(t, reportPath(t, run(t, "lamp", "light", "--colour", "teal", "--diagnose")))
	got := map[string]diagnose.Setting{}
	for _, s := range rep.Settings {
		got[s.Key] = s
	}
	for key, want := range map[string]diagnose.Setting{
		"colour":    {Key: "colour", Value: "teal", Source: "flag"},
		"theme":     {Key: "theme", Value: "nord", Source: "environment"},
		"api-token": {Key: "api-token", Value: diagnose.Redacted, Source: "default"},
	} {
		if got[key] != want {
			t.Errorf("%s: %+v, want %+v", key, got[key], want)
		}
	}
}

func TestNoSecretIsInTheReport(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	secrets := map[string]string{
		"a token on a flag":          "tok-invented-flag-0001",
		"a secret flag":              "shh-invented-secret-0002",
		"a license key":              "LIC-INVENTED-KEY-0003",
		"a token in the environment": "tok-invented-env-0004",
	}
	t.Setenv("NW_LICENSE_KEY", secrets["a license key"])
	t.Setenv("NW_LANTERN_API_TOKEN", secrets["a token in the environment"])
	t.Setenv("NW_ACTOR", "sample-actor")
	t.Setenv("NW_LANTERN_DEBUG", "verbose")
	r := run(t, "lamp", "light", "--fail", "--diagnose", "--token", secrets["a token on a flag"], "--client-secret", secrets["a secret flag"])
	rep, both := read(t, reportPath(t, r))
	for what, s := range secrets {
		if bytes.Contains(both, []byte(s)) {
			t.Errorf("%s is in the report:\n%s", what, both)
		}
	}
	home, _ := os.UserHomeDir()
	if bytes.Contains(both, []byte(home)) || !strings.Contains(rep.Result.Error, filepath.Join("~", "lamps")) {
		t.Errorf("the home folder is written as ~: %q", rep.Result.Error)
	}
	if !strings.Contains(rep.Command, "--token="+diagnose.Redacted) || !strings.Contains(rep.Command, "--client-secret="+diagnose.Redacted) {
		t.Errorf("command %q", rep.Command)
	}
	vars := map[string]string{}
	for _, v := range rep.Environment {
		vars[v.Name] = v.Value
	}
	if vars["NW_ACTOR"] != "sample-actor" || vars["NW_LANTERN_DEBUG"] != "verbose" || vars["NW_LICENSE_KEY"] != diagnose.Redacted || vars["NW_LANTERN_API_TOKEN"] != diagnose.Redacted {
		t.Errorf("environment %+v", vars)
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
		if rep.System.WSL != on {
			t.Errorf("wsl %v, want %v", rep.System.WSL, on)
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
