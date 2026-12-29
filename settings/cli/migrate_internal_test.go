package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/report"
)

// migrateApp is the invented app the migrate tests answer as.
var migrateApp = serve.App{ID: "app", Command: "app", Version: "1.0.0"}

// migrateKeys is the invented app's own keys, as config migrate is given them: relay.code is Secret only here, not in d.Keys.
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
	d := settings.Door{Path: func() string { return path }, Keys: settings.Keys(migrateApp.ID)}
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		return migrate(cmd, migrateApp, d, secrets(migrateKeys, d.Keys), stamp, func(*yaml.Node) (configdoc.Moves, error) { return m, nil })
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
}

// A refusal writes nothing and keeps no report: a file newer than the app, and a build that names no contracts release.
func TestMigrateRefusesInOneLine(t *testing.T) {
	text := "theme: nord\n"
	for name, c := range map[string]struct {
		m    configdoc.Moves
		says string
	}{
		"newer":      {configdoc.Moves{From: "9.0.0", To: "2.44.0", Newer: true}, "update the app first"},
		"no release": {configdoc.Moves{Defaults: []configdoc.Changed{toastTime}}, "this build names no contracts release, so it cannot migrate; use a released build"},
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

// acmeSchema is the invented acme schema (configdoc's testdata) the unstamped-file tests plan on: no key a file below sets or leaves out has a default newer than its release, so only metadata.contracts can be behind.
const acmeSchema = "test/acme/config/v1"

// acmeRun is `<id> config check` or `<id> config migrate` (verb) of the config.yaml at path, planned by configdoc.Plan on acmeSchema, with no terminal. Check reads the schema as the door's; migrate stamps, as for a schema that takes metadata.contracts, through a door that names no schema, as a test schema is no contracts path for the door's write check.
func acmeRun(t *testing.T, id, path, verb string, args ...string) (string, error) {
	t.Helper()
	registerAcme(t)
	a := serve.App{ID: id, Command: id, Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "elderlygate", Envelope: "v2"}}}
	d := settings.Door{Path: func() string { return path }, Keys: settings.Keys(id)}
	var c *cobra.Command
	if verb == "check" {
		check := d
		check.Schema = acmeSchema
		c = checkConfig(a, nil, check, "o")
	} else {
		c = &cobra.Command{Use: "migrate", Args: cobra.NoArgs}
		ask.ChooseFlags(c)
		c.RunE = func(cmd *cobra.Command, _ []string) error {
			return migrate(cmd, a, d, secrets(nil, d.Keys), true, func(doc *yaml.Node) (configdoc.Moves, error) { return configdoc.Plan(acmeSchema, id, doc) })
		}
	}
	root := &cobra.Command{Use: id, SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(c)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(append([]string{verb}, args...))
	err := root.Execute()
	return out.String(), err
}

// registerAcme makes acmeSchema read configdoc's testdata acme schema.
func registerAcme(t *testing.T) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "..", "internal", "configdoc", "testdata", "acme-config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := configdoc.Register(acmeSchema, text); err != nil {
		t.Fatal(err)
	}
}

// acmeRelease is this build's contracts release, the one migrate stamps.
func acmeRelease(t *testing.T) string {
	t.Helper()
	registerAcme(t)
	m, err := configdoc.Plan(acmeSchema, "acme", nil)
	if err != nil || m.To == "" {
		t.Fatalf("this build names no contracts release: %+v, %v", m, err)
	}
	return m.To
}

// acmeFile is the invented acme config.yaml at contracts, "" for none, that sets every key with a history to today's default.
func acmeFile(contracts string) string {
	meta := "metadata:\n  id: acme\n"
	if contracts != "" {
		meta += "  contracts: " + contracts + "\n"
	}
	return "apiVersion: naywee/acme/config/v1\nkind: Config\n" + meta + "spec:\n  size: large\n  serve:\n    port: 8080\n"
}

// An unstamped file is behind, from none, though no key has anything to move: check says so, in -o json and in words; migrate, asking nothing, stamps metadata.contracts with this build's release and keeps the report, from none, nothing moved; then check and migrate say up to date.
func TestAnUnstampedFileIsBehindUntilMigrateStampsIt(t *testing.T) {
	to := acmeRelease(t)
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(acmeFile("")), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := acmeRun(t, "acme", path, "check", "-o", "json")
	var answer struct{ Data Check }
	if err != nil || json.Unmarshal([]byte(out), &answer) != nil {
		t.Fatalf("check -o json: %q, %v", out, err)
	}
	if c := answer.Data; c.UpToDate || c.From != "" || c.To != to || len(c.Defaults)+len(c.Asked)+len(c.Renames)+len(c.Removals) != 0 {
		t.Errorf("check -o json: %+v, want behind from \"\" to %s", c, to)
	}
	out, err = acmeRun(t, "acme", path, "check")
	if err != nil || !strings.Contains(out, "Your settings: no metadata.contracts, read as the oldest → "+to+"\n") || strings.Contains(out, UpToDate) {
		t.Errorf("check: %q, %v", out, err)
	}

	out, err = acmeRun(t, "acme", path, "migrate")
	if err != nil {
		t.Fatalf("migrate: %q, %v", out, err)
	}
	var doc struct {
		Metadata struct{ Contracts string }
		Spec     map[string]any
	}
	if err := yaml.Unmarshal([]byte(file(t, path)), &doc); err != nil || doc.Metadata.Contracts != to || doc.Spec["size"] != "large" {
		t.Errorf("the file, %v:\n%s", err, file(t, path))
	}
	_, folder, ok := strings.Cut(out, "report: ")
	folder = strings.TrimSpace(folder)
	if !ok || !strings.HasSuffix(folder, "-"+report.NoVersion+"-"+to) {
		t.Fatalf("no report from none in:\n%s", out)
	}
	if got := file(t, filepath.Join(folder, "config.yaml.before")); got != acmeFile("") {
		t.Errorf("config.yaml.before:\n%s", got)
	}
	rec, err := report.Read("acme", filepath.Base(folder))
	r := rec.Report
	if err != nil || r.From != "" || r.To != to || len(r.Moved)+len(r.Defaults)+len(r.ChangedForYou)+len(r.Refused) != 0 {
		t.Errorf("the report: %+v, %v", r, err)
	}

	stamped := file(t, path)
	for _, verb := range []string{"check", "migrate"} {
		if out, err := acmeRun(t, "acme", path, verb); err != nil || out != UpToDate+"\n" {
			t.Errorf("%s after migrate: %q, %v", verb, out, err)
		}
	}
	if got := file(t, path); got != stamped {
		t.Errorf("the stamped file changed:\n%s", got)
	}
}

// A file stamped at this build's release is up to date, and migrate leaves it byte for byte, its time too, keeping no report.
func TestAFileStampedAtTheReleaseIsUntouched(t *testing.T) {
	text := acmeFile(acmeRelease(t))
	path := filepath.Join(t.TempDir(), "acme-stamped", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"check", "migrate"} {
		if out, err := acmeRun(t, "acme-stamped", path, verb); err != nil || out != UpToDate+"\n" {
			t.Errorf("%s: %q, %v", verb, out, err)
		}
	}
	if info, err := os.Stat(path); err != nil || file(t, path) != text || !info.ModTime().Equal(then) {
		t.Errorf("the file changed, %v:\n%s", err, file(t, path))
	}
	if list, err := report.List("acme-stamped"); err != nil || len(list) != 0 {
		t.Errorf("reports %+v, %v; want none", list, err)
	}
}

// No file is nothing to migrate: up to date, and neither a file nor a report is written.
func TestMigrateOfNoFileWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme-none", "config.yaml")
	for _, verb := range []string{"check", "migrate"} {
		if out, err := acmeRun(t, "acme-none", path, verb); err != nil || out != UpToDate+"\n" {
			t.Errorf("%s: %q, %v", verb, out, err)
		}
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Errorf("the config folder was made: %v", err)
	}
	if list, err := report.List("acme-none"); err != nil || len(list) != 0 {
		t.Errorf("reports %+v, %v; want none", list, err)
	}
}
