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

// configV1 is the app with its config door at path, checked against mankit/config/v1, whose files name their contracts release.
func configV1(path string) *cobra.Command {
	root := &cobra.Command{Use: testApp.Command}
	cli.AddDoorTo(root, testApp, settings.Keys(testApp.ID), settings.Door{Path: func() string { return path }, Schema: configdoc.MankitSchema})
	return root
}

// A door whose schema does not take metadata.contracts says so in one line and writes nothing, so no answer is ever kept without a stamp (M9).
func TestMigrateOfSettingsNotOnConfigV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	text := "theme: nord\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, app(path), "config", "migrate", "--yes"); err != nil || out != path+": these settings are not on config/v1 yet, so there is nothing to migrate\n" {
		t.Fatalf("%q %v", out, err)
	}
	if got, _ := os.ReadFile(path); string(got) != text {
		t.Errorf("the file changed:\n%s", got)
	}
}

// The help of config migrate names the case above: not on config/v1 is nothing to migrate and exit 0, and a newer file or a non-release build is refused only on config/v1.
func TestMigrateHelpNamesTheNoSchemaCase(t *testing.T) {
	out, err := run(t, app(filepath.Join(t.TempDir(), "app", "config.yaml")), "config", "migrate", "--help")
	if err != nil {
		t.Fatal(err)
	}
	help := strings.Join(strings.Fields(out), " ") // as the help may wrap its lines
	for _, want := range []string{"not on config/v1", "nothing to migrate", "exit 0", "newer release", "build that is no release", "only once"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help does not say %q:\n%s", want, out)
		}
	}
}

// No file, and a file with nothing to ask, migrate to nothing: "settings up to date", and the file stays byte-for-byte the same, metadata.contracts too.
func TestMigrateWithNothingToDoWritesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if out, err := run(t, configV1(path), "config", "migrate"); err != nil || out != "settings up to date\n" {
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
	_, err := run(t, configV1(path), "config", "migrate", "--yes")
	if err == nil || !strings.Contains(err.Error(), "contracts 99.0.0") || !strings.Contains(err.Error(), "update the app first") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("%v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != text {
		t.Errorf("the file changed:\n%s", got)
	}
}
