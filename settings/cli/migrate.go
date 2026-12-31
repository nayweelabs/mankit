package cli

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/report"
	"go.naywee.com/mankit/v5/store"
)

// The options of a changed default's question (D890, M1): take-new is the suggested one, which Enter and --yes take; a "for all" answer answers the rest without asking.
const (
	keepOld    = "keep-old"
	takeNew    = "take-new"
	keepOldAll = "keep-old-all"
	takeNewAll = "take-new-all"
)

// The options of a rename Conflict's question, the old key and the key in its place both set to other values (M2): new-key is the suggested one. Either way the old key is dropped.
const (
	oldKey = "old-key"
	newKey = "new-key"
)

// byYes is why a value --yes, or a program's yes in one call, chose is in the report's "Changed for you, check" (D905, M4), the same words for the CLI and HTTP.
const byYes = "a yes in one call took the suggested option"

// migrateConfig is `config migrate`, through d: it moves config.yaml to this build's contracts release, as configdoc.Plan plans it for d's Schema, asking about each changed default (ask.Choose), and keeps a report (settings/report), each secret's value, as d.Keys marks it or by its name, shown settings.Hidden as config check shows it (secrets); short is the -o shorthand, "" for none.
// With -o json or yaml it answers what POST MigratePath answers (migrateAnswer): MigrateReportKind, the report it saved, else CheckKind, the file as config check sees it now; a question with no answer is the *ask.Asked refusal, exit 3, as every command gives it.
func migrateConfig(a serve.App, keys []settings.Key, d settings.Door, short string) *cobra.Command {
	c := &cobra.Command{
		Use:   "migrate",
		Short: "Move config.yaml to this release: ask about each changed default, move renamed keys and drop removed ones",
		Long: "Move config.yaml to this release: ask about each changed default, move renamed\n" +
			"keys and drop removed ones, and keep a report when it changes the file.\n" +
			"An app whose settings are not on config/v1 yet has nothing to migrate: it says\n" +
			"so and writes nothing (exit 0). A file moved by a newer release of the app, and\n" +
			"a build that is no release, are refused only once the app is on config/v1.",
		Args: cobra.NoArgs,
	}
	ask.ChooseFlags(c)
	out := a.PrinterShort(c, short)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		if err := out.Check(); err != nil {
			return err
		}
		path := d.Path()
		if path == "" {
			return settings.ErrNoConfigDir
		}
		id, secret := idOf(d, a.ID), secrets(d.Keys)
		takes, err := configdoc.TakesContracts(d.Schema)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if !takes {
			// M9: without a stamp, the next read would not know the answers were given, so nothing is written.
			check, err := checked(d, a.ID, secret)
			if err != nil {
				return err
			}
			return out.Print(cmd.OutOrStdout(), "", CheckKind, check, func(io.Writer) {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: these settings are not on config/v1 yet, so there is nothing to migrate\n", check.File)
			})
		}
		res, err := migrate(cmd, store.App{ID: id, Command: a.Command, Version: a.Version}, d, secret, true, planOf(d, id))
		if err != nil && res.Next != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), err) // a partial run's lost report on its own line first, then its question, exit 3
			return res.Next
		}
		if err != nil {
			return err
		}
		kind, data, err := migrateAnswer(d, id, secret, res.Folder)
		if err != nil {
			return err
		}
		w := cmd.OutOrStdout()
		if err := out.Print(w, "", kind, data, func(io.Writer) { printMigrated(w, res) }); err != nil {
			return err
		}
		return res.Next
	}
	return c
}

// idOf is the product ID the migrate plan and the reports of d's config.yaml take: the one its folder names (configdoc.IDOf), else fallback, so the CLI and HTTP plan and keep reports alike (R7).
func idOf(d settings.Door, fallback string) string {
	if d.Path != nil {
		if id := configdoc.IDOf(d.Path()); id != "" {
			return id
		}
	}
	return fallback
}

// planOf is the migrate plan of d's config.yaml for the app id: plan, configdoc.Plan, for d's Schema; the one plan the CLI, the question of POST MigratePath and its handler make.
func planOf(d settings.Door, id string) func(*yaml.Node) (configdoc.Moves, error) {
	return func(doc *yaml.Node) (configdoc.Moves, error) { return plan(d.Schema, id, doc) }
}

// migrateAnswer is what config migrate -o json and POST MigratePath answer after a run that kept its report in folder: MigrateReportKind, that report as report.Read reads it back; with no folder, nothing to do or nothing saved, CheckKind, the file as config check sees it now (checked).
func migrateAnswer(d settings.Door, id string, secret func(string) bool, folder string) (string, any, error) {
	if folder == "" {
		c, err := checked(d, id, secret)
		return CheckKind, c, err
	}
	rec, err := report.Read(id, filepath.Base(folder))
	if err != nil {
		return "", nil, err
	}
	return MigrateReportKind, reportOf(rec), nil
}

// printMigrated is res in words: "settings up to date" when nothing was written, else the report and the folder it is kept in.
func printMigrated(w io.Writer, res migrated) {
	if !res.Wrote {
		fmt.Fprintln(w, UpToDate)
		return
	}
	fmt.Fprint(w, res.Report.Text())
	if res.Folder != "" {
		fmt.Fprintf(w, "\nreport: %s\n", res.Folder)
	}
}

// migrate is config migrate of d's file for app with plan, each value secret names shown settings.Hidden, stamping metadata.contracts when stamp is set; each question is asked through ask.Choose, --yes taking each suggested option (migrating), on the one plan planned makes.
func migrate(cmd *cobra.Command, app store.App, d settings.Door, secret func(string) bool, stamp bool, plan func(*yaml.Node) (configdoc.Moves, error)) (migrated, error) {
	choose := func(c ask.Choice) (string, error) { return ask.Choose(cmd, c) }
	yes := cmd.Flag("yes").Value.String() == "true" // as ask.Choose reads it, so a --yes the app has already counts
	p, err := plannedFor(d, app.ID, plan)
	if err != nil {
		return migrated{}, err
	}
	return migrating(cmd.Context(), choose, yes, app, d, secret, stamp, p)
}

// migrated is what one run of migrating did: Wrote is set when it wrote the file, Report is what it wrote, and Folder where report.Write kept it, "" for none; Next is the question a run that answered only some asks next (*ask.Asked, M7), nil when none is left.
type migrated struct {
	Wrote  bool
	Folder string
	Report report.Report
	Next   error
}

// migrating is config migrate of d's file as p planned it, the one loop the CLI and POST MigratePath run, for app, whose ID the plan and the report take: "settings up to date", nothing written, when there is no file or nothing to do; refused as the plan's Refusal says;
// else each question answered through choose (ask.Choose, or the option a request picked), yes set for a --yes or a program's yes in one call, the file written once through d (d.Edit, so every writer rule holds), and the report kept with the text before. It prints nothing: the caller says what it did.
// The questions are the asking (M5): silent renames and removals write without one, and the report lists them.
// A question choose cannot answer yet (*ask.Asked) ends the asking: the answers given so far are written and Next is that question (M7), so each run answers one more; a run given no answer writes nothing and fails with it, as with any other error of choose.
// A report that cannot be kept after the write fails, with Wrote and Next still set. An app with no product ID is refused before anything is asked or written, as its report would have no app to be kept for (R10).
// p is read once, by the caller, and never again (R17): the write takes the text p read only while the file still holds it, else nothing is written (changedWhileAsked), so a file changed at any time after p was read, a check of the question asked included, is never written over.
func migrating(ctx context.Context, choose func(ask.Choice) (string, error), yes bool, app store.App, d settings.Door, secret func(string) bool, stamp bool, p filePlan) (migrated, error) {
	path, before, m := p.path, p.before, p.moves
	if p.done {
		return migrated{}, nil
	}
	if err := noProductID(app.ID, path); err != nil {
		return migrated{}, err
	}
	answers, r, next := answer(choose, yes, app.ID, secret, m)
	var asked *ask.Asked
	if next != nil && (!errors.As(next, &asked) || len(answers.Keep)+len(answers.OldKey) == 0) {
		return migrated{}, next
	}
	text, err := configdoc.Migrated(path, before, m, answers, stamp)
	if err != nil {
		return migrated{}, err
	}
	err = d.Edit(func(old []byte, there bool) ([]byte, error) {
		if !there || !bytes.Equal(old, before) {
			return nil, changedWhileAsked(path)
		}
		return text, nil
	})
	if err != nil {
		return migrated{}, err
	}
	if p.listErr != nil {
		return migrated{Wrote: true, Next: next}, reportNotKept(path, p.listErr)
	}
	written, err := os.ReadFile(path) // as the door wrote it, which may be more than text (a full write, G-CODE-9)
	if err != nil {
		return migrated{Wrote: true, Next: next}, reportNotKept(path, err)
	}
	r.Open, r.Run, r.After = next != nil, p.run, sum(written)
	if r.Run == "" {
		r.Run = sum(before) // this run's first report: the next ones of it carry the same
	}
	res := migrated{Wrote: true, Report: r, Next: next}
	if res.Folder, err = report.Write(ctx, app, r, before); err != nil {
		return res, reportNotKept(path, err)
	}
	return res, nil
}

// reportNotKept is the failure of a migrate that wrote path but kept no report, for err, report.Write's: one Problem whose own detail says both, so the page says the file was migrated too (R22).
// It is always failed, as the file was written: a refused cause would read as "nothing was written" (R24). It keeps err's reason only when err is a failed Problem, and names the file by its name, as its place too, as changedWhileAsked does.
// A failed cause with reason feature_needs_values would be answered 503 (serve.StatusOf), not 500; report.Write never fails with it, so the reason is passed on as it comes.
func reportNotKept(path string, err error) error {
	reason := ""
	var p *problem.Problem
	if errors.As(err, &p) && p.Type == problem.TypeFailed {
		reason = p.Reason
	}
	name := filepath.Base(path)
	return problem.FailAt(problem.TypeFailed, reason, name, fmt.Sprintf("%s was migrated, but its report was not kept: %v", name, err))
}

// changedWhileAsked is the refusal of a migrate whose file, or whose question, changed while it asked: nothing was written. One wording for the CLI and HTTP, the file named by its name only (R9).
func changedWhileAsked(path string) error {
	name := filepath.Base(path)
	return problem.FailAt(problem.TypeRefused, store.ReasonChanged, name, fmt.Sprintf("%s changed while migrate asked, so nothing was written; migrate again", name))
}

// noProductID is the refusal of a migrate of the config.yaml at path for an app whose product ID id is empty, such as one whose config folder names none, else nil: nothing was written, as no report can be kept without one.
// It is the one check migrating and firstChoice make, so POST MigratePath asks no question it would refuse the answer to.
func noProductID(id, path string) error {
	if id != "" {
		return nil
	}
	name := filepath.Base(path)
	return problem.FailAt(problem.TypeFailed, "", name, fmt.Sprintf("nothing was written: %s is in a folder that names no app, so migrate has no product ID to keep its report under", name))
}

// filePlan is d's config.yaml as planned read it once: path, text before, plan's Moves, done when nothing is left, and the open run ("" for a fresh one).
type filePlan struct {
	path    string
	before  []byte
	moves   configdoc.Moves
	done    bool
	run     string
	listErr error // report.List's failure: migrate still asks and writes, then fails as reportNotKept (R22)
}

// plannedFor is planned for app id going on with its open run (openRun), without the keys that run answered, so none is asked twice (D1113, D1119).
func plannedFor(d settings.Door, id string, plan func(*yaml.Node) (configdoc.Moves, error)) (filePlan, error) {
	p, err := planned(d, plan)
	if err != nil || p.done {
		return p, err
	}
	var done map[string]bool
	p.run, done, p.listErr = openRun(id, p.before, p.moves)
	p.moves = without(p.moves, done)
	p.done = p.moves.UpToDate()
	return p, nil
}

// openRun is app id's open run whose last report's After is before's sum, from m.From to m.To, and the keys its reports answered; "" and none when there is no such run.
func openRun(id string, before []byte, m configdoc.Moves) (string, map[string]bool, error) {
	if id == "" {
		return "", nil, nil
	}
	recs, err := report.List(id)
	if err != nil {
		return "", nil, err // a folder that cannot be listed is never "no open run"; a missing one lists empty (store.Data makes it)
	}
	now, run := sum(before), ""
	for i := len(recs) - 1; i >= 0 && run == ""; i-- {
		if r := recs[i].Report; recs[i].Problem == "" && r.Open && r.After == now && r.From == m.From && r.To == m.To {
			run = r.Run
		}
	}
	if run == "" {
		return "", nil, nil
	}
	done := map[string]bool{}
	for _, rec := range recs {
		if r := rec.Report; rec.Problem == "" && r.Open && r.Run == run {
			for _, x := range r.Defaults {
				done[x.Key] = true
			}
		}
	}
	return run, done, nil
}

// without is m less the changed defaults and kept keys named in done.
func without(m configdoc.Moves, done map[string]bool) configdoc.Moves {
	if len(done) == 0 {
		return m
	}
	m.Defaults = slices.DeleteFunc(slices.Clone(m.Defaults), func(c configdoc.Changed) bool { return done[c.Key] })
	m.Kept = slices.DeleteFunc(slices.Clone(m.Kept), func(k configdoc.Kept) bool { return done[k.Key] })
	return m
}

// sum is the sha256 of text, in hex: how a report names the file it wrote (report.Report.After) and the file its run began on (Run).
func sum(text []byte) string {
	b := sha256.Sum256(text)
	return hex.EncodeToString(b[:])
}

// planned is d's config.yaml as migrate finds it, the text before and plan's Moves of it; done is set when there is nothing to ask or write: no file, an empty one, or a file up to date. A file the plan refuses is refused (Moves.Refusal).
func planned(d settings.Door, plan func(*yaml.Node) (configdoc.Moves, error)) (filePlan, error) {
	var p filePlan
	if d.Path != nil {
		p.path = d.Path()
	}
	if p.path == "" {
		return p, settings.ErrNoConfigDir
	}
	before, err := os.ReadFile(p.path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return p, err
	}
	p.before = before
	if len(bytes.TrimSpace(before)) == 0 {
		p.done = true // no file, or an empty one, reads today's defaults
		return p, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(before, &doc); err != nil {
		return p, fmt.Errorf("%s: %w", filepath.Base(p.path), err)
	}
	if p.moves, err = plan(&doc); err != nil {
		return p, fmt.Errorf("%s: %w", filepath.Base(p.path), err)
	}
	if err := p.moves.Refusal(p.path); err != nil {
		return p, err // before UpToDate: a build with no release cannot tell whether the file is up to date
	}
	p.done = p.moves.UpToDate()
	return p, nil
}

// migrateChoice is the Route.ChoiceFor of a POST of config migrate on d's file, for the app with product ID id: the next question migrate asks of it, from the same plan and the same questions (answer), as the page answers one question a POST and each run answers one more (M7).
// asks is false when there is none: no file, nothing to do, a file the plan refuses, an app with no product ID (noProductID), which the handler then refuses, or only moves that ask nothing (M5).
func migrateChoice(d settings.Door, id string, secret func(string) bool, plan func(*yaml.Node) (configdoc.Moves, error)) func(*http.Request) (ask.Choice, bool) {
	return func(*http.Request) (ask.Choice, bool) {
		p, err := plannedFor(d, id, plan)
		if err != nil {
			return ask.Choice{}, false
		}
		return firstChoice(p, id, secret)
	}
}

// firstChoice is the first question migrating asks of p for the app with product ID id, and whether it asks one: the one migrateChoice gives and the POST handler checks the answer against, on the plan migrating then runs.
func firstChoice(p filePlan, id string, secret func(string) bool) (ask.Choice, bool) {
	if p.done || noProductID(id, p.path) != nil {
		return ask.Choice{}, false
	}
	var next ask.Choice
	asks := false
	answer(func(c ask.Choice) (string, error) {
		next, asks = c, true
		return "", errors.New("the first question is the one asked") // ends answer at it
	}, false, id, secret, p.moves)
	return next, asks
}

// answer asks m's questions through choose, one key at a time, yes set when each takes its suggested option, and gives the answers and the report of what migrate does with them: a person's answer, "for all" too, in Defaults or Moved; a --yes pick in ChangedForYou (M4); a removal in ChangedForYou, with what takes its place and in which major; each Kept key in SetByYou (M8).
// A question with no answer yet (*ask.Asked, M7) ends the asking: the answers so far are given with it, and the report holds only them, as only they are written.
func answer(choose func(ask.Choice) (string, error), yes bool, id string, secret func(string) bool, m configdoc.Moves) (configdoc.Answers, report.Report, error) {
	answers := configdoc.Answers{Keep: map[string]bool{}, OldKey: map[string]bool{}}
	r := report.Report{App: id, From: m.From, To: m.To}
	shown := func(hide bool, v any) string {
		if hide {
			return settings.Hidden
		}
		return configdoc.Text(v)
	}
	for _, k := range m.Kept {
		r.SetByYou = append(r.SetByYou, report.Kept{Key: k.Key, Value: shown(secret(k.Key), k.Value)})
	}
	var silent []report.Moved
	all := ""
	for _, c := range m.Defaults {
		old, now := shown(secret(c.Key), c.Old), shown(secret(c.Key), c.New)
		pick := all
		if pick == "" {
			id, err := choose(ask.Choice{
				Action:    ask.Action{Type: ask.Settings, What: fmt.Sprintf("%s: its default changed from %s to %s", c.Key, old, now)},
				Key:       c.Key,
				Options:   []ask.Option{{ID: keepOld, Label: "Keep old"}, {ID: takeNew, Label: "Take new"}, {ID: keepOldAll, Label: "Keep old for all"}, {ID: takeNewAll, Label: "Take new for all"}},
				Suggested: takeNew,
			})
			if err != nil {
				return answers, r, err
			}
			switch pick = id; id {
			case keepOldAll:
				pick, all = keepOld, keepOld
			case takeNewAll:
				pick, all = takeNew, takeNew
			}
		}
		answers.Keep[c.Key] = pick == keepOld
		if yes {
			r.ChangedForYou = append(r.ChangedForYou, report.Changed{Key: c.Key, From: old, To: now, Why: byYes})
		} else {
			r.Defaults = append(r.Defaults, report.Default{Key: c.Key, Old: old, New: now, Taken: pick == takeNew})
		}
	}
	for _, n := range m.Renames {
		hide := secret(n.Key) || secret(n.By) // as config check hides a rename's values
		value := shown(hide, n.Value)
		if !n.Conflict {
			silent = append(silent, report.Moved{From: n.Key, To: n.By, Value: value})
			continue
		}
		byValue := shown(hide, n.ByValue)
		id, err := choose(ask.Choice{
			Action:    ask.Action{Type: ask.Settings, What: fmt.Sprintf("%s is now %s, and the file sets both to other values", n.Key, n.By)},
			Key:       n.By,
			Options:   []ask.Option{{ID: oldKey, Label: fmt.Sprintf("Keep %s: %s", n.Key, value)}, {ID: newKey, Label: fmt.Sprintf("Keep %s: %s", n.By, byValue)}},
			Suggested: newKey,
		})
		if err != nil {
			return answers, r, err
		}
		answers.OldKey[n.Key] = id == oldKey
		switch {
		case yes:
			r.ChangedForYou = append(r.ChangedForYou, report.Changed{Key: n.By, From: value, To: byValue, Why: byYes + ", " + n.Key + " dropped"})
		case id == oldKey:
			r.Moved = append(r.Moved, report.Moved{From: n.Key, To: n.By, Value: value})
		default:
			r.Moved = append(r.Moved, report.Moved{From: n.Key, To: n.By, Value: byValue})
		}
	}
	r.Moved = append(r.Moved, silent...)
	slices.SortStableFunc(r.Moved, func(a, b report.Moved) int { return cmp.Compare(a.From, b.From) })
	for _, x := range m.Removals {
		r.ChangedForYou = append(r.ChangedForYou, report.Changed{Key: x.Key, From: shown(secret(x.Key), x.Value), To: "removed", Why: fmt.Sprintf("in %s, %s takes its place", x.In, x.By)})
	}
	return answers, r, nil
}
