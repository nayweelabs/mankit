package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/cli"
)

// configFile writes text as the app's config.yaml in a folder of its own and gives its path.
func configFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// appConfig is a config.yaml of the app at contracts, "" for none, with spec.
func appConfig(contracts, spec string) string {
	meta := "metadata:\n  id: app\n"
	if contracts != "" {
		meta += "  contracts: " + contracts + "\n"
	}
	return "apiVersion: naywee/app/config/v1\nkind: Config\n" + meta + "spec:\n" + spec
}

// A file mankit's schema has nothing to move in, and no file at all, which runs on today's defaults, are up to date: one line, exit 0.
func TestConfigCheckUpToDate(t *testing.T) {
	for name, path := range map[string]string{
		"set keys":              configFile(t, appConfig("2.44.0", "  theme: nord\n")),
		"no metadata.contracts": configFile(t, appConfig("", "  theme: nord\n")),
		"no file":               filepath.Join(t.TempDir(), "app", "config.yaml"),
	} {
		out, err := run(t, app(path), "config", "check")
		if err != nil || out != cli.UpToDate+"\n" {
			t.Errorf("%s: %q, %v", name, out, err)
		}
	}
}

// No settings file: nothing to migrate, and check makes none.
func TestConfigCheckNoFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	out, err := run(t, app(path), "config", "check", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Kind string
		Data cli.Check
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil || answer.Kind != cli.CheckKind || !answer.Data.UpToDate || answer.Data.File != path {
		t.Fatalf("%q, %v", out, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("check made the config folder: %v", err)
	}
}

// A file a newer app moved is refused, "update the app first", and nothing changes.
func TestConfigCheckRefusesANewerFile(t *testing.T) {
	path := configFile(t, appConfig("99.0.0", "  theme: nord\n"))
	before, _ := os.ReadFile(path)
	out, err := run(t, app(path), "config", "check")
	var p *problem.Problem
	if err == nil || !errors.As(err, &p) || p.Type != problem.TypeRefused || !strings.Contains(err.Error(), "your settings were moved by a newer app (contracts 99.0.0;") || !strings.Contains(err.Error(), "update the app first") {
		t.Fatalf("%q, %v", out, err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("the newer file changed: %q", after)
	}
}

// Each default that changed and the file never sets is one line, old → new, with the versions and the hint to migrate; a file with no metadata.contracts is said to be read as the oldest.
func TestConfigCheckListsAChangedDefault(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{{Key: "serve.port", Path: []string{"serve", "port"}, Old: json.Number("5173"), New: json.Number("5174")}}})
	path := configFile(t, appConfig("", "  theme: nord\n"))
	out, err := run(t, app(path), "config", "check")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Your settings: no metadata.contracts, read as the oldest → 2.44.0\n",
		"  serve.port  default changed 5173 → 5174 (you never set it): migrate asks to keep 5173 or take 5174\n",
		"\nRun `app config migrate` to move them.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "theme") {
		t.Errorf("a key set by you is listed:\n%s", out)
	}
}

// A data folder that cannot be used fails check with the reason, as what migrate would ask then is not known; check writes nothing.
func TestConfigCheckFailsWhenTheReportsCannotBeListed(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{{Key: "serve.port", Path: []string{"serve", "port"}, Old: json.Number("5173"), New: json.Number("5174")}}})
	text := appConfig("", "  theme: nord\n")
	path := configFile(t, text)
	blocked := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(blocked, []byte("not a folder\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", blocked) // a file where the data folder goes, so the reports cannot be listed
	out, err := run(t, app(path), "config", "check")
	if err == nil || !strings.Contains(err.Error(), "own folder") || !strings.Contains(err.Error(), "not a directory") || strings.Contains(out, "serve.port") {
		t.Fatalf("check: %q, %v", out, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != text {
		t.Fatalf("file changed: %q, %v", b, err)
	}
}

// A renamed key moves with its value kept; one whose new key is set to another value too is said to be a conflict migrate asks about.
func TestConfigCheckListsARename(t *testing.T) {
	for _, c := range []struct {
		name string
		move configdoc.Rename
		want string
	}{
		{"moved", configdoc.Rename{Key: "serve.open", By: "serve.browser", Value: true}, "  serve.open  renamed → serve.browser: migrate moves it, value kept (true)\n"},
		{"conflict", configdoc.Rename{Key: "serve.open", By: "serve.browser", Value: true, ByValue: "firefox", Conflict: true}, "  serve.open  renamed → serve.browser, which you set too: true here, firefox there; migrate asks which one to keep\n"},
	} {
		cli.PlanAs(t, configdoc.Moves{From: "2.43.1", To: "2.44.0", Renames: []configdoc.Rename{c.move}})
		out, err := run(t, app(configFile(t, appConfig("2.43.1", "  theme: nord\n"))), "config", "check")
		if err != nil || !strings.Contains(out, "Your settings: contracts 2.43.1 → 2.44.0\n") || !strings.Contains(out, c.want) {
			t.Errorf("%s: %v\n%s", c.name, err, out)
		}
	}
}

// A key the next major drops is listed with what takes its place.
func TestConfigCheckListsARemoval(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{From: "2.44.0", To: "2.44.0", Removals: []configdoc.Removed{{Key: "queue.depth", By: "queue.wait", In: "config/v2", Value: 4}}})
	out, err := run(t, app(configFile(t, appConfig("2.44.0", "  theme: nord\n"))), "config", "check")
	if want := "  queue.depth  removed in config/v2, queue.wait takes its place: migrate drops it (4)\n"; err != nil || !strings.Contains(out, want) {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A build that is no release still lists the plan, and says it cannot migrate instead of the hint; for an unstamped file too, whose only move is the stamp.
func TestConfigCheckOnABuildThatIsNoRelease(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{From: "2.43.1", Renames: []configdoc.Rename{{Key: "serve.open", By: "serve.browser", Value: true}}})
	out, err := run(t, app(configFile(t, appConfig("2.43.1", "  theme: nord\n"))), "config", "check")
	if err != nil || !strings.Contains(out, "→ this build, which is not a release\n") || !strings.Contains(out, "This build cannot migrate: it is not a release.") || strings.Contains(out, "to move them") {
		t.Fatalf("%v\n%s", err, out)
	}
	cli.PlanAs(t, configdoc.Moves{Unstamped: true})
	out, err = run(t, app(configFile(t, appConfig("", "  theme: nord\n"))), "config", "check")
	if err != nil || !strings.Contains(out, "Your settings: no metadata.contracts, read as the oldest → this build, which is not a release\n") || !strings.Contains(out, "This build cannot migrate: it is not a release.") || strings.Contains(out, "to move them") || strings.Contains(out, "stamps") {
		t.Fatalf("unstamped: %v\n%s", err, out)
	}
}

// -o json is one CheckKind answer with the same facts, every list present.
func TestConfigCheckJSON(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{{Key: "serve.port", Old: json.Number("5173"), New: json.Number("5174")}}, Renames: []configdoc.Rename{{Key: "serve.open", By: "serve.browser", Value: true, ByValue: "firefox", Conflict: true}}})
	path := configFile(t, appConfig("", "  theme: nord\n"))
	out, err := run(t, app(path), "config", "check", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Kind string
		Data map[string]any
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil || answer.Kind != cli.CheckKind {
		t.Fatalf("%q, %v", out, err)
	}
	want := map[string]any{
		"file": path, "upToDate": false, "from": "", "to": "2.44.0",
		"defaults": []any{map[string]any{"key": "serve.port", "old": "5173", "new": "5174"}},
		"asked":    []any{},
		"renames":  []any{map[string]any{"key": "serve.open", "by": "serve.browser", "value": "true", "byValue": "firefox", "conflict": true}},
		"removals": []any{},
	}
	got, _ := json.Marshal(answer.Data)
	if exp, _ := json.Marshal(want); string(got) != string(exp) {
		t.Fatalf("data\n%s\nwant\n%s", got, exp)
	}
}

// A secret's value, a Secret key of the app's or one named like a secret, shows as settings.Hidden in the table and in -o json alike.
func TestConfigCheckHidesASecret(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{From: "2.43.1", To: "2.44.0",
		Defaults: []configdoc.Changed{{Key: "confirm.token", Old: "old-default-x1", New: "new-default-x2"}},
		Renames:  []configdoc.Rename{{Key: "hook.password", By: "hook.secret", Value: "hunter-x3"}},
		Removals: []configdoc.Removed{{Key: "api.token", By: "api.key", In: "config/v2", Value: "tok-x4"}},
	})
	path := configFile(t, appConfig("2.43.1", "  theme: nord\n"))
	for _, args := range [][]string{{"config", "check"}, {"config", "check", "-o", "json"}} {
		out, err := run(t, app(path), args...)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"x1", "x2", "x3", "x4"} {
			if strings.Contains(out, secret) {
				t.Errorf("%v shows a secret %s:\n%s", args, secret, out)
			}
		}
		hidden, _ := json.Marshal(settings.Hidden) // as -o json escapes it
		if strings.Count(out, settings.Hidden)+strings.Count(out, strings.Trim(string(hidden), `"`)) < 4 {
			t.Errorf("%v: fewer than 4 %s:\n%s", args, settings.Hidden, out)
		}
	}
}

// check writes nothing: the file's bytes and its time stay as they were, whatever it lists.
func TestConfigCheckWritesNothing(t *testing.T) {
	text := appConfig("", "  theme: nord\n")
	path := configFile(t, text)
	then := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatal(err)
	}
	cli.PlanAs(t, configdoc.Moves{To: "2.44.0", Defaults: []configdoc.Changed{{Key: "serve.port", Old: json.Number("5173"), New: json.Number("5174")}}})
	for _, args := range [][]string{{"config", "check"}, {"config", "check", "-o", "json"}} {
		if _, err := run(t, app(path), args...); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != text {
		t.Fatalf("file changed: %q, %v", b, err)
	}
	if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(then) {
		t.Fatalf("file time changed: %v, %v", info.ModTime(), err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("check left %d files in the config folder", len(entries))
	}
}

// The door's Schema reaches the real plan: on the invented acme schema (configdoc's testdata), whose serve.open x-nw-replaced moves to serve.browser, a file that sets it lists the rename.
func TestConfigCheckReadsTheDoorsSchema(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "internal", "configdoc", "testdata", "acme-config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	const schema = "test/acme/config/v1"
	if err := configdoc.Register(schema, text); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	file := "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\n  contracts: 2.44.0\nspec:\n  size: small\n  serve:\n    open: true\n"
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: "acme"}
	acme := serve.App{ID: "acme", Version: "1.0.0", Contracts: testApp.Contracts}
	cli.AddDoorTo(root, acme, settings.Keys("acme"), settings.Door{Path: func() string { return path }, Schema: schema})
	// The target is the real plan's, this build's contracts release, so a new pin does not break the test.
	doc, err := settings.Doc(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := configdoc.Plan(schema, "acme", doc)
	if err != nil {
		t.Fatal(err)
	}
	to := m.To
	if to == "" {
		to = "this build, which is not a release"
	}
	out, err := run(t, root, "config", "check")
	if want := "  serve.open  renamed → serve.browser: migrate moves it, value kept (true)\n"; err != nil || !strings.Contains(out, "Your settings: contracts 2.44.0 → "+to+"\n") || !strings.Contains(out, want) {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A key a new major's step would change is listed as set by you, migrate asking, its values hidden when it is a secret.
func TestConfigCheckListsAnAskedKey(t *testing.T) {
	cli.PlanAs(t, configdoc.Moves{From: "2.44.0", To: "3.0.0", Asked: []configdoc.Ask{
		{Path: []string{"serve", "view"}, Value: "grid", Suggested: "board"},
		{Path: []string{"hook", "token"}, Value: "tok-x5", Suggested: "tok-x6"},
	}})
	path := configFile(t, appConfig("2.44.0", "  theme: nord\n"))
	out, err := run(t, app(path), "config", "check")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  serve.view  set by you to grid, a new major changes it to board: migrate asks\n",
		"  hook.token  set by you to " + settings.Hidden + ", a new major changes it to " + settings.Hidden + ": migrate asks\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "x5") || strings.Contains(out, "x6") {
		t.Errorf("a secret shows:\n%s", out)
	}
}

// config check -o json meets the ConfigCheck schema of the mankit its contract is on: mankit/v5 on envelope/v3, mankit/v7 on envelope/v4.
// One answer has something in every list, a rename with byValue and one without, a secret shown as settings.Hidden; an up-to-date file has every list empty.
func TestConfigCheckMeetsItsSchema(t *testing.T) {
	for _, on := range []struct{ mankit, envelope string }{{"v5", "v3"}, {"v7", "v4"}} {
		t.Run(on.mankit, func(t *testing.T) {
			schema := "mankit/" + on.mankit + "/config-check.schema.json"
			acme := serve.App{ID: "app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: on.envelope, Mankit: on.mankit}}}
			check := func(path string) (string, cli.Check) {
				t.Helper()
				root := &cobra.Command{Use: "app"}
				cli.AddTo(root, acme, settings.Keys("app"), func() string { return path })
				out, err := run(t, root, "config", "check", "-o", "json")
				if err != nil {
					t.Fatalf("%s: %v\n%s", schema, err, out)
				}
				if err := contracts.Validate(schema, []byte(out)); err != nil {
					t.Fatalf("not a %s ConfigCheck: %v\n%s", schema, err, out)
				}
				var answer struct {
					Kind string
					Data cli.Check
				}
				if err := json.Unmarshal([]byte(out), &answer); err != nil || answer.Kind != cli.CheckKind {
					t.Fatalf("%s: %q, %v", schema, out, err)
				}
				return out, answer.Data
			}

			var path string

			// The real plan of a file at a release with nothing to move: up to date, every list empty.
			path = configFile(t, appConfig("2.44.0", "  theme: nord\n"))
			if _, c := check(path); !c.UpToDate || c.File != path || c.From != "2.44.0" || len(c.Defaults)+len(c.Asked)+len(c.Renames)+len(c.Removals) != 0 {
				t.Errorf("%s: up-to-date data %+v", schema, c)
			}

			// A plan with something in every list (PlanAs, until this subtest ends).
			cli.PlanAs(t, configdoc.Moves{From: "2.43.1", To: "2.45.0",
				Defaults: []configdoc.Changed{{Key: "serve.port", Old: json.Number("5173"), New: json.Number("5174")}},
				Asked:    []configdoc.Ask{{Path: []string{"serve", "view"}, Value: "grid", Suggested: "board"}},
				Renames: []configdoc.Rename{
					{Key: "serve.open", By: "serve.browser", Value: true},
					{Key: "hook.password", By: "hook.secret", Value: "pw-invented-x7", ByValue: "pw-invented-x8", Conflict: true},
				},
				Removals: []configdoc.Removed{{Key: "queue.depth", By: "queue.wait", In: "config/v2", Value: 4}},
			})
			path = configFile(t, appConfig("2.43.1", "  theme: nord\n"))
			out, c := check(path)
			if strings.Contains(out, "x7") || strings.Contains(out, "x8") {
				t.Errorf("%s: a secret shows:\n%s", schema, out)
			}
			if c.File != path || c.UpToDate || c.From != "2.43.1" || c.To != "2.45.0" ||
				c.Defaults[0] != (cli.CheckDefault{Key: "serve.port", Old: "5173", New: "5174"}) ||
				c.Asked[0] != (cli.CheckAsked{Key: "serve.view", Value: "grid", Suggested: "board"}) ||
				c.Renames[0] != (cli.CheckRename{Key: "serve.open", By: "serve.browser", Value: "true"}) ||
				c.Renames[1] != (cli.CheckRename{Key: "hook.password", By: "hook.secret", Value: settings.Hidden, ByValue: settings.Hidden, Conflict: true}) ||
				c.Removals[0] != (cli.CheckRemoval{Key: "queue.depth", By: "queue.wait", In: "config/v2", Value: "4"}) {
				t.Errorf("%s: data %+v", schema, c)
			}
			if strings.Count(out, `"byValue"`) != 1 {
				t.Errorf("%s: byValue not left out of the rename the file does not set twice:\n%s", schema, out)
			}

		})
	}
}
