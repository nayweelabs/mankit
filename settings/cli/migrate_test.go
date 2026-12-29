package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/settings/cli"
)

// No file, and a file with nothing to ask, migrate to nothing: "settings up to date", and the file stays byte-for-byte the same, metadata.contracts too.
func TestMigrateWithNothingToDoWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if out, err := run(t, app(path), "config", "migrate"); err != nil || out != "settings up to date\n" {
		t.Fatalf("no file: %q %v", out, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no file was made: %v", err)
	}
	sample, err := contracts.FS.ReadFile("mankit/config/v1/samples/config.json")
	if err != nil {
		t.Fatal(err)
	}
	garden := testApp
	garden.ID = "garden"
	path = filepath.Join(t.TempDir(), garden.ID, "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, sample, 0o600); err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: "garden"}
	cli.AddDoorTo(root, garden, settings.Keys(garden.ID), settings.Door{Path: func() string { return path }, Schema: configdoc.MankitSchema})
	if out, err := run(t, root, "config", "migrate"); err != nil || out != "settings up to date\n" {
		t.Fatalf("the mankit sample: %q %v", out, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(sample) {
		t.Errorf("the sample changed: %v\n%s", err, got)
	}
}

// A file written by a newer release of the app is refused in one line, and nothing is written to it.
func TestMigrateRefusesANewerFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	text := "apiVersion: naywee/app/config/v1\nkind: Config\nmetadata:\n  id: app\n  contracts: 99.0.0\nspec:\n  theme: nord\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, app(path), "config", "migrate", "--yes")
	if err == nil || !strings.Contains(err.Error(), "contracts 99.0.0") || !strings.Contains(err.Error(), "update the app first") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("%v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != text {
		t.Errorf("the file changed:\n%s", got)
	}
}
