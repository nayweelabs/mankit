package cli

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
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

// byYes is why a value --yes chose is in the report's "Changed for you, check" (D905, M4).
const byYes = "--yes took the suggested option"

// migrateConfig is `config migrate`, through d: it moves config.yaml to this build's contracts release, as configdoc.Plan plans it for d's Schema, asking about each changed default (ask.Choose), and keeps a report (settings/report), each secret's value, as keys and d.Keys mark it or by its name, shown settings.Hidden as config check shows it (secrets); short is unused, as it prints only words.
func migrateConfig(a serve.App, keys []settings.Key, d settings.Door, _ string) *cobra.Command {
	c := &cobra.Command{
		Use:   "migrate",
		Short: "Move config.yaml to this release: ask about each changed default, move renamed keys and drop removed ones",
		Args:  cobra.NoArgs,
	}
	ask.ChooseFlags(c)
	c.RunE = func(cmd *cobra.Command, _ []string) error {
		path := d.Path()
		if path == "" {
			return settings.ErrNoConfigDir
		}
		takes, err := configdoc.TakesContracts(d.Schema)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if !takes {
			// M9: without a stamp, the next read would not know the answers were given, so nothing is written.
			fmt.Fprintf(cmd.OutOrStdout(), "%s: these settings are not on config/v1 yet, so there is nothing to migrate\n", path)
			return nil
		}
		return migrate(cmd, a, d, secrets(keys, d.Keys), true, func(doc *yaml.Node) (configdoc.Moves, error) { return configdoc.Plan(d.Schema, a.ID, doc) })
	}
	return c
}

// migrate is config migrate of d's file with plan, each value secret names shown settings.Hidden, configdoc.Plan for the file's schema, stamping metadata.contracts when stamp is set: "settings up to date" when there is no file or nothing to do, refused as the plan's Refusal says, else each question asked, the file written once through d (d.Edit, so every writer rule holds), and the report kept with the text before.
// The questions are the asking (M5): silent renames and removals write without one, and the report lists them.
// With no terminal, a run writes the answers it was given and then refuses with the next question (M7), so each run answers one more; a run given no answer writes nothing.
func migrate(cmd *cobra.Command, a serve.App, d settings.Door, secret func(string) bool, stamp bool, plan func(*yaml.Node) (configdoc.Moves, error)) error {
	path := d.Path()
	if path == "" {
		return settings.ErrNoConfigDir
	}
	out := cmd.OutOrStdout()
	before, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if len(bytes.TrimSpace(before)) == 0 {
		fmt.Fprintln(out, UpToDate) // no file, or an empty one, reads today's defaults
		return nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(before, &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	m, err := plan(&doc)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if err := m.Refusal(path); err != nil {
		return err // before UpToDate: a build with no release cannot tell whether the file is up to date
	}
	if m.UpToDate() {
		fmt.Fprintln(out, UpToDate)
		return nil
	}
	answers, r, next := answer(cmd, a, secret, m)
	var asked *ask.Asked
	if next != nil && (!errors.As(next, &asked) || len(answers.Keep)+len(answers.OldKey) == 0) {
		return next
	}
	text, err := configdoc.Migrated(path, before, m, answers, stamp)
	if err != nil {
		return err
	}
	err = d.Edit(func(old []byte, there bool) ([]byte, error) {
		if !there || !bytes.Equal(old, before) {
			return nil, problem.FailAt(problem.TypeRefused, store.ReasonChanged, filepath.Base(path), fmt.Sprintf("%s changed while migrate asked, so nothing was written; run config migrate again", path))
		}
		return text, nil
	})
	if err != nil {
		return err
	}
	folder, err := report.Write(cmd.Context(), store.App{ID: a.ID, Command: a.Command, Version: a.Version}, r, before)
	if err != nil {
		return errors.Join(fmt.Errorf("%s was migrated, but its report was not kept: %w", path, err), next) // next, a partial run's question, is kept
	}
	fmt.Fprint(out, r.Text())
	if folder != "" {
		fmt.Fprintf(out, "\nreport: %s\n", folder)
	}
	return next
}

// answer asks m's questions, one key at a time, and gives the answers and the report of what migrate does with them: a person's answer, "for all" too, in Defaults or Moved; a --yes pick in ChangedForYou (M4); a removal in ChangedForYou, with what takes its place and in which major; each Kept key in SetByYou (M8).
// A question with no answer yet (*ask.Asked, M7) ends the asking: the answers so far are given with it, and the report holds only them, as only they are written.
func answer(cmd *cobra.Command, a serve.App, secret func(string) bool, m configdoc.Moves) (configdoc.Answers, report.Report, error) {
	yes := cmd.Flag("yes").Value.String() == "true" // as ask.Choose reads it, so a --yes the app has already counts
	answers := configdoc.Answers{Keep: map[string]bool{}, OldKey: map[string]bool{}}
	r := report.Report{App: a.ID, From: m.From, To: m.To}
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
			id, err := ask.Choose(cmd, ask.Choice{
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
		id, err := ask.Choose(cmd, ask.Choice{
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
