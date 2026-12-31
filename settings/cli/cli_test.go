package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/cli"
)

func run(t *testing.T, root *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

// testApp is the app the commands answer as, on envelope/v2.
var testApp = serve.App{ID: "app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "elderlygate", Envelope: "v2"}}}

func app(path string) *cobra.Command {
	root := &cobra.Command{Use: "app"}
	root.AddCommand(&cobra.Command{Use: "get", Short: "the app's own get"})
	cli.AddTo(root, testApp, settings.Keys("app"), func() string { return path })
	return root
}

func TestSetThenGetConfigInEveryFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if out, err := run(t, app(path), "config", "set", "theme", "nord"); err != nil || !strings.Contains(out, "nord") {
		t.Fatalf("set: %q %v", out, err)
	}

	out, err := run(t, app(path), "config", "list")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	// A heading line over each group of keys (settings.Group), each key under it indented, and the columns aligned across the groups.
	if lines[0] != "file: "+path || !strings.HasPrefix(lines[1], "KEY") || lines[2] != "General" || !strings.HasPrefix(lines[3], "  theme ") || !strings.Contains(lines[3], "nord") || !strings.Contains(lines[3], "file") || !strings.Contains(lines[4], "default") {
		t.Fatalf("table:\n%s", out)
	}
	events := slices.Index(lines, "Retention › Events")
	if events < 0 || !strings.HasPrefix(lines[events+1], "  retention.events.days ") || !strings.HasPrefix(lines[events+2], "  retention.events.size-mb ") || lines[events+3] != "Retention › Logs" {
		t.Fatalf("retention keys not under their groups:\n%s", out)
	}
	if strings.Index(lines[1], "VALUE") != strings.Index(lines[3], "nord") || strings.Index(lines[1], "VALUE") != strings.Index(lines[events+1], "30") {
		t.Fatalf("columns not aligned:\n%s", out)
	}

	var answer struct {
		Kind string
		Data cli.List
	}
	out, _ = run(t, app(path), "config", "list", "-o", "json")
	if err := contracts.Validate("mankit/v3/config-list.schema.json", []byte(out)); err != nil {
		t.Fatalf("not a ConfigList: %v\n%s", err, out)
	}
	rows := func() []settings.Row { return answer.Data.Rows }
	if err := json.Unmarshal([]byte(out), &answer); err != nil || answer.Kind != cli.ListKind || answer.Data.File != path || rows()[0].Key != "theme" || rows()[0].Value != "nord" || !rows()[0].Set || len(rows()[0].Values) == 0 {
		t.Fatalf("json: %q %v", out, err)
	}
	answer.Data = cli.List{}
	out, _ = run(t, app(path), "config", "list", "-o", "yaml")
	if err := yaml.Unmarshal([]byte(out), &answer); err != nil || len(rows()) != len(settings.Keys("app")) || rows()[1].Key != "background" || rows()[1].Set {
		t.Fatalf("yaml: %q %v", out, err)
	}
	if _, err := run(t, app(path), "config", "list", "-o", "xml"); err == nil {
		t.Fatal("unknown output accepted")
	}
}

func TestSetConfigRefusesABadValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, err := run(t, app(path), "config", "set", "background", "dim"); err == nil || !strings.Contains(err.Error(), "auto, dark, light") {
		t.Fatal(err)
	}
}

func TestAddToEWithAnExistingConfigCommandFails(t *testing.T) {
	root := &cobra.Command{Use: "app"}
	config := &cobra.Command{Use: "config"}
	config.AddCommand(&cobra.Command{Use: "list"})
	root.AddCommand(config)
	if err := cli.AddToE(root, testApp, settings.Keys("app"), func() string { return "" }); err == nil {
		t.Fatal("a second config list was added")
	}
	cli.AddTo(root, testApp, settings.Keys("app"), func() string { return "" })
	if n := len(config.Commands()); n != 4 {
		t.Fatalf("config has %d commands, want the app's list and mankit's set, check and migrate", n)
	}
}

func TestAddToLeavesOutATakenShorthand(t *testing.T) {
	root := &cobra.Command{Use: "app"}
	root.PersistentFlags().StringP("org", "o", "", "")
	if err := cli.AddToE(root, testApp, settings.Keys("app"), func() string { return "" }); err == nil {
		t.Fatal("-o clash not reported")
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	cli.AddTo(root, testApp, settings.Keys("app"), func() string { return path })
	out, err := run(t, root, "config", "list", "--output", "json")
	if err != nil || !strings.Contains(out, `"kind": "ConfigList"`) {
		t.Fatalf("%q %v", out, err)
	}
}

func TestSetConfigConfirmTypeWritesTheStyle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	out, err := run(t, app(path), "config", "set", "confirm.delete", "never")
	if err != nil || !strings.Contains(out, "confirm.delete") || !strings.Contains(out, "never") {
		t.Fatalf("set: %q %v", out, err)
	}
	if got, err := ask.Load(path); err != nil || got[ask.Delete] != ask.Never {
		t.Fatalf("Load = %v, %v; want delete: never", got, err)
	}
	if _, err := run(t, app(path), "config", "set", "confirm.delete", "always"); err == nil || !strings.Contains(err.Error(), "name, yes-no, never") {
		t.Fatalf("a bad style: %v", err)
	}
	if _, err := run(t, app(path), "config", "set", "confirm.drop", "never"); err == nil || !strings.Contains(err.Error(), "confirm.<type>") {
		t.Fatalf("a bad type: %v", err)
	}
	if _, err := run(t, app(path), "config", "set", "confirm.delete", ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := ask.Load(path); len(got) != 0 {
		t.Fatalf("Load = %v after \"\", want nothing set", got)
	}
}

// config list says a value came from NW_<APP>_<KEY>, beating the file, and a flag beats both; on a contract on mankit/v5 the answer names each row's source, and a secret's value never shows.
func TestConfigListShowsTheEnvironment(t *testing.T) {
	const invented = "tok-invented-env-0001"
	path := filepath.Join(t.TempDir(), "acme-app", "config.yaml")
	acme := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	const namedLikeASecret = "key-invented-file-0003"
	keys := settings.Keys("acme-app", settings.Key{Name: "sync-token", Secret: true, Help: "the sync token"}, settings.Key{Name: "api-key", Help: "a key named like a secret, not marked one"})
	root := func() *cobra.Command {
		root := &cobra.Command{Use: "nw-acme-app"}
		root.PersistentFlags().String("background", "", "which variant of the theme")
		cli.AddTo(root, acme, keys, func() string { return path })
		return root
	}
	for k, v := range map[string]string{"theme": "nord", "api-key": namedLikeASecret} {
		if _, err := run(t, root(), "config", "set", k, v); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("NW_ACME_APP_THEME", "gruvbox")
	t.Setenv("NW_ACME_APP_BACKGROUND", "light")
	t.Setenv("NW_ACME_APP_SYNC_TOKEN", invented)

	out, err := run(t, root(), "config", "list", "--background", "dark")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out, "\n")
	if !strings.Contains(lines[3], "gruvbox") || !strings.Contains(lines[3], "environment") || !strings.Contains(lines[4], "dark") || !strings.Contains(lines[4], "flag") || strings.Contains(out, namedLikeASecret) || strings.Contains(out, invented) {
		t.Fatalf("table:\n%s", out)
	}

	out, _ = run(t, root(), "config", "list", "-o", "json")
	if err := contracts.Validate("mankit/v5/config-list.schema.json", []byte(out)); err != nil {
		t.Fatalf("not a mankit/v5 ConfigList: %v\n%s", err, out)
	}
	if strings.Contains(out, invented) || strings.Contains(out, namedLikeASecret) {
		t.Fatalf("a secret's value shows:\n%s", out)
	}
	var answer struct {
		Data struct {
			Rows []struct {
				Key, Source string
				Value       *string
				Redacted    bool
				Set         bool
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{"theme": {"gruvbox", "environment"}, "background": {"light", "environment"}, "commands": {"0 commands", "default"},
		"retention.events.days": {"30", "default"}, "retention.events.size-mb": {"200", "default"},
		"retention.logs.days": {"90", "default"}, "retention.logs.size-mb": {"500", "default"}}
	for _, r := range answer.Data.Rows {
		if r.Key == "sync-token" || r.Key == "api-key" {
			if !r.Redacted || r.Value != nil || r.Source != map[string]string{"sync-token": "environment", "api-key": "file"}[r.Key] {
				t.Errorf("%s = %+v, want redacted, as the diagnostics report leaves it", r.Key, r)
			}
			continue
		}
		if w := want[r.Key]; r.Redacted || r.Value == nil || *r.Value != w[0] || r.Source != w[1] {
			t.Errorf("%s = %+v, want %v", r.Key, r, w)
		}
	}
	if !answer.Data.Rows[0].Set {
		t.Errorf("theme: the file still sets it: %+v", answer.Data.Rows[0])
	}

	// A contract on a mankit set before v5 answers as it did: no source, a secret shown as <hidden>, and a key named like one too.
	older := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "elderlygate", Envelope: "v2"}}}
	r := &cobra.Command{Use: "nw-acme-app"}
	cli.AddTo(r, older, keys, func() string { return path })
	out, _ = run(t, r, "config", "list", "-o", "json")
	var released struct{ Data cli.List }
	if err := contracts.Validate("mankit/v3/config-list.schema.json", []byte(out)); err != nil || json.Unmarshal([]byte(out), &released) != nil || strings.Contains(out, invented) || strings.Contains(out, namedLikeASecret) {
		t.Fatalf("not the released ConfigList: %v\n%s", err, out)
	}
	if r := released.Data.Rows[3]; r.Key != "sync-token" || r.Value != settings.Hidden {
		t.Fatalf("the secret is not shown as %s: %+v", settings.Hidden, r)
	}
}

// On a contract on mankit/v6 config list -o json gives each row the group it sits under, as the table heads it (settings.Group), in the grouped order (settings.Grouped):
// a General key listed after a grouped one comes up with General, and the answer meets contracts mankit/v6 config-list, each row saying isDefault, false for a key the file sets; the same app on mankit/v5 answers as before, with no group and no isDefault.
func TestConfigListOnMankitV6NamesEachRowsGroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme-app", "config.yaml")
	keys := settings.Keys("acme-app", settings.Key{Name: "queue.wait", Help: "how long a change waits"}, settings.Key{Name: "sync-token", Secret: true, Help: "the sync token"})
	list := func(mankit string) string {
		t.Helper()
		acme := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: mankit}}}
		root := &cobra.Command{Use: "nw-acme-app"}
		cli.AddTo(root, acme, keys, func() string { return path })
		out, err := run(t, root, "config", "list", "-o", "json")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return out
	}

	out := list("v6")
	if err := contracts.Validate("mankit/v6/config-list.schema.json", []byte(out)); err != nil {
		t.Fatalf("not a mankit/v6 ConfigList: %v\n%s", err, out)
	}
	var answer struct {
		APIVersion string
		Source     struct{ Contract string }
		Data       struct {
			Rows []struct{ Key, Group string }
		}
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.APIVersion != "naywee/acme-app/app/v4" || answer.Source.Contract != "v4" {
		t.Errorf("apiVersion %s, contract %s, want the app's own", answer.APIVersion, answer.Source.Contract)
	}
	want := [][2]string{{"theme", "General"}, {"background", "General"}, {"commands", "General"}, {"sync-token", "General"}, {"queue.wait", "Queue"},
		{"retention.events.days", "Retention › Events"}, {"retention.events.size-mb", "Retention › Events"},
		{"retention.logs.days", "Retention › Logs"}, {"retention.logs.size-mb", "Retention › Logs"}}
	got := make([][2]string, len(answer.Data.Rows))
	for i, r := range answer.Data.Rows {
		got[i] = [2]string{r.Key, r.Group}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows %v, want %v", got, want)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("theme: nord\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = list("v6")
	var rows struct {
		Data struct {
			Rows []struct {
				Key       string
				IsDefault *bool
			}
		}
	}
	if err := contracts.Validate("mankit/v6/config-list.schema.json", []byte(out)); err != nil || json.Unmarshal([]byte(out), &rows) != nil {
		t.Fatalf("not a mankit/v6 ConfigList: %v\n%s", err, out)
	}
	for _, r := range rows.Data.Rows {
		if r.IsDefault == nil || *r.IsDefault != (r.Key != "theme") {
			t.Fatalf("%s isDefault %v, want given, false for theme the file sets and true for the rest:\n%s", r.Key, r.IsDefault, out)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	out = list("v5")
	if err := contracts.Validate("mankit/v5/config-list.schema.json", []byte(out)); err != nil || strings.Contains(out, `"group"`) || strings.Contains(out, `"isDefault"`) {
		t.Fatalf("not the mankit/v5 ConfigList, with no group and no isDefault: %v\n%s", err, out)
	}
}

// On a contract on mankit/v7, on envelope/v4, config list -o json keeps each row's group and meets contracts mankit/v7 config-list.
func TestConfigListOnMankitV7MeetsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme-app", "config.yaml")
	acme := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v4", Mankit: "v7"}}}
	root := &cobra.Command{Use: "nw-acme-app"}
	cli.AddTo(root, acme, settings.Keys("acme-app"), func() string { return path })
	out, err := run(t, root, "config", "list", "-o", "json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := contracts.Validate("mankit/v7/config-list.schema.json", []byte(out)); err != nil || !strings.Contains(out, `"group"`) {
		t.Fatalf("not a mankit/v7 ConfigList with groups: %v\n%s", err, out)
	}
}

// config set over the app's door is refused, type refused, where the door's check refuses the file it would write, and writes nothing.
func TestSetConfigOverADoorIsCheckedByIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	root := &cobra.Command{Use: "app"}
	refuse := func(string, []byte) error { return errors.New("line 1: the example app takes no dark background") }
	cli.AddDoorTo(root, testApp, settings.Keys("app"), settings.Door{Path: func() string { return path }, Check: refuse})
	if _, err := run(t, root, "config", "set", "background", "dark"); !problem.Is(err, problem.TypeRefused) {
		t.Fatalf("set = %v, want refused", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a file was written: %v", err)
	}
}

// The door's Keys are the one home of Secret: AddDoorTo given a Secret key the door does not hold Secret panics, naming it, as `config check` and `config migrate` would show its value;
// with the door holding it Secret, it adds the config commands.
func TestAddDoorToRefusesASecretTheDoorLacks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	keys := settings.Keys("app", settings.Key{Name: "sync-token", Secret: true})
	func() {
		defer func() {
			if r := recover(); r == nil || !strings.Contains(r.(string), "sync-token") {
				t.Errorf("AddDoorTo with the secret off the door: recover = %v, want a panic naming sync-token", r)
			}
		}()
		cli.AddDoorTo(&cobra.Command{Use: "app"}, testApp, keys, settings.Door{Path: func() string { return path }, Keys: settings.Keys("app")})
	}()
	root := &cobra.Command{Use: "app"}
	cli.AddDoorTo(root, testApp, keys, settings.Door{Path: func() string { return path }, Keys: keys})
	if c, _, err := root.Find([]string{"config", "check"}); err != nil || c.Name() != "check" {
		t.Errorf("config check = %v, %v, want it added", c, err)
	}
}
