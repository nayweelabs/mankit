package prefs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/configdoc/configdoctest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	settingscli "go.naywee.com/mankit/v5/settings/cli"
	"go.naywee.com/mankit/v5/store"
)

// sandbox gives the test its own home and returns the app's config file.
func sandbox(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(h, ".local", "share"))
	return filepath.Join(h, ".config", "naywee", home.Folder("app"), "config.yaml")
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(path)
	return string(b)
}

// testApp is the app the commands answer as, on envelope/v2.
var testApp = serve.App{ID: "app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "elderlygate", Envelope: "v2"}}}

func TestTheAppsStyleWinsOverTheDefaultWhichIsYesNoDeleteIncluded(t *testing.T) {
	config := sandbox(t)
	writeFile(t, config, "theme: nord\nconfirm:\n  delete: never\n")
	rows, err := Rows(config, []ask.Type{ask.Delete, ask.Edit, ask.Create}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{{ask.Delete, ask.Never, ask.FromProduct, ask.YesNo, "", ""}, {ask.Edit, ask.YesNo, ask.FromDefault, ask.YesNo, "", ""}, {ask.Create, ask.YesNo, ask.FromDefault, ask.YesNo, "", ""}}
	for i, w := range want {
		if rows[i] != w {
			t.Errorf("row %d = %+v, want %+v", i, rows[i], w)
		}
	}
}

func TestATypeWithChangesToTheSystemSaysTheyAskForTheName(t *testing.T) {
	config := sandbox(t)
	system := []ask.Type{ask.Delete}
	for _, tt := range []struct{ file, note string }{
		{"", "a change to the system itself asks for the name"},
		{"confirm:\n  delete: never\n", "a change to the system itself still asks for the name"},
		{"confirm:\n  delete: yes-no\n", ""},
	} {
		writeFile(t, config, tt.file)
		rows, err := Rows(config, []ask.Type{ask.Delete, ask.Edit}, system)
		if err != nil || rows[0].Note != tt.note || rows[1].Note != "" {
			t.Errorf("%q: notes %q, %q (%v), want %q", tt.file, rows[0].Note, rows[1].Note, err, tt.note)
		}
	}
	root := &cobra.Command{Use: "app"}
	settingscli.AddTo(root, testApp, nil, func() string { return config })
	if err := AddTo(root, Options{App: testApp, Config: func() string { return config }, Types: []ask.Type{ask.Delete}, System: system,
		Asker: Asker{Config: func() string { return config }}}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, config, "confirm:\n  delete: never\n")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"confirm", "list"})
	if err := root.Execute(); err != nil || !strings.Contains(out.String(), "never — a change to the system itself still asks for the name") {
		t.Fatalf("confirm list (%v):\n%s", err, out.String())
	}
}

// command is a cobra command reading in, with --yes.
func command(in string) *cobra.Command {
	c := &cobra.Command{Use: "x"}
	ask.Flag(c)
	c.SetIn(strings.NewReader(in))
	c.SetErr(&bytes.Buffer{})
	return c
}

func TestRememberSavesNeverInTheAppsConfig(t *testing.T) {
	config := sandbox(t)
	var asked ask.Style
	k := Asker{Config: func() string { return config }, Change: func(_ *cobra.Command, _ ask.Action, s ask.Style) (ask.Answer, error) {
		asked = s
		return ask.Answer{Remember: true}, nil
	}}
	if err := k.Ask(command(""), ask.Action{Type: ask.Delete, What: "delete x", Name: "x"}); err != nil {
		t.Fatal(err)
	}
	if asked != ask.YesNo {
		t.Fatalf("asked in %q, want the default yes-no", asked)
	}
	if got := readFile(t, config); got != configdoctest.InFull(inForm(t, "confirm:\n  delete: never\n")) {
		t.Fatalf("app config:\n%s", got)
	}
}

// "Never ask again" with a change that fails keeps nothing, so the question stays on; with a change that works it is kept.
func TestAskDoneKeepsNeverAskAgainOnlyOnceTheChangeWorks(t *testing.T) {
	config := sandbox(t)
	var asked ask.Style
	k := Asker{Config: func() string { return config }, Change: func(_ *cobra.Command, _ ask.Action, s ask.Style) (ask.Answer, error) {
		asked = s
		return ask.Answer{Remember: true}, nil
	}}
	edit := ask.Action{Type: ask.Edit, What: "edit x"}
	done, err := k.AskDone(command(""), edit)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, config); got != "" {
		t.Fatalf("the answer was kept before the change ran:\n%s", got)
	}
	done(errors.New("x: read-only"))
	if got := readFile(t, config); got != "" {
		t.Fatalf("a failed change kept the answer:\n%s", got)
	}
	if done, err = k.AskDone(command(""), edit); err != nil {
		t.Fatal(err)
	}
	if asked != ask.YesNo {
		t.Fatalf("asked in %q after the failed change, want the question still on (yes-no)", asked)
	}
	done(nil)
	if got := readFile(t, config); got != configdoctest.InFull(inForm(t, "confirm:\n  edit: never\n")) {
		t.Fatalf("app config:\n%s", got)
	}
}

func TestAChangeToTheSystemAsksForTheNameUnlessTheAppSetsItsType(t *testing.T) {
	config := sandbox(t)
	var asked ask.Style
	k := Asker{Config: func() string { return config }, Change: func(_ *cobra.Command, _ ask.Action, s ask.Style) (ask.Answer, error) {
		asked = s
		return ask.Answer{}, nil
	}}
	uninstall := ask.Action{Type: ask.Delete, What: "uninstall x", Name: "x", System: true}
	if err := k.Ask(command(""), uninstall); err != nil || asked != ask.Name {
		t.Fatalf("asked in %q (%v), want the name", asked, err)
	}
	writeFile(t, config, "confirm:\n  delete: yes-no\n")
	if err := k.Ask(command(""), uninstall); err != nil || asked != ask.YesNo {
		t.Fatalf("asked in %q (%v), want the app's yes-no", asked, err)
	}
	writeFile(t, config, "confirm:\n  delete: never\n")
	if err := k.Ask(command(""), uninstall); err != nil || asked != ask.Name {
		t.Fatalf("asked in %q (%v), want the name: never does not silence a change to the system", asked, err)
	}
}

// oldConfig writes body to the app's config.yaml where it was kept before the org's folder: <system config dir>/app/config.yaml.
func oldConfig(t *testing.T, body string) string {
	t.Helper()
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "app", "config.yaml")
	writeFile(t, path, body)
	return path
}

// homeAsker reads the styles where home.Current says and copies the old config with store.Migrate after the yes.
func homeAsker(config string) Asker {
	return Asker{
		Config:  func() string { return config },
		Read:    func() string { p, _ := home.Current("app", "config.yaml"); return p },
		Migrate: func() error { return store.Migrate("app", "config.yaml") },
	}
}

func TestARefusedChangeCopiesNothingAndWritesNothing(t *testing.T) {
	config := sandbox(t)
	oldConfig(t, "confirm:\n  edit: never\n")
	k := homeAsker(config)
	if err := k.Ask(command(""), ask.Action{Type: ask.Edit, What: "edit x"}); !errors.Is(err, ask.ErrRefused) {
		t.Fatalf("no terminal: %v, want refused", err)
	}
	k.Change = func(*cobra.Command, ask.Action, ask.Style) (ask.Answer, error) {
		return ask.Answer{}, fmt.Errorf("%w: edit x", ask.ErrRefused)
	}
	if err := k.Ask(command("n\n"), ask.Action{Type: ask.Edit, What: "edit x"}); !errors.Is(err, ask.ErrRefused) {
		t.Fatalf("a no: %v, want refused", err)
	}
	if _, err := os.Stat(filepath.Dir(config)); !os.IsNotExist(err) {
		t.Fatalf("a refused change wrote into the app's folder: %v", err)
	}
	dir, _ := home.Dir()
	if _, err := os.Stat(filepath.Join(dir, ".migrated")); !os.IsNotExist(err) {
		t.Fatalf("a refused change left a mark: %v", err)
	}
}

func TestTheOldStyleHoldsUntilTheYesThenTheOldFileIsCopied(t *testing.T) {
	config := sandbox(t)
	oldConfig(t, "confirm:\n  edit: never\n")
	if out, err := cliWith(t, config, homeAsker(config), "confirm", "list"); err != nil || !strings.Contains(out, "never") {
		t.Fatalf("confirm list before the first change shows the old style (%v):\n%s", err, out)
	}
	var asked ask.Style
	k := homeAsker(config)
	k.Change = func(_ *cobra.Command, _ ask.Action, s ask.Style) (ask.Answer, error) {
		if _, err := os.Stat(config); !os.IsNotExist(err) {
			t.Errorf("copied before the yes: %v", err)
		}
		asked = s
		return ask.Answer{}, nil
	}
	if err := k.Ask(command(""), ask.Action{Type: ask.Edit, What: "edit x"}); err != nil || asked != ask.Never {
		t.Fatalf("asked in %q (%v), want the old never", asked, err)
	}
	if got := readFile(t, config); got != "confirm:\n  edit: never\n" {
		t.Fatalf("after the yes the old file is copied; app config:\n%s", got)
	}
}

func TestADryRunAsksNothingAndWritesNothing(t *testing.T) {
	config := sandbox(t)
	oldConfig(t, "confirm:\n  edit: name\n")
	k := homeAsker(config)
	k.Change = func(*cobra.Command, ask.Action, ask.Style) (ask.Answer, error) {
		t.Error("a dry run asked")
		return ask.Answer{Remember: true}, nil
	}
	c := command("")
	c.Flags().Bool("dry-run", true, "")
	if err := k.Ask(c, ask.Action{Type: ask.Edit, What: "edit x"}); err != nil {
		t.Fatal(err)
	}
	if out, err := cliWith(t, config, homeAsker(config), "config", "set", "confirm.delete", "never", "--yes", "--dry-run"); err != nil || !strings.Contains(out, "dry run") {
		t.Fatalf("config set --dry-run (%v):\n%s", err, out)
	}
	dir, _ := home.Dir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a dry run wrote into the org's config folder: %v", err)
	}
}

func TestWithoutATerminalAChangeIsRefusedUnlessYes(t *testing.T) {
	config := sandbox(t)
	writeFile(t, config, "confirm:\n  edit: never\n")
	k := Asker{Config: func() string { return config }}
	c := command("y\n")
	if err := k.Ask(c, ask.Action{Type: ask.Edit, What: "edit x"}); !errors.Is(err, ask.ErrRefused) {
		t.Fatalf("never still refuses without a terminal: %v", err)
	}
	c.Flags().Set("yes", "true")
	if err := k.Ask(c, ask.Action{Type: ask.Edit, What: "edit x"}); err != nil {
		t.Fatalf("--yes: %v", err)
	}
}

// cli is a root with mankit's settings verbs and AddTo, run with args and no terminal.
func cli(t *testing.T, config string, args ...string) (string, error) {
	t.Helper()
	return cliWith(t, config, Asker{Config: func() string { return config }}, args...)
}

// cliWith is cli with asker.
func cliWith(t *testing.T, config string, asker Asker, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "app"}
	root.PersistentFlags().Bool("dry-run", false, "change nothing")
	settingscli.AddTo(root, testApp, nil, func() string { return config })
	if err := AddTo(root, Options{App: testApp, Config: func() string { return config }, Types: []ask.Type{ask.Delete, ask.Edit},
		Asker: asker}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestSetConfigWritesTheAppsConfig(t *testing.T) {
	config := sandbox(t)
	if _, err := cli(t, config, "config", "set", "confirm.delete", "yes-no"); !errors.Is(err, ask.ErrRefused) {
		t.Fatalf("config set asks first: %v", err)
	}
	if out, err := cli(t, config, "config", "set", "confirm.delete", "name", "--yes"); err != nil || !strings.Contains(out, "confirm.delete") && strings.Contains(out, "name") {
		t.Fatalf("set: %v\n%s", err, out)
	}
	if got := readFile(t, config); got != configdoctest.InFull(inForm(t, "confirm:\n  delete: name\n")) {
		t.Fatalf("app config:\n%s", got)
	}
	if _, err := cli(t, config, "config", "set", "confirm.delete", UseDefault, "-y"); err != nil {
		t.Fatal(err)
	}
	var answer struct{ Data Confirm }
	out, _ := cli(t, config, "confirm", "list", "-o", "json")
	if err := contracts.Validate("mankit/v3/confirm-list.schema.json", []byte(out)); err != nil {
		t.Fatalf("not a ConfirmList: %v\n%s", err, out)
	}
	err := json.Unmarshal([]byte(out), &answer)
	rows := answer.Data.Rows
	if err != nil || answer.Data.File != config || len(rows) != 2 || rows[0] != (Row{ask.Delete, ask.YesNo, ask.FromDefault, ask.YesNo, "", ""}) || rows[1].Source != ask.FromDefault {
		t.Fatalf("default falls back to the default: %v\n%s", err, out)
	}
}

// config set keeps "never ask again" only once its write worked: a write that fails leaves the question on.
func TestSetConfigKeepsNeverAskAgainOnlyOnceTheWriteWorks(t *testing.T) {
	config := sandbox(t)
	asker := Asker{Config: func() string { return config }, Change: func(*cobra.Command, ask.Action, ask.Style) (ask.Answer, error) {
		return ask.Answer{Remember: true}, nil
	}}
	if _, err := cliWith(t, config, asker, "config", "set", "theme", "nord"); err == nil {
		t.Fatal("config set theme nord: a key this app does not have was written")
	}
	if got := readFile(t, config); strings.Contains(got, "confirm") {
		t.Fatalf("a failed write kept the answer:\n%s", got)
	}
	if out, err := cliWith(t, config, asker, "config", "set", "confirm.edit", "name"); err != nil {
		t.Fatalf("config set confirm.edit name: %v\n%s", err, out)
	}
	if got := readFile(t, config); !strings.Contains(got, "settings: never") {
		t.Fatalf("a write that worked did not keep the answer:\n%s", got)
	}
}

func TestSetConfigRefusesWhatItCannotUse(t *testing.T) {
	config := sandbox(t)
	for _, args := range [][]string{
		{"confirm.archive", "never"},    // a type this app does not use
		{"confirm.delete", "sometimes"}, // not a style
	} {
		if _, err := cli(t, config, append([]string{"config", "set", "--yes"}, args...)...); err == nil || errors.Is(err, ask.ErrRefused) {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func TestGetLocationsShowsTheAppsConfigAndItsData(t *testing.T) {
	config := sandbox(t)
	out, err := cli(t, config, "location", "list")
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(os.Getenv("XDG_DATA_HOME"), "naywee", home.Folder("app"))
	for _, want := range []string{config, data} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "global-config.yaml") {
		t.Errorf("a shared config is shown:\n%s", out)
	}
}

// inForm is bare, a config's keys, as the file the door or a first write makes of it for the app "app": in the Resource form, its keys under spec.
func inForm(t *testing.T, bare string) string {
	t.Helper()
	b, err := configdoc.Wrap([]byte(bare), "app")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// "Never ask again" goes through the app's config door: where its schema refuses the file it would write, nothing is kept, the question stays on, and a warning says so.
func TestRememberIsCheckedByTheConfigDoor(t *testing.T) {
	config := sandbox(t)
	const bad = "theme: Nord Bad\n"
	writeFile(t, config, bad)
	k := Asker{Config: func() string { return config }, Door: settings.Door{Schema: "mankit/v3/app-config.schema.json"},
		Change: func(*cobra.Command, ask.Action, ask.Style) (ask.Answer, error) {
			return ask.Answer{Remember: true}, nil
		}}
	c := command("")
	var warned bytes.Buffer
	c.SetErr(&warned)
	if err := k.Ask(c, ask.Action{Type: ask.Delete, What: "delete x", Name: "x"}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, config); got != bad {
		t.Fatalf("app config:\n%s", got)
	}
	if !strings.Contains(warned.String(), "delete will still ask") {
		t.Fatalf("no warning: %q", warned.String())
	}
}

// Remember keeps never for a type through the asker's door: the door's Check sees the whole file it writes, and the file holds confirm.<type>: never.
func TestAskerRememberWritesThroughTheDoor(t *testing.T) {
	config := sandbox(t)
	var checked string
	k := Asker{Config: func() string { return config }, Door: settings.Door{Check: func(_ string, text []byte) error {
		checked = string(text)
		return nil
	}}}
	if err := k.Remember(ask.Delete); err != nil {
		t.Fatal(err)
	}
	want := configdoctest.InFull(inForm(t, "confirm:\n  delete: never\n"))
	if got := readFile(t, config); got != want {
		t.Fatalf("app config:\n%s", got)
	}
	if checked != want {
		t.Fatalf("the door's Check saw:\n%s", checked)
	}
}

// Remember through the door leaves the same file as ask.Remember, which writes without it: both write the config in full (G-CODE-9).
func TestAskerRememberLeavesWhatAskRememberLeaves(t *testing.T) {
	config := sandbox(t)
	start := inForm(t, "confirm:\n  create: name\n")
	writeFile(t, config, start)
	k := Asker{Config: func() string { return config }}
	if err := k.Remember(ask.Delete); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, plain, start)
	if err := ask.Remember(plain, ask.Delete); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, config), readFile(t, plain); got != want {
		t.Fatalf("Asker.Remember left:\n%s\nask.Remember left:\n%s", got, want)
	}
	if got := readFile(t, plain); got != configdoctest.InFull(got) {
		t.Fatalf("ask.Remember did not write the config in full:\n%s", got)
	}
}

// Remember with no Config is refused with settings.ErrNoConfigDir, not a panic.
func TestAskerRememberWithNoConfig(t *testing.T) {
	if err := (Asker{}).Remember(ask.Delete); !errors.Is(err, settings.ErrNoConfigDir) {
		t.Fatalf("err = %v, want %v", err, settings.ErrNoConfigDir)
	}
}

// Remember on a config the door's schema refuses is refused, type refused, and nothing is written.
func TestAskerRememberIsRefusedWhereTheSchemaRefuses(t *testing.T) {
	config := sandbox(t)
	const bad = "theme: Nord Bad\n"
	writeFile(t, config, bad)
	k := Asker{Config: func() string { return config }, Door: settings.Door{Schema: "mankit/v3/app-config.schema.json"}}
	err := k.Remember(ask.Delete)
	if !problem.Is(err, problem.TypeRefused) {
		t.Fatalf("err = %v, want type refused", err)
	}
	if got := readFile(t, config); got != bad {
		t.Fatalf("app config:\n%s", got)
	}
}
