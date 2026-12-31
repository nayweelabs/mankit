package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/report"
	"go.naywee.com/mankit/v5/store"
)

// migrateApp is the invented app the migrate tests answer as.
var migrateApp = serve.App{ID: "app", Command: "app", Version: "1.0.0"}

// migrateKeys is the invented app's own keys beside mankit's: relay.code is Secret, and the door's Keys, the one home of Secret, hold it.
var migrateKeys = []settings.Key{{Name: "relay.code", Secret: true}}

// The invented changed defaults the tests plan: what the file reads as at its version, and today's.
var (
	toastTime = configdoc.Changed{Key: "notify.toast.time", Path: []string{"notify.toast.time"}, Old: "5s", New: "10s"}
	queueWait = configdoc.Changed{Key: "queue.wait", Path: []string{"queue.wait"}, Old: "10s", New: "30s"}
)

// migrateRun is config migrate of the config.yaml at path, which d's Path names, with m as its plan and no terminal, run with args; it does not stamp.
func migrateRun(t *testing.T, path string, m configdoc.Moves, args ...string) (string, error) {
	t.Helper()
	return migrateAs(t, path, false, m, args...)
}

// migrateAs is migrateRun, stamping metadata.contracts when stamp is set.
func migrateAs(t *testing.T, path string, stamp bool, m configdoc.Moves, args ...string) (string, error) {
	t.Helper()
	c := &cobra.Command{Use: "migrate", Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true}
	ask.ChooseFlags(c)
	d := settings.Door{Path: func() string { return path }, Keys: settings.Keys(migrateApp.ID, migrateKeys...)}
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		res, err := migrate(cmd, store.App{ID: migrateApp.ID, Command: migrateApp.Command, Version: migrateApp.Version}, d, secrets(d.Keys), stamp, func(*yaml.Node) (configdoc.Moves, error) { return m, nil })
		if err != nil {
			return errors.Join(err, res.Next)
		}
		printMigrated(cmd.OutOrStdout(), res)
		return res.Next
	}
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetIn(strings.NewReader(""))
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), err
}

// configAt is a config.yaml holding text in a folder of its own.
func configAt(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), migrateApp.ID, "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// file is the config.yaml at path.
func file(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// answered is config migrate of path with m, asked once with no terminal, which refuses with the first question and writes nothing, then run again answering it with choice.
func answered(t *testing.T, path string, m configdoc.Moves, choice string) string {
	t.Helper()
	before := file(t, path)
	_, err := migrateRun(t, path, m)
	var asked *ask.Asked
	if !errors.As(err, &asked) || !errors.Is(err, ask.ErrRefused) || file(t, path) != before {
		t.Fatalf("with no terminal: %v, the file:\n%s", err, file(t, path))
	}
	out, err := migrateRun(t, path, m, "--confirm", asked.Question.ID, "--choice", choice)
	if err != nil {
		t.Fatalf("%s: %v", choice, err)
	}
	return out
}

// Each of the four answers about a changed default (M1): keep old writes the old value as a set value, take new writes nothing, and "for all" answers the rest without asking; a person's answer is in the report's Defaults (M4).
func TestMigrateAsksAboutEachDefault(t *testing.T) {
	text := "theme: nord\n"
	for _, c := range []struct {
		choice   string
		defaults []configdoc.Changed
		want     string
		says     []string
	}{
		{keepOld, []configdoc.Changed{toastTime}, "theme: nord\nnotify.toast.time: 5s\n", []string{"notify.toast.time: old default kept, 5s (new is 10s)"}},
		{takeNew, []configdoc.Changed{toastTime}, text, []string{"notify.toast.time: new default taken, 10s (was 5s)"}},
		{keepOldAll, []configdoc.Changed{toastTime, queueWait}, "theme: nord\nnotify.toast.time: 5s\nqueue.wait: 10s\n", []string{"notify.toast.time: old default kept", "queue.wait: old default kept, 10s (new is 30s)"}},
		{takeNewAll, []configdoc.Changed{toastTime, queueWait}, text, []string{"notify.toast.time: new default taken", "queue.wait: new default taken, 30s (was 10s)"}},
	} {
		path := configAt(t, text)
		out := answered(t, path, configdoc.Moves{To: "2.44.0", Defaults: c.defaults}, c.choice)
		if got := file(t, path); got != c.want {
			t.Errorf("%s: the file:\n%s\nwant:\n%s", c.choice, got, c.want)
		}
		for _, s := range append(c.says, "Defaults", "report: ") {
			if !strings.Contains(out, s) {
				t.Errorf("%s: %q not in:\n%s", c.choice, s, out)
			}
		}
		if strings.Contains(out, byYes) {
			t.Errorf("%s: a person's answer is reported as --yes's:\n%s", c.choice, out)
		}
	}
}

// With no terminal, each run answers one question and writes it, unstamped, then asks the next; the run that answers the last stamps the file (M7). A run given no answer writes nothing.
func TestMigrateAnswersOneQuestionEachRun(t *testing.T) {
	text := "theme: nord\n"
	path := configAt(t, text)
	both := configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime, queueWait}}
	var asked *ask.Asked
	if _, err := migrateAs(t, path, true, both); !errors.As(err, &asked) || file(t, path) != text {
		t.Fatalf("no answer: %v, the file:\n%s", err, file(t, path))
	}
	out, err := migrateAs(t, path, true, both, "--confirm", asked.Question.ID, "--choice", keepOld)
	if !errors.As(err, &asked) || asked.Question.Key != queueWait.Key {
		t.Fatalf("the first run: %v", err)
	}
	if got, want := file(t, path), "theme: nord\nnotify.toast.time: 5s\n"; got != want {
		t.Errorf("the first run's file:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(out, "notify.toast.time: old default kept") || strings.Contains(out, queueWait.Key) {
		t.Errorf("the first run's report:\n%s", out)
	}
	rest := configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{queueWait}}
	if out, err = migrateAs(t, path, true, rest, "--confirm", asked.Question.ID, "--choice", takeNew); err != nil {
		t.Fatalf("the second run: %v", err)
	}
	want := "apiVersion: naywee/app/config/v1\nkind: Config\nmetadata:\n  id: app\n  contracts: 2.44.0\nspec:\n  theme: nord\n  notify.toast.time: 5s\n"
	if got := file(t, path); got != want {
		t.Errorf("the second run's file:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(out, "queue.wait: new default taken") {
		t.Errorf("the second run's report:\n%s", out)
	}
}

// Each set key whose default changed is in the report's "Kept, you set them", with its value, and the file keeps it (D901, M8).
func TestMigrateReportsTheKeysYouSet(t *testing.T) {
	text := "theme: dracula\n"
	path := configAt(t, text)
	m := configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime}, Kept: []configdoc.Kept{{Key: "theme", Path: []string{"theme"}, Value: "dracula", New: "nord"}}}
	out, err := migrateRun(t, path, m, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Kept, you set them\n  theme: dracula\n") || file(t, path) != text {
		t.Errorf("the report:\n%s\nthe file:\n%s", out, file(t, path))
	}
}

// --yes takes the suggested option, the new default, for every question, and the report lists each in "Changed for you, check" and not in Defaults (M4).
func TestMigrateYesTakesTheSuggestedOption(t *testing.T) {
	text := "theme: nord\n"
	path := configAt(t, text)
	out, err := migrateRun(t, path, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime, queueWait}}, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if got := file(t, path); got != text {
		t.Errorf("the file:\n%s", got)
	}
	for _, s := range []string{"Changed for you, check", "notify.toast.time: 5s → 10s (" + byYes + ")", "queue.wait: 10s → 30s (" + byYes + ")"} {
		if !strings.Contains(out, s) {
			t.Errorf("%q not in:\n%s", s, out)
		}
	}
	if strings.Contains(out, "\nDefaults\n") {
		t.Errorf("a --yes pick is in Defaults:\n%s", out)
	}
}

// A silent rename and a removal write without a question, and the report lists both: the key moved with its value, and the key removed, by what and in which major (M5).
func TestMigrateMovesAndDropsWithoutAsking(t *testing.T) {
	path := configAt(t, "theme: nord\nold.name: a\ngone: x\n")
	m := configdoc.Moves{
		To:       "2.44.0",
		Renames:  []configdoc.Rename{{Key: "old.name", Path: []string{"old.name"}, By: "new.name", Value: "a"}},
		Removals: []configdoc.Removed{{Key: "gone", By: "theme", In: "config/v2", Value: "x"}},
	}
	out, err := migrateRun(t, path, m)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := file(t, path), "theme: nord\nnew.name: a\n"; got != want {
		t.Errorf("the file:\n%s\nwant:\n%s", got, want)
	}
	for _, s := range []string{"old.name → new.name, value kept (a)", "gone: x → removed (in config/v2, theme takes its place)"} {
		if !strings.Contains(out, s) {
			t.Errorf("%q not in:\n%s", s, out)
		}
	}
}

// A rename Conflict asks which value to keep under the key in its place, with two options and no "for all" (M2); either way the old key is dropped.
func TestMigrateAsksAboutARenameConflict(t *testing.T) {
	m := configdoc.Moves{To: "2.44.0", Renames: []configdoc.Rename{{Key: "old.name", Path: []string{"old.name"}, By: "new.name", Value: "a", ByValue: "b", Conflict: true}}}
	for choice, want := range map[string]string{oldKey: "new.name: a\n", newKey: "new.name: b\n"} {
		path := configAt(t, "old.name: a\nnew.name: b\n")
		out := answered(t, path, m, choice)
		if got := file(t, path); got != want {
			t.Errorf("%s: the file:\n%s", choice, got)
		}
		if !strings.Contains(out, "old.name → new.name, value kept ("+strings.TrimPrefix(strings.TrimSpace(want), "new.name: ")+")") {
			t.Errorf("%s:\n%s", choice, out)
		}
	}
	path := configAt(t, "old.name: a\nnew.name: b\n")
	_, err := migrateRun(t, path, m)
	var asked *ask.Asked
	if !errors.As(err, &asked) || len(asked.Question.Options) != 2 || asked.Question.Suggested != newKey || asked.Question.Key != "new.name" {
		t.Errorf("the question: %v", err)
	}
}

// The report is kept in the app's data folder, with the file as it was before.
func TestMigrateKeepsTheReport(t *testing.T) {
	text := "theme: nord\n"
	path := configAt(t, text)
	out, err := migrateRun(t, path, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime}}, "--yes")
	if err != nil {
		t.Fatal(err)
	}
	_, folder, ok := strings.Cut(out, "report: ")
	if !ok {
		t.Fatalf("no report folder in:\n%s", out)
	}
	folder = strings.TrimSpace(folder)
	if got := file(t, filepath.Join(folder, "config.yaml.before")); got != text {
		t.Errorf("config.yaml.before:\n%s", got)
	}
	if got := file(t, filepath.Join(folder, "report.txt")); !strings.Contains(got, "notify.toast.time: 5s → 10s") {
		t.Errorf("report.txt:\n%s", got)
	}
}

// A migrate that wrote config.yaml but kept no report is always failed, so no program reads it as "nothing was written" (R24): a refused cause gives failed with no reason, a failed cause keeps its reason, and an error that is no Problem gives failed with no reason; each names config.yaml as its place, and its detail says the file was migrated.
func TestReportNotKeptIsAlwaysFailed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, c := range []struct {
		name, reason string
		cause        error
	}{
		{"a refused cause", "", problem.Fail(problem.TypeRefused, store.ReasonChanged, "acme/reports changed")},
		{"a failed cause", "invented_reason", problem.Fail(problem.TypeFailed, "invented_reason", "acme/reports cannot be written")},
		{"no Problem", "", errors.New("acme/reports cannot be written")},
	} {
		var p *problem.Problem
		if !errors.As(reportNotKept(path, c.cause), &p) {
			t.Fatalf("%s: no Problem", c.name)
		}
		if p.Type != problem.TypeFailed || p.Reason != c.reason || len(p.At) != 1 || p.At[0].File != "config.yaml" ||
			!strings.HasPrefix(p.Detail, "config.yaml was migrated, but its report was not kept: ") || !strings.Contains(p.Detail, "acme/reports") {
			t.Errorf("%s: %#v, want failed, reason %q, at config.yaml", c.name, p, c.reason)
		}
		if got := status(p); got != http.StatusInternalServerError {
			t.Errorf("%s: status %d, want 500", c.name, got)
		}
	}
}

// A partial run whose report cannot be kept still says the next question: the error is an *ask.Asked, and says the report was not kept.
func TestMigrateAsksOnWhenTheReportIsNotKept(t *testing.T) {
	text := "theme: nord\n"
	path := configAt(t, text)
	blocked := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(blocked, []byte("not a folder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", blocked) // a file where the data folder goes, so report.Write fails
	both := configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime, queueWait}}
	var asked *ask.Asked
	if _, err := migrateAs(t, path, true, both); !errors.As(err, &asked) {
		t.Fatalf("no answer: %v", err)
	}
	_, err := migrateAs(t, path, true, both, "--confirm", asked.Question.ID, "--choice", keepOld)
	if !errors.As(err, &asked) || asked.Question.Key != queueWait.Key || !strings.Contains(err.Error(), "its report was not kept") {
		t.Fatalf("the partial run: %v", err)
	}
	if got, want := file(t, path), "theme: nord\nnotify.toast.time: 5s\n"; got != want {
		t.Errorf("the file:\n%s\nwant:\n%s", got, want)
	}
	PlanAs(t, both)
	path = configAt(t, text)
	_, stderr, code, err := migrateExec(t, path)
	if !errors.As(err, &asked) || code != 3 || stderr != "" {
		t.Fatalf("config migrate, no answer: exit %d, %v, stderr %q", code, err, stderr)
	}
	stdout, stderr, code, err := migrateExec(t, path, "--confirm", asked.Question.ID, "--choice", keepOld)
	if !errors.As(err, &asked) || code != 3 || asked.Question.Key != queueWait.Key || strings.Contains(err.Error(), "was not kept") {
		t.Fatalf("config migrate, the partial run: exit %d, %v", code, err)
	}
	if line := "config.yaml was migrated, but its report was not kept: "; !strings.HasPrefix(stderr, line) || strings.Count(stderr, "\n") != 1 || !strings.HasSuffix(stderr, "\n") || stdout != "" {
		t.Errorf("config migrate, the partial run: stderr %q, want one line %q..., first; stdout %q", stderr, line, stdout)
	}
	if got := file(t, path); !strings.HasPrefix(got, "theme: nord\nnotify.toast.time: 5s\n") || strings.Contains(got, "2.44.0") {
		t.Errorf("config migrate, the file, the answer written and not stamped:\n%s", got)
	}
}

// migrateExec is the app's `config migrate` of the config.yaml at path, on mankit/config/v1, run with args as helpout.Execute runs it, no terminal: what it wrote to stdout and stderr, its exit code and the error the app prints after.
func migrateExec(t *testing.T, path string, args ...string) (string, string, int, error) {
	t.Helper()
	a := serve.App{ID: migrateApp.ID, Command: migrateApp.Command, Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "elderlygate", Envelope: "v2"}}}
	root := &cobra.Command{Use: a.Command}
	AddDoorTo(root, a, settings.Keys(a.ID), settings.Door{Path: func() string { return path }, Schema: configdoc.MankitSchema})
	var stdout, stderr bytes.Buffer
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(append([]string{"config", "migrate"}, args...))
	code, err := helpout.Execute(context.Background(), root)
	return stdout.String(), stderr.String(), code, err
}

// blockReports puts a file where the data folder goes, so the reports can be neither listed nor written.
func blockReports(t *testing.T) {
	t.Helper()
	blocked := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(blocked, []byte("not a folder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", blocked)
}

// With -o json, a partial run whose report is not kept gives stdout what it gives with no lost report to say, and the report error on stderr only; the question is still the *ask.Asked refusal, exit 3.
func TestMigratePartialRunLostReportJSON(t *testing.T) {
	blockReports(t)
	PlanAs(t, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime, queueWait}})
	path := configAt(t, "theme: nord\n")
	_, _, _, err := migrateExec(t, path, "-o", "json")
	var asked *ask.Asked
	if !errors.As(err, &asked) {
		t.Fatalf("no answer: %v", err)
	}
	stdout, stderr, code, err := migrateExec(t, path, "-o", "json", "--confirm", asked.Question.ID, "--choice", keepOld)
	if !errors.As(err, &asked) || code != 3 || asked.Question.Key != queueWait.Key || strings.Contains(err.Error(), "was not kept") {
		t.Fatalf("the partial run: exit %d, %v", code, err)
	}
	if stdout != "" {
		t.Errorf("stdout: %q, want what the partial run gives without the failure", stdout)
	}
	if !strings.HasPrefix(stderr, "config.yaml was migrated, but its report was not kept: ") || strings.Count(stderr, "\n") != 1 {
		t.Errorf("stderr: %q, want the report error on its own line", stderr)
	}
}

// A final run, no question left, whose report is not kept still writes the file, and fails, exit 1, saying the file was migrated.
func TestMigrateKeepsTheFileWhenTheReportFails(t *testing.T) {
	blockReports(t)
	PlanAs(t, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime}})
	path := configAt(t, "theme: nord\n")
	stdout, stderr, code, err := migrateExec(t, path, "--yes")
	if code != 1 || err == nil || !strings.Contains(err.Error(), "config.yaml was migrated, but its report was not kept: ") || errors.Is(err, ask.ErrRefused) {
		t.Fatalf("the final run: exit %d, %v", code, err)
	}
	if stdout != "" || stderr != "" {
		t.Errorf("stdout %q, stderr %q: the error is the app's to print, once", stdout, stderr)
	}
	if got := file(t, path); got == "theme: nord\n" || !strings.Contains(got, "2.44.0") || !strings.Contains(got, "theme: nord") {
		t.Errorf("the file was not migrated:\n%s", got)
	}
}

// A refusal writes nothing and keeps no report: a file newer than the app, and a build that names no contracts release.
func TestMigrateRefusesInOneLine(t *testing.T) {
	text := "theme: nord\n"
	for name, c := range map[string]struct {
		m    configdoc.Moves
		says string
	}{
		"newer":                 {configdoc.Moves{From: "9.0.0", To: "2.44.0", Newer: true}, "update the app first"},
		"no release":            {configdoc.Moves{Defaults: []configdoc.Changed{toastTime}}, "this build names no contracts release, so it cannot migrate; use a released build"},
		"no release, unstamped": {configdoc.Moves{Unstamped: true}, "this build names no contracts release, so it cannot migrate; use a released build"},
	} {
		path := configAt(t, text)
		out, err := migrateRun(t, path, c.m, "--yes")
		if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "\n") || out != "" || file(t, path) != text {
			t.Errorf("%s: %q, %v", name, out, err)
		}
	}
}

// A secret's value is shown settings.Hidden as config check shows it: a key named like a secret and a key Secret only in the app's keys, in the question (its text and its JSON), in what migrate prints, and in report.txt and report.json.
func TestMigrateHidesSecretsAsCheck(t *testing.T) {
	for _, key := range []string{"relay.token", "relay.code"} {
		m := configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{{Key: key, Path: []string{key}, Old: "s3cr3t-old", New: "s3cr3t-new"}}}
		path := configAt(t, "theme: nord\n")
		_, err := migrateRun(t, path, m)
		var asked *ask.Asked
		if !errors.As(err, &asked) {
			t.Fatalf("%s: no question: %v", key, err)
		}
		question, jerr := json.Marshal(asked.Question)
		if jerr != nil {
			t.Fatal(jerr)
		}
		out, err := migrateRun(t, path, m, "--yes")
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		_, folder, ok := strings.Cut(out, "report: ")
		if !ok {
			t.Fatalf("%s: no report folder in:\n%s", key, out)
		}
		folder = strings.TrimSpace(folder)
		hidden, _ := json.Marshal(settings.Hidden)
		hiddenJSON := strings.Trim(string(hidden), `"`) // JSON writes its < and > escaped
		for name, text := range map[string]string{
			"the question":      asked.Error(),
			"the question JSON": string(question),
			"the output":        out,
			"report.txt":        file(t, filepath.Join(folder, "report.txt")),
			"report.json":       file(t, filepath.Join(folder, "report.json")),
		} {
			if strings.Contains(text, "s3cr3t") || !strings.Contains(text, settings.Hidden) && !strings.Contains(text, hiddenJSON) {
				t.Errorf("%s: %s shows the value:\n%s", key, name, text)
			}
		}
	}
}

// doorRun is `<id> config <args>` through a real config door on schema for the config.yaml at path, with no terminal.
func doorRun(t *testing.T, schema, id, path string, args ...string) (string, error) {
	t.Helper()
	a := serve.App{ID: id, Command: id, Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "elderlygate", Envelope: "v2"}}}
	root := &cobra.Command{Use: id, SilenceUsage: true, SilenceErrors: true}
	AddDoorTo(root, a, settings.Keys(id), settings.Door{Path: func() string { return path }, Schema: schema})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(append([]string{"config"}, args...))
	err := root.Execute()
	return out.String(), err
}

// release is this build's contracts release, the one migrate stamps.
func release(t *testing.T) string {
	t.Helper()
	m, err := configdoc.Plan(configdoc.MankitSchema, "garden", nil)
	if err != nil || m.To == "" {
		t.Fatalf("this build names no contracts release: %+v, %v", m, err)
	}
	return m.To
}

// gardenFile is the mankit sample config.yaml (contracts' mankit/config/v1/samples), which sets every key, at version, "" for no metadata.contracts.
func gardenFile(t *testing.T, version string) string {
	t.Helper()
	sample, err := contracts.FS.ReadFile("mankit/config/v1/samples/config.json")
	if err != nil {
		t.Fatal(err)
	}
	stamp := ""
	if version != "" {
		stamp = `,
    "contracts": "` + version + `"`
	}
	text := strings.Replace(string(sample), `,
    "contracts": "2.43.1"`, stamp, 1)
	if text == string(sample) && version != "2.43.1" {
		t.Fatal("the sample names no metadata.contracts 2.43.1 to replace")
	}
	return text
}

// configFile writes text as the config.yaml of the app id in a new folder and gives its path.
func configFile(t *testing.T, id, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), id, "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An unstamped file on mankit/config/v1 is behind, from none, though it sets every key: check says so, in -o json and in words, the stamp as migrate's only work; migrate, asking nothing, stamps metadata.contracts with this build's release and keeps the report, from none, nothing moved; then check and migrate say up to date.
func TestAnUnstampedFileIsBehindUntilMigrateStampsIt(t *testing.T) {
	to := release(t)
	text := gardenFile(t, "")
	path := configFile(t, "garden", text)

	out, err := doorRun(t, configdoc.MankitSchema, "garden", path, "check", "-o", "json")
	var answer struct{ Data Check }
	if err != nil || json.Unmarshal([]byte(out), &answer) != nil {
		t.Fatalf("check -o json: %q, %v", out, err)
	}
	if c := answer.Data; c.UpToDate || c.From != "" || c.To != to || len(c.Defaults)+len(c.Asked)+len(c.Renames)+len(c.Removals) != 0 {
		t.Errorf("check -o json: %+v, want behind from \"\" to %s", c, to)
	}
	out, err = doorRun(t, configdoc.MankitSchema, "garden", path, "check")
	want := "file: " + path + "\nYour settings: no metadata.contracts, read as the oldest → " + to + "\n\nNothing else moves: migrate stamps metadata.contracts with " + to + ". Run `garden config migrate` to stamp it.\n"
	if err != nil || out != want {
		t.Errorf("check: %q, %v; want %q", out, err, want)
	}

	out, err = doorRun(t, configdoc.MankitSchema, "garden", path, "migrate")
	if err != nil {
		t.Fatalf("migrate: %q, %v", out, err)
	}
	var doc struct {
		Metadata struct{ Contracts string }
		Spec     map[string]any
	}
	if err := yaml.Unmarshal([]byte(file(t, path)), &doc); err != nil || doc.Metadata.Contracts != to || doc.Spec["theme"] != "nord" || doc.Spec["queue.wait"] != "45s" {
		t.Errorf("the file, %v:\n%s", err, file(t, path))
	}
	_, folder, ok := strings.Cut(out, "report: ")
	folder = strings.TrimSpace(folder)
	if !ok || !strings.HasSuffix(folder, "-"+report.NoVersion+"-"+to) {
		t.Fatalf("no report from none in:\n%s", out)
	}
	if got := file(t, filepath.Join(folder, "config.yaml.before")); got != text {
		t.Errorf("config.yaml.before:\n%s", got)
	}
	rec, err := report.Read("garden", filepath.Base(folder))
	r := rec.Report
	if err != nil || r.From != "" || r.To != to || len(r.Moved)+len(r.Defaults)+len(r.ChangedForYou)+len(r.Refused) != 0 {
		t.Errorf("the report: %+v, %v", r, err)
	}

	stamped := file(t, path)
	for _, verb := range []string{"check", "migrate"} {
		if out, err := doorRun(t, configdoc.MankitSchema, "garden", path, verb); err != nil || out != UpToDate+"\n" {
			t.Errorf("%s after migrate: %q, %v", verb, out, err)
		}
	}
	if got := file(t, path); got != stamped {
		t.Errorf("the stamped file changed:\n%s", got)
	}
}

// An unstamped file on a schema that takes no metadata.contracts (TakesContracts), an app-config one, stays as it is: check says up to date, and migrate says there is nothing to migrate and writes neither the file nor a report.
func TestAnUnstampedFileOnAnAppConfigSchemaIsUpToDate(t *testing.T) {
	const schema = "mankit/v5/app-config.schema.json"
	text := "theme: nord\n"
	path := configFile(t, "app-config", text)
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	if m, err := configdoc.Plan(schema, "app-config", &doc); err != nil || m.Unstamped || !m.UpToDate() {
		t.Fatalf("plan: %+v, %v", m, err)
	}
	if out, err := doorRun(t, schema, "app-config", path, "check"); err != nil || out != UpToDate+"\n" {
		t.Errorf("check: %q, %v", out, err)
	}
	if out, err := doorRun(t, schema, "app-config", path, "migrate"); err != nil || out != path+": these settings are not on config/v1 yet, so there is nothing to migrate\n" {
		t.Errorf("migrate: %q, %v", out, err)
	}
	if got := file(t, path); got != text {
		t.Errorf("the file changed:\n%s", got)
	}
	if list, err := report.List("app-config"); err != nil || len(list) != 0 {
		t.Errorf("reports %+v, %v; want none", list, err)
	}
}

// A file stamped at this build's release is up to date, and migrate leaves it byte for byte, its time too, keeping no report.
func TestAFileStampedAtTheReleaseIsUntouched(t *testing.T) {
	text := gardenFile(t, release(t))
	path := configFile(t, "garden-stamped", text)
	then := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"check", "migrate"} {
		if out, err := doorRun(t, configdoc.MankitSchema, "garden-stamped", path, verb); err != nil || out != UpToDate+"\n" {
			t.Errorf("%s: %q, %v", verb, out, err)
		}
	}
	if info, err := os.Stat(path); err != nil || file(t, path) != text || !info.ModTime().Equal(then) {
		t.Errorf("the file changed, %v:\n%s", err, file(t, path))
	}
	if list, err := report.List("garden-stamped"); err != nil || len(list) != 0 {
		t.Errorf("reports %+v, %v; want none", list, err)
	}
}

// No file is nothing to migrate: up to date, and neither a file nor a report is written.
func TestMigrateOfNoFileWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "garden-none", "config.yaml")
	for _, verb := range []string{"check", "migrate"} {
		if out, err := doorRun(t, configdoc.MankitSchema, "garden-none", path, verb); err != nil || out != UpToDate+"\n" {
			t.Errorf("%s: %q, %v", verb, out, err)
		}
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("the config folder was made: %v", err)
	}
	if list, err := report.List("garden-none"); err != nil || len(list) != 0 {
		t.Errorf("reports %+v, %v; want none", list, err)
	}
}

// migrateChoice gives the question config migrate asks next of the file, from its plan: a changed default's four options, then a rename Conflict's two, take-new and new-key suggested;
// it asks nothing when there is no question: no file, a file up to date, only moves that ask nothing, a file newer than the app, a build that names no contracts release.
func TestMigrateChoiceIsTheNextQuestion(t *testing.T) {
	text := "theme: nord\n"
	d := func(path string) settings.Door {
		return settings.Door{Path: func() string { return path }, Keys: settings.Keys(migrateApp.ID, migrateKeys...)} // the secret comes through the door's Keys, as the route takes it (L4)
	}
	choice := func(path string, m configdoc.Moves) (ask.Choice, bool) {
		t.Helper()
		door := d(path)
		return migrateChoice(door, migrateApp.ID, secrets(door.Keys), func(*yaml.Node) (configdoc.Moves, error) { return m, nil })(nil)
	}
	options := func(c ask.Choice) []string {
		var ids []string
		for _, o := range c.Options {
			ids = append(ids, o.ID)
		}
		return ids
	}

	conflict := configdoc.Rename{Key: "relay.code", By: "relay.key", Value: "code-invented-1", ByValue: "code-invented-2", Conflict: true}
	path := configAt(t, text)
	c, asks := choice(path, configdoc.Moves{From: "2.43.0", To: "2.44.0", Defaults: []configdoc.Changed{toastTime, queueWait}, Renames: []configdoc.Rename{conflict}})
	if !asks || c.Key != toastTime.Key || c.Suggested != takeNew || strings.Join(options(c), " ") != "keep-old take-new keep-old-all take-new-all" || c.Action.Type != ask.Settings {
		t.Fatalf("a changed default: %+v, %v", c, asks)
	}
	c, asks = choice(path, configdoc.Moves{From: "2.43.0", To: "2.44.0", Renames: []configdoc.Rename{conflict}})
	if !asks || c.Key != conflict.By || c.Suggested != newKey || strings.Join(options(c), " ") != "old-key new-key" || strings.Contains(c.Options[0].Label+c.Options[1].Label, "invented") {
		t.Fatalf("a rename Conflict, its secret values hidden: %+v, %v", c, asks)
	}

	for name, m := range map[string]configdoc.Moves{
		"up to date":   {From: "2.44.0", To: "2.44.0"},
		"silent moves": {From: "2.43.0", To: "2.44.0", Renames: []configdoc.Rename{{Key: "relay.host", By: "relay.addr", Value: "example.invalid"}}, Removals: []configdoc.Removed{{Key: "queue.depth", By: "queue.wait", In: "config/v2", Value: 4}}},
		"newer":        {From: "9.0.0", To: "2.44.0", Newer: true},
		"no release":   {Defaults: []configdoc.Changed{toastTime}},
	} {
		if c, asks := choice(path, m); asks {
			t.Errorf("%s: asks %+v", name, c)
		}
	}
	if c, asks := choice(filepath.Join(t.TempDir(), migrateApp.ID, "config.yaml"), configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime}}); asks {
		t.Errorf("no file: asks %+v", c)
	}
	if file(t, path) != text {
		t.Fatalf("migrateChoice wrote %q", file(t, path))
	}
}

// The one migrate loop refuses an app with no product ID before anything is written, so the CLI and POST MigratePath alike never keep a report without one (R10),
// and POST MigratePath's ChoiceFor asks no question for it, so its handler refuses at once (R15).
func TestMigrateRefusesAnAppWithNoProductID(t *testing.T) {
	text := "notify:\n  toast:\n    time: 5s\n"
	path := configAt(t, text)
	d := settings.Door{Path: func() string { return path }, Keys: settings.Keys(migrateApp.ID, migrateKeys...)}
	plan := func(*yaml.Node) (configdoc.Moves, error) {
		return configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime}}, nil
	}
	if _, asks := migrateChoice(d, "", secrets(d.Keys), plan)(nil); asks {
		t.Fatal("a question is asked for an app with no product ID")
	}
	if _, asks := migrateChoice(d, migrateApp.ID, secrets(d.Keys), plan)(nil); !asks {
		t.Fatal("no question is asked for the app")
	}
	choose := func(c ask.Choice) (string, error) { return c.Suggested, nil }
	planOnce, err := planned(d, plan)
	if err != nil {
		t.Fatal(err)
	}
	res, err := migrating(t.Context(), choose, true, store.App{}, d, secrets(d.Keys), true, planOnce)
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeFailed || !strings.Contains(p.Detail, "names no app") || len(p.At) != 1 || p.At[0].File != "config.yaml" || strings.Contains(p.Detail, path) {
		t.Fatalf("err %#v", err)
	}
	if res.Wrote || res.Folder != "" || file(t, path) != text {
		t.Fatalf("migrate wrote: %+v\n%s", res, file(t, path))
	}
}

// A file changed after migrate planned it, at any time before the write, is never written over: migrating runs on the one plan it is given, and the write takes it only while the file still holds the text that plan read (R17).
// It is refused as changedWhileAsked says it, the file named only by its name, and nothing is written or kept.
func TestMigrateOfAFileChangedSincePlannedWritesNothing(t *testing.T) {
	path := configAt(t, "notify:\n  toast:\n    time: 5s\n")
	d := settings.Door{Path: func() string { return path }, Keys: settings.Keys(migrateApp.ID, migrateKeys...)}
	p, err := planned(d, func(*yaml.Node) (configdoc.Moves, error) {
		return configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{toastTime}}, nil
	})
	if err != nil || p.done {
		t.Fatalf("plan %+v, %v", p, err)
	}
	since := "notify:\n  toast:\n    time: 7s\n"
	if err := os.WriteFile(path, []byte(since), 0o600); err != nil {
		t.Fatal(err)
	}
	choose := func(c ask.Choice) (string, error) { return c.Suggested, nil }
	res, err := migrating(t.Context(), choose, true, store.App{ID: migrateApp.ID, Command: migrateApp.Command, Version: migrateApp.Version}, d, secrets(d.Keys), false, p)
	var refused *problem.Problem
	if !errors.As(err, &refused) || refused.Type != problem.TypeRefused || refused.Reason != store.ReasonChanged ||
		refused.Detail != "config.yaml changed while migrate asked, so nothing was written; migrate again" ||
		len(refused.At) != 1 || refused.At[0].File != "config.yaml" || strings.Contains(refused.Detail, filepath.Dir(path)) {
		t.Fatalf("err %#v", err)
	}
	if res.Wrote || res.Folder != "" || file(t, path) != since {
		t.Fatalf("migrate wrote: %+v\n%s", res, file(t, path))
	}
}

// chosen's option check is the backstop serve's gate leaves (R17): given a question that has not the option the request picked, as when the question migrate asks is not the one answered, it picks nothing and refuses as changedWhileAsked says it.
// Its request comes through serve's gate, which alone marks one asked and answered: a choose question with keep-old answered, while chosen is given a rename conflict's question.
func TestChosenRefusesAnOptionItsQuestionHasNot(t *testing.T) {
	path := configAt(t, "theme: nord\n")
	d := settings.Door{Path: func() string { return path }}
	asked := ask.Choice{Action: ask.Action{Type: ask.Settings, What: "queue.wait: its default changed from 10s to 30s"}, Key: queueWait.Key,
		Options: []ask.Option{{ID: keepOld, Label: "Keep old"}, {ID: takeNew, Label: "Take new"}}, Suggested: takeNew}
	now := ask.Choice{Action: ask.Action{Type: ask.Settings, What: "old.name moves to new.name"}, Key: "new.name",
		Options: []ask.Option{{ID: oldKey, Label: "Keep old.name: a"}, {ID: newKey, Label: "Keep new.name: b"}}, Suggested: newKey}
	const token = "token-invented-9560"
	app := serve.App{ID: migrateApp.ID, Command: migrateApp.Command, Version: migrateApp.Version, Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v4", Mankit: "v7"}}}
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	tokens := filepath.Join(data, home.Org, home.Folder(app.ID), "servers")
	if err := os.MkdirAll(tokens, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tokens, "token"), []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var picked []string
	var errs []error
	h, err := app.Handler(serve.Site{Routes: []serve.Route{{Pattern: http.MethodPost + " " + MigratePath, Action: ask.Action{Type: ask.Settings},
		ChoiceFor: func(*http.Request) (ask.Choice, bool) { return asked, true },
		Handler: func(w http.ResponseWriter, r *http.Request) {
			option, err := chosen(d, r)(now)
			picked, errs = append(picked, option), append(errs, err)
			w.WriteHeader(http.StatusOK)
		}}}, Remember: func(ask.Type) error { return nil }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	send := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:7480"+target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	rec := send(MigratePath)
	var q struct{ Data ask.ChoiceQuestion }
	if rec.Code != http.StatusPreconditionRequired || json.Unmarshal(rec.Body.Bytes(), &q) != nil || q.Data.ID == "" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if rec := send(MigratePath + "?" + serve.ConfirmParam + "=" + q.Data.ID + "&" + serve.ChoiceParam + "=" + keepOld); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var refused *problem.Problem
	if len(errs) != 1 || picked[0] != "" || !errors.As(errs[0], &refused) || refused.Type != problem.TypeRefused || refused.Reason != store.ReasonChanged ||
		refused.Detail != "config.yaml changed while migrate asked, so nothing was written; migrate again" || len(refused.At) != 1 || refused.At[0].File != "config.yaml" {
		t.Fatalf("picked %q, errs %v", picked, errs)
	}
}
