package usercmd_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/usercmd"
)

// The app cmdformtwo names config form v2, as hubman does in its init.
func init() { settings.ConfigForm("cmdformtwo", 2) }

// For an app on v2, an old commands.yaml moved in becomes a config.yaml in the app's own form, which the app then reads.
func TestMigrateWritesTheAppsOwnForm(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cmdformtwo")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := "commands:\n  - {id: a, label: A, run: echo}\n"
	if err := os.WriteFile(filepath.Join(dir, "commands.yaml"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "config.yaml")
	cmds, err := usercmd.Load(cfg, usercmd.Spec{})
	if err != nil || len(cmds) != 1 || cmds[0].ID != "a" {
		t.Fatalf("Load = %+v, %v", cmds, err)
	}
	if b, _ := os.ReadFile(cfg); !strings.HasPrefix(string(b), "apiVersion: naywee/cmdformtwo/config/v2\n") {
		t.Fatalf("config.yaml = %q", b)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "commands.yaml.migrated")); err != nil || string(b) != old {
		t.Fatalf("commands.yaml.migrated = %q, %v", b, err)
	}
}
