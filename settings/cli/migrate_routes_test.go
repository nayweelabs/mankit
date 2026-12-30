package cli_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/cli"
	"go.naywee.com/mankit/v5/settings/report"
	"go.naywee.com/mankit/v5/store"
)

// acmeSchema is the invented app acme's config/v1 (configdoc's testdata): size's and serve.port's defaults changed, serve.open is replaced by serve.browser.
const acmeSchema = "test/acme/config/v1"

// onMankitV7 is the contract the migrate routes answer on: mankit/v7, whose MigrateReport and MigrateReportList they answer, on envelope/v4.
var onMankitV7 = []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v4", Mankit: "v7"}}

// acmeText is acme's config.yaml at contracts version, its keys spec, each line indented under spec.
func acmeText(version, spec string) string {
	return "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\n  contracts: " + version + "\nspec:\n" + spec
}

// Invented acme files: twoAsked has two changed defaults it never sets (size and serve.port) and a silent rename; silentOnly only the rename and the stamp; conflict a rename whose new key is set to another value.
var (
	twoAsked   = acmeText("2.41.0", "  serve:\n    open: true\n")
	silentOnly = acmeText("2.44.0", "  size: small\n  serve:\n    port: 7070\n    open: true\n")
	conflict   = acmeText("2.44.0", "  size: small\n  serve:\n    port: 7070\n    open: true\n    browser: fox-invented-1\n")
)

// acmeSite is a site serving acme's config door, on acmeSchema, over a config.yaml holding text in a folder named acme, so the plan and the reports are acme's; keys are acme's own beside mankit's.
func acmeSite(t *testing.T, text string, keys ...settings.Key) *site {
	t.Helper()
	schema, err := os.ReadFile(filepath.Join("..", "..", "internal", "configdoc", "testdata", "acme-config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := configdoc.Register(acmeSchema, schema); err != nil {
		t.Fatal(err)
	}
	path := acmeFile(t, text)
	return &site{t: t, path: path, contracts: onMankitV7, door: settings.Door{Path: func() string { return path }, Keys: settings.Keys("acme", keys...), Schema: acmeSchema}}
}

// acmeFile writes text as acme's config.yaml in a new folder and gives its path.
func acmeFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// acmeRelease is this build's contracts release, the one migrate stamps.
func acmeRelease(t *testing.T) string {
	t.Helper()
	m, err := configdoc.Plan(acmeSchema, "acme", nil)
	if err != nil || m.To == "" {
		t.Fatalf("this build names no contracts release: %+v, %v", m, err)
	}
	return m.To
}

// choiceAsked is the choose Question a 428 answers with, checked against question/v2.
func choiceAsked(t *testing.T, rec *httptest.ResponseRecorder) ask.ChoiceQuestion {
	t.Helper()
	if rec.Code != http.StatusPreconditionRequired {
		t.Fatalf("status %d, want 428:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("question/v2/question.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a question/v2 Question: %v\n%s", err, rec.Body)
	}
	var e struct{ Data ask.ChoiceQuestion }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Data.Style != ask.QuestionChoose {
		t.Fatalf("not a choose Question: %v\n%s", err, rec.Body)
	}
	return e.Data
}

// migrateReport is the MigrateReport a 200 answers with, checked against mankit/v7 migrate-report.
func migrateReport(t *testing.T, rec *httptest.ResponseRecorder) cli.MigrateReport {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200:\n%s", rec.Code, rec.Body)
	}
	return reportIn(t, rec.Body.Bytes())
}

// reportIn is the MigrateReport answer body, from HTTP or -o json, checked against mankit/v7 migrate-report.
func reportIn(t *testing.T, body []byte) cli.MigrateReport {
	t.Helper()
	if err := contracts.Validate("mankit/v7/migrate-report.schema.json", body); err != nil {
		t.Fatalf("not a MigrateReport: %v\n%s", err, body)
	}
	var e struct {
		Kind string
		Data cli.MigrateReport
	}
	if err := json.Unmarshal(body, &e); err != nil || e.Kind != cli.MigrateReportKind {
		t.Fatalf("not a MigrateReport: %v\n%s", err, body)
	}
	return e.Data
}

// configCheck is the ConfigCheck a 200 answers with, checked against mankit/v7 config-check.
func configCheck(t *testing.T, rec *httptest.ResponseRecorder) cli.Check {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200:\n%s", rec.Code, rec.Body)
	}
	if err := contracts.Validate("mankit/v7/config-check.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not a ConfigCheck: %v\n%s", err, rec.Body)
	}
	var e struct {
		Kind string
		Data cli.Check
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Kind != cli.CheckKind {
		t.Fatalf("not a ConfigCheck: %v\n%s", err, rec.Body)
	}
	return e.Data
}

// onV4 is the one Problem of a refusal on envelope/v4, checked against it and problem/v3.
func onV4(t *testing.T, rec *httptest.ResponseRecorder, status int) problem.Problem {
	t.Helper()
	if err := contracts.Validate("envelope/v4/envelope.schema.json", rec.Body.Bytes()); err != nil {
		t.Fatalf("not on envelope/v4: %v\n%s", err, rec.Body)
	}
	var e struct{ Errors []json.RawMessage }
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || len(e.Errors) != 1 {
		t.Fatalf("%v\n%s", err, rec.Body)
	}
	if err := contracts.Validate("problem/v3/problem.schema.json", e.Errors[0]); err != nil {
		t.Fatalf("not a problem/v3: %v\n%s", err, e.Errors[0])
	}
	return refusal(t, rec, status)
}

// answering is the target of the page's answer to q: option picked.
func answering(q ask.ChoiceQuestion, option string) string {
	return cli.MigratePath + "?" + serve.ConfirmParam + "=" + q.ID + "&" + serve.ChoiceParam + "=" + option
}

// optionIDs is the ids of q's options, in order.
func optionIDs(q ask.ChoiceQuestion) string {
	ids := make([]string, len(q.Options))
	for i, o := range q.Options {
		ids[i] = o.ID
	}
	return strings.Join(ids, " ")
}

// savedReports is every report kept for acme, oldest first.
func savedReports(t *testing.T) []report.Record {
	t.Helper()
	list, err := report.List("acme")
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// POST /api/config/migrate asks one changed default a POST, as a 428 choose Question with the four options, take-new suggested, writing nothing;
// each answer writes that one, keep-old as a set value, and answers the report it saved, the page POSTs again for the next, and the last answer moves the silent rename and stamps the file;
// then nothing is left: 200 ConfigCheck, up to date. Both reports are listed and read.
func TestPostMigrateAsksOneQuestionAPost(t *testing.T) {
	s := acmeSite(t, twoAsked)
	h := s.server(nil)

	first := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	if optionIDs(first) != "keep-old take-new keep-old-all take-new-all" || first.Suggested != "take-new" || first.Action != ask.Settings {
		t.Fatalf("the first question: %+v", first)
	}
	if s.file() != twoAsked {
		t.Fatalf("a question wrote %q", s.file())
	}
	r := migrateReport(t, fromPage(t, h, http.MethodPost, answering(first, "keep-old"), ""))
	if len(r.Defaults) != 1 || r.Defaults[0].Key != first.Key || r.Defaults[0].Taken || len(r.Moved) != 0 || r.App != "acme" || r.Name == "" {
		t.Fatalf("the first answer's report: %+v", r)
	}
	if got := s.file(); !strings.Contains(got, "contracts: 2.41.0") || !strings.Contains(got, "open: true") {
		t.Fatalf("the first answer is written stamped or with the rename:\n%s", got)
	}

	second := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	if second.Key == first.Key || optionIDs(second) != optionIDs(first) {
		t.Fatalf("the second question: %+v", second)
	}
	last := migrateReport(t, fromPage(t, h, http.MethodPost, answering(second, "take-new"), ""))
	if len(last.Defaults) != 1 || last.Defaults[0].Key != second.Key || !last.Defaults[0].Taken ||
		len(last.Moved) != 1 || last.Moved[0].From != "serve.open" || last.Moved[0].To != "serve.browser" {
		t.Fatalf("the last answer's report: %+v", last)
	}
	if got := s.file(); !strings.Contains(got, "contracts: "+acmeRelease(t)) || strings.Contains(got, "open:") {
		t.Fatalf("the last answer did not stamp the file and move the rename:\n%s", got)
	}

	if c := configCheck(t, fromPage(t, h, http.MethodPost, cli.MigratePath, "")); !c.UpToDate {
		t.Fatalf("after the last answer: %+v", c)
	}
	list := savedReports(t)
	if len(list) != 2 || list[0].Name != r.Name || list[1].Name != last.Name {
		t.Fatalf("the reports kept: %+v", list)
	}
	if got := migrateReport(t, call(t, h, http.MethodGet, cli.ReportsPath+"/"+last.Name, "")); got.Name != last.Name || len(got.Moved) != 1 {
		t.Fatalf("GET of the last report: %+v", got)
	}
}

// A "for all" answer answers every changed default at once, so one POST writes them all and stamps the file; a program's yes in one call takes each suggested option, as --yes does, and reports them as chosen for you.
func TestPostMigrateAnswersForAll(t *testing.T) {
	for _, c := range []struct{ option, taken string }{{"keep-old-all", "false"}, {"take-new-all", "true"}, {"yes", "--yes"}} {
		t.Run(c.option, func(t *testing.T) {
			s := acmeSite(t, twoAsked)
			h := s.server(nil)
			var r cli.MigrateReport
			if c.option == "yes" {
				r = migrateReport(t, call(t, h, http.MethodPost, cli.MigratePath+"?"+serve.ConfirmParam+"="+serve.ConfirmYes, ""))
			} else {
				q := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
				r = migrateReport(t, fromPage(t, h, http.MethodPost, answering(q, c.option), ""))
			}
			switch c.taken {
			case "--yes":
				if len(r.Defaults) != 0 || len(r.ChangedForYou) != 2 || r.ChangedForYou[0].Why != "a yes in one call took the suggested option" {
					t.Fatalf("report %+v", r)
				}
			default:
				if len(r.Defaults) != 2 || len(r.ChangedForYou) != 0 {
					t.Fatalf("report %+v", r)
				}
				for _, d := range r.Defaults {
					if (d.Taken && c.taken != "true") || (!d.Taken && c.taken != "false") {
						t.Fatalf("report %+v", r)
					}
				}
			}
			if got := s.file(); !strings.Contains(got, "contracts: "+acmeRelease(t)) || strings.Contains(got, "open:") {
				t.Fatalf("the file is not migrated:\n%s", got)
			}
		})
	}
}

// A rename Conflict, the old key and its new one both set to other values, is asked with its two options, new-key suggested; old-key keeps the old key's value in the new key's place.
func TestPostMigrateAsksAboutARenameConflict(t *testing.T) {
	s := acmeSite(t, conflict)
	h := s.server(nil)
	q := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	if q.Key != "serve.browser" || optionIDs(q) != "old-key new-key" || q.Suggested != "new-key" {
		t.Fatalf("question %+v", q)
	}
	r := migrateReport(t, fromPage(t, h, http.MethodPost, answering(q, "old-key"), ""))
	if len(r.Moved) != 1 || r.Moved[0].From != "serve.open" || r.Moved[0].To != "serve.browser" || r.Moved[0].Value != "true" {
		t.Fatalf("report %+v", r)
	}
	if got := s.file(); strings.Contains(got, "open:") || strings.Contains(got, "fox-invented-1") || !strings.Contains(got, "browser:") {
		t.Fatalf("the file:\n%s", got)
	}
}

// A secret's value, a key Secret in the door's Keys, is shown settings.Hidden in the question, in the report the POST answers and in the one GET reads back, as config check hides it.
func TestPostMigrateHidesSecretsAsCheck(t *testing.T) {
	s := acmeSite(t, conflict, settings.Key{Name: "serve.browser", Secret: true})
	h := s.server(nil)
	rec := fromPage(t, h, http.MethodPost, cli.MigratePath, "")
	q := choiceAsked(t, rec)
	if body := rec.Body.String(); strings.Contains(body, "invented") {
		t.Fatalf("the question shows the secret:\n%s", body)
	}
	if !strings.Contains(q.Options[1].Label, settings.Hidden) {
		t.Fatalf("question %+v", q)
	}
	rec = fromPage(t, h, http.MethodPost, answering(q, "new-key"), "")
	r := migrateReport(t, rec)
	if strings.Contains(rec.Body.String(), "invented") || len(r.Moved) != 1 || r.Moved[0].Value != settings.Hidden {
		t.Fatalf("the report shows the secret:\n%s", rec.Body)
	}
	if read := call(t, h, http.MethodGet, cli.ReportsPath+"/"+r.Name, ""); strings.Contains(read.Body.String(), "invented") {
		t.Fatalf("the report read back shows the secret:\n%s", read.Body)
	}
}

// A secret on a changed default, serve.port Secret in the door's Keys, is shown settings.Hidden in its question and in the report the POST answers and the one GET reads back; its old and new defaults, 7070 and 8080, are never shown.
func TestPostMigrateHidesASecretChangedDefault(t *testing.T) {
	s := acmeSite(t, twoAsked, settings.Key{Name: "serve.port", Secret: true})
	h := s.server(nil)
	shows := func(texts ...string) bool {
		for _, text := range texts {
			if strings.Contains(text, "7070") || strings.Contains(text, "8080") {
				return true
			}
		}
		return false
	}
	q := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	if q.Key != "serve.port" {
		migrateReport(t, fromPage(t, h, http.MethodPost, answering(q, "keep-old"), ""))
		q = choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	}
	labels := make([]string, len(q.Options))
	for i, o := range q.Options {
		labels[i] = o.Label
	}
	if q.Key != "serve.port" || strings.Count(q.Detail, settings.Hidden) != 2 || shows(append(labels, q.Detail)...) {
		t.Fatalf("question %+v", q)
	}
	r := migrateReport(t, fromPage(t, h, http.MethodPost, answering(q, "take-new"), ""))
	read := migrateReport(t, call(t, h, http.MethodGet, cli.ReportsPath+"/"+r.Name, ""))
	for _, got := range []cli.MigrateReport{r, read} {
		if len(got.Defaults) != 1 || got.Defaults[0].Key != "serve.port" || got.Defaults[0].Old != settings.Hidden || got.Defaults[0].New != settings.Hidden {
			t.Fatalf("report %+v", got)
		}
	}
}

// A file a newer release moved, and a build that names no contracts release, are refused 400 in the CLI's sentence, the file named only by its name, and nothing is written or kept.
func TestPostMigrateRefusesAsTheCLI(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		plan *configdoc.Moves
		says string
	}{
		"newer":      {text: acmeText("99.0.0", "  size: small\n"), says: "your settings were moved by a newer acme (contracts 99.0.0;"},
		"no release": {text: twoAsked, plan: &configdoc.Moves{Defaults: []configdoc.Changed{{Key: "size", Path: []string{"size"}, Old: "medium", New: "large"}}}, says: "this build names no contracts release, so it cannot migrate; use a released build"},
	} {
		t.Run(name, func(t *testing.T) {
			s := acmeSite(t, c.text)
			if c.plan != nil {
				cli.PlanAs(t, *c.plan)
			}
			p := onV4(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, ""), http.StatusBadRequest)
			if p.Type != problem.TypeRefused || !strings.HasPrefix(p.Detail, c.says) || len(p.At) != 1 || p.At[0].File != "config.yaml" || strings.Contains(p.Detail, s.path) {
				t.Fatalf("problem %#v", p)
			}
			if s.file() != c.text || len(savedReports(t)) != 0 {
				t.Fatalf("written: %q", s.file())
			}
		})
	}
}

// Nothing to do answers 200 ConfigCheck, up to date, as config check says it, and writes nothing: a file stamped at the release with every key set, and a door whose schema is not on config/v1.
func TestPostMigrateWithNothingToDo(t *testing.T) {
	done := acmeText(acmeRelease(t), "  size: small\n  serve:\n    port: 7070\n")
	s := acmeSite(t, done)
	if c := configCheck(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, "")); !c.UpToDate || c.File != s.path {
		t.Fatalf("check %+v", c)
	}
	if s.file() != done || len(savedReports(t)) != 0 {
		t.Fatalf("written: %q", s.file())
	}

	s = newSite(t)
	s.contracts = onMankitV7
	if c := configCheck(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, "")); c.File != s.path {
		t.Fatalf("check %+v", c)
	}
	if s.file() != original {
		t.Fatalf("written: %q", s.file())
	}
}

// A POST that asks nothing, only a silent rename and the stamp (M5), is written all the same and answers its report, which lists the move (R8).
func TestPostMigrateOfSilentMovesWrites(t *testing.T) {
	s := acmeSite(t, silentOnly)
	r := migrateReport(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, ""))
	if len(r.Moved) != 1 || r.Moved[0].From != "serve.open" || r.Moved[0].To != "serve.browser" || len(r.Defaults) != 0 {
		t.Fatalf("report %+v", r)
	}
	if got := s.file(); !strings.Contains(got, "contracts: "+acmeRelease(t)) || strings.Contains(got, "open:") || !strings.Contains(got, "browser:") {
		t.Fatalf("the file:\n%s", got)
	}
}

// A renamed key's value that the key in its place refuses by its type is never moved: the migrate is refused, 400, at the line the value would take (the old key's) and the new key's path, in the reader's words, pinned here; it writes nothing and keeps no report.
// The narrow acme takes serve.open as a whole number too, which serve.browser, a name or true or false, refuses.
func TestPostMigrateOfARenameTheNewTypeRefusesWritesNothing(t *testing.T) {
	text := acmeText("2.44.0", "  size: small\n  serve:\n    port: 7070\n    open: 3\n")
	s := acmeSite(t, text)
	schema, err := os.ReadFile(filepath.Join("..", "..", "internal", "configdoc", "testdata", "acme-config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	wide := strings.Replace(string(schema), `"open": {
              "type": "boolean",`, `"open": {
              "type": ["boolean", "integer"],`, 1)
	if wide == string(schema) {
		t.Fatal("the test's schema did not change")
	}
	if err := configdoc.Register(acmeSchema, []byte(wide)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = configdoc.Register(acmeSchema, schema) })
	p := onV4(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, ""), http.StatusBadRequest)
	if p.Type != problem.TypeRefused || p.Detail != "got number, want boolean or string" || len(p.At) != 1 || p.At[0] != (problem.Place{File: "config.yaml", Line: 10, Path: "/spec/serve/browser"}) {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != text || len(savedReports(t)) != 0 {
		t.Fatalf("written: %q", s.file())
	}
}

// A POST that asked nothing when it came, but whose file has a question by the time its handler runs, writes nothing and keeps no report: refused, 409, reason changed (serve.Unasked, R8).
func TestPostMigrateOfAQuestionThatCameUpSinceWritesNothing(t *testing.T) {
	s := acmeSite(t, silentOnly)
	s.between = func() {
		if err := os.WriteFile(s.path, []byte(twoAsked), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := onV4(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, ""), http.StatusConflict)
	// serve.Unasked's refusal, not changedWhileAsked's: the request asked nothing, so its answer is no answer.
	if p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged || !strings.Contains(p.Detail, "was not asked then") {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != twoAsked || len(savedReports(t)) != 0 {
		t.Fatalf("written: %q", s.file())
	}
}

// An answer whose question is no longer the first one when the handler plans again, as the file changed after serve's gate took it, is refused 409 changed (serve.Unasked) and nothing is written or kept,
// even when the question asked now has the same options: another changed default, as the one answered is set since, which keep-old would otherwise answer.
func TestPostMigrateOfAnotherQuestionWithTheSameOptionsWritesNothing(t *testing.T) {
	s := acmeSite(t, twoAsked)
	h := s.server(nil)
	q := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	since := map[string]string{
		"size":       acmeText("2.41.0", "  size: small\n  serve:\n    open: true\n"),
		"serve.port": acmeText("2.41.0", "  serve:\n    port: 7070\n    open: true\n"),
	}[q.Key]
	if since == "" {
		t.Fatalf("the first question: %+v", q)
	}
	s.between = func() {
		if err := os.WriteFile(s.path, []byte(since), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := onV4(t, fromPage(t, h, http.MethodPost, answering(q, "keep-old"), ""), http.StatusConflict)
	if p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged || !strings.Contains(p.Detail, "was not asked then") || strings.Contains(p.Detail, s.path) {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != since || len(savedReports(t)) != 0 {
		t.Fatalf("written: %q", s.file())
	}
}

// An answer whose file is up to date by the time the handler plans again, as it changed after serve's gate took the answer, finds no question to answer: the gate asked and the handler asks nothing, so it is refused 409 changed (serve.Unasked) and nothing is written or kept.
func TestPostMigrateOfAFileUpToDateSinceItWasAskedWritesNothing(t *testing.T) {
	s := acmeSite(t, twoAsked)
	h := s.server(nil)
	q := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	done := acmeText(acmeRelease(t), "  size: small\n  serve:\n    port: 7070\n")
	s.between = func() {
		if err := os.WriteFile(s.path, []byte(done), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := onV4(t, fromPage(t, h, http.MethodPost, answering(q, q.Suggested), ""), http.StatusConflict)
	if p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged || !strings.Contains(p.Detail, "was not asked then") || strings.Contains(p.Detail, s.path) {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != done || len(savedReports(t)) != 0 {
		t.Fatalf("written: %q", s.file())
	}
}

// A failure a migrate route answers names the file only by its name, never by the path it is at: a config.yaml that is not YAML.
func TestPostMigrateFailureNamesTheFileOnly(t *testing.T) {
	text := "spec: [size\n"
	s := acmeSite(t, text)
	p := onV4(t, fromPage(t, s.server(nil), http.MethodPost, cli.MigratePath, ""), http.StatusInternalServerError)
	if p.Type != problem.TypeFailed || !strings.HasPrefix(p.Detail, "config.yaml: ") || strings.Contains(p.Detail, s.path) || strings.Contains(p.Detail, filepath.Dir(s.path)) {
		t.Fatalf("problem %#v", p)
	}
	if s.file() != text || len(savedReports(t)) != 0 {
		t.Fatalf("written: %q", s.file())
	}
}

// A POST migrate whose report is not kept, as acme's data folder is a link the store refuses, says on the page that config.yaml was migrated and its report was not kept (R22), without the data folder's path: the store names the folder relative to it (R21).
func TestPostMigrateWhoseReportIsNotKeptNamesNoDataPath(t *testing.T) {
	s := acmeSite(t, silentOnly)
	h := s.server(nil) // first: it gives the test a data folder of its own, where the link then goes
	root, err := home.Data()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, home.Folder("acme"))); err != nil {
		t.Fatal(err)
	}
	p := onV4(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""), http.StatusInternalServerError)
	if p.Type != problem.TypeFailed || !strings.HasPrefix(p.Detail, "config.yaml was migrated, but its report was not kept: ") || strings.Contains(p.Title, root) || strings.Contains(p.Detail, root) || !strings.Contains(p.Detail, home.Folder("acme")) {
		t.Fatalf("problem %#v", p)
	}
	if len(p.At) == 0 || p.At[0].File != "config.yaml" {
		t.Fatalf("places %+v, want config.yaml first", p.At)
	}
	for _, at := range p.At {
		if strings.Contains(at.File, root) {
			t.Fatalf("place %+v", at)
		}
	}
}

// The CLI and HTTP run one migrate: two copies of one file, given the same answers by `config migrate` with no terminal and by POST /api/config/migrate, end as the same text, and their reports are the same apart from their time and name, all kept for the one app the folder names.
// config migrate -o json answers the same MigrateReport after each answer, the next question its exit-3 refusal, and ConfigCheck once nothing is left.
func TestCLIAndHTTPMigrateAlike(t *testing.T) {
	s := acmeSite(t, twoAsked)
	h := s.server(nil)
	cliPath := acmeFile(t, twoAsked)
	root := func() *cobra.Command {
		r := &cobra.Command{Use: "acme", SilenceUsage: true, SilenceErrors: true}
		cli.AddDoorTo(r, serve.App{ID: "acme", Command: "acme", Version: "1.0.0", Contracts: onMankitV7}, settings.Keys("acme"), settings.Door{Path: func() string { return cliPath }, Schema: acmeSchema})
		r.SetIn(strings.NewReader(""))
		return r
	}
	cliRun := func(args ...string) (string, *ask.Asked) {
		t.Helper()
		out, err := run(t, root(), append([]string{"config", "migrate", "-o", "json"}, args...)...)
		var asked *ask.Asked
		if err != nil && !errors.As(err, &asked) {
			t.Fatalf("config migrate %v: %v\n%s", args, err, out)
		}
		return out, asked
	}

	_, asked := cliRun()
	if asked == nil {
		t.Fatal("config migrate asked nothing")
	}
	q := choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	if asked.Question.Key != q.Key {
		t.Fatalf("the CLI asks %s first, HTTP %s", asked.Question.Key, q.Key)
	}
	out, next := cliRun("--confirm", asked.Question.ID, "--choice", "keep-old")
	if next == nil {
		t.Fatal("the first answer left no question")
	}
	cliFirst := reportIn(t, []byte(out))
	httpFirst := migrateReport(t, fromPage(t, h, http.MethodPost, answering(q, "keep-old"), ""))

	q = choiceAsked(t, fromPage(t, h, http.MethodPost, cli.MigratePath, ""))
	if next.Question.Key != q.Key {
		t.Fatalf("the CLI asks %s next, HTTP %s", next.Question.Key, q.Key)
	}
	out, left := cliRun("--confirm", next.Question.ID, "--choice", "take-new")
	if left != nil {
		t.Fatalf("the last answer asks %+v", left.Question)
	}
	cliLast := reportIn(t, []byte(out))
	httpLast := migrateReport(t, fromPage(t, h, http.MethodPost, answering(q, "take-new"), ""))

	cliText, err := os.ReadFile(cliPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(cliText) != s.file() {
		t.Fatalf("the CLI wrote\n%s\nHTTP wrote\n%s", cliText, s.file())
	}
	same := func(a, b cli.MigrateReport) bool {
		a.Name, b.Name, a.At = "", "", b.At
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		return string(x) == string(y)
	}
	if !same(cliFirst, httpFirst) || !same(cliLast, httpLast) {
		t.Fatalf("the reports differ:\nCLI %+v\n    %+v\nHTTP %+v\n     %+v", cliFirst, cliLast, httpFirst, httpLast)
	}
	names := []string{cliFirst.Name, httpFirst.Name, cliLast.Name, httpLast.Name} // in the order they ran
	list := savedReports(t)
	if len(list) != 4 || !slices.EqualFunc(list, names, func(r report.Record, n string) bool { return r.Name == n }) {
		t.Fatalf("the reports kept for acme: %+v, want %v", list, names)
	}

	out, _ = cliRun()
	var done struct {
		Kind string
		Data cli.Check
	}
	if err := contracts.Validate("mankit/v7/config-check.schema.json", []byte(out)); err != nil || json.Unmarshal([]byte(out), &done) != nil || done.Kind != cli.CheckKind || !done.Data.UpToDate {
		t.Fatalf("config migrate -o json with nothing left: %v\n%s", err, out)
	}
}

// A page that keeps each old default over several POSTs is asked each key once (D890, D1119): a key a POST kept reads as held at its old default (D1113), and the open run's saved report says it was answered, so the next POST asks the next key;
// the last answer stamps the file, the values kept, and then nothing is left. The answer shows no mark of the open run, which contracts mankit/v7 migrate-report does not take.
func TestPostMigrateKeepingOldDefaultsAsksNoKeyTwice(t *testing.T) {
	held := acmeText("2.41.0", "  size: medium\n  serve:\n    port: 7070\n")
	s := acmeSite(t, held)
	h := s.server(nil)
	asked := map[string]bool{}
	for range 4 {
		rec := fromPage(t, h, http.MethodPost, cli.MigratePath, "")
		if rec.Code == http.StatusOK {
			if c := configCheck(t, rec); !c.UpToDate {
				t.Fatalf("nothing asked, yet not up to date: %+v", c)
			}
			break
		}
		q := choiceAsked(t, rec)
		if asked[q.Key] {
			t.Fatalf("%s asked twice; asked before: %v\n%s", q.Key, asked, s.file())
		}
		asked[q.Key] = true
		answer := fromPage(t, h, http.MethodPost, answering(q, "keep-old"), "")
		if strings.Contains(answer.Body.String(), `"open"`) {
			t.Fatalf("the answer shows the open mark:\n%s", answer.Body)
		}
		if r := migrateReport(t, answer); len(r.Defaults) != 1 || r.Defaults[0].Key != q.Key || r.Defaults[0].Taken {
			t.Fatalf("the report of %s: %+v", q.Key, r)
		}
	}
	if len(asked) != 2 || !asked["size"] || !asked["serve.port"] {
		t.Fatalf("asked %v, want size and serve.port once each", asked)
	}
	got := s.file()
	if !strings.Contains(got, "contracts: "+acmeRelease(t)) || !strings.Contains(got, "size: medium") || !strings.Contains(got, "port: 7070") {
		t.Fatalf("the last answer did not stamp the file with the old values kept:\n%s", got)
	}
	list := savedReports(t)
	if len(list) != 2 || !list[0].Report.Open || list[1].Report.Open {
		t.Fatalf("the reports kept: the first open, the last finished: %+v", list)
	}
}
