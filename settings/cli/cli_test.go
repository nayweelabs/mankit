package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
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
	if lines[0] != "file: "+path || !strings.HasPrefix(lines[1], "KEY") || !strings.Contains(lines[2], "nord") || !strings.Contains(lines[2], "set") || !strings.Contains(lines[3], "default") {
		t.Fatalf("table:\n%s", out)
	}
	if strings.Index(lines[1], "VALUE") != strings.Index(lines[2], "nord") {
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
	if err := yaml.Unmarshal([]byte(out), &answer); err != nil || len(rows()) != 3 || rows()[1].Key != "background" || rows()[1].Set {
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
	if n := len(config.Commands()); n != 2 {
		t.Fatalf("config has %d commands, want the app's list and mankit's set", n)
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
