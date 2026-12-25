package helpout

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/diagnose"
	"go.naywee.com/mankit/v5/settings"
)

// An app's root help names the variables its commands read: NW_ACTOR, then the NW_<APP>_<KEY> of each writable setting read through settings.Load (mankit's colours, and an app key marked Loaded), with what it does;
// a read-only key, and a key the app reads from the file itself, have none named, and a secret's is named, never its value.
func TestTheRootHelpListsTheEnvironment(t *testing.T) {
	const invented = "tok-invented-env-0001"
	t.Setenv("NW_SHOP_SYNC_TOKEN", invented)
	diagnose.Use(diagnose.App{ID: "shop", Keys: settings.Keys("nw-shop",
		settings.Key{Name: "listen.addr", Default: "127.0.0.1:7480", Help: "where the shop serves", Loaded: true},
		settings.Key{Name: "sync-token", Secret: true, Help: "the sync token", Loaded: true},
		settings.Key{Name: "shelves", Help: "read by the shop from config.yaml itself"})})
	t.Cleanup(func() { diagnose.Use(diagnose.App{}) })
	root := &cobra.Command{Use: "nw-shop", Run: func(*cobra.Command, []string) {}}
	root.AddCommand(&cobra.Command{Use: "open", Short: "Open the shop", Run: func(*cobra.Command, []string) {}})
	Apply(root, Info{What: "a sample shop"})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--help"})
	if _, err := Execute(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	i := strings.Index(help, "\nEnvironment:\n")
	if i < 0 {
		t.Fatalf("no Environment section:\n%s", help)
	}
	env := help[i:]
	if !strings.Contains(env, "otherwise the git user, otherwise the system user") {
		t.Errorf("NW_ACTOR is not said:\n%s", help)
	}
	// Each group of keys (settings.Group) under its heading line, General first with NW_ACTOR, every variable aligned across them.
	for _, block := range []string{
		"  General\n" +
			"    NW_ACTOR                           who runs a command",
		"    NW_SHOP_THEME                      the colours (--theme wins)\n" +
			"    NW_SHOP_BACKGROUND                 which variant of the theme\n" +
			"    NW_SHOP_SYNC_TOKEN                 the sync token\n" +
			"  Listen\n" +
			"    NW_SHOP_LISTEN_ADDR                where the shop serves\n" +
			"  Retention › Events\n" +
			"    NW_SHOP_RETENTION_EVENTS_DAYS      how many days the event history is kept, 1 to 3650\n" +
			"    NW_SHOP_RETENTION_EVENTS_SIZE_MB   how many megabytes all the servers' event history may take together, 10 to 100000\n" +
			"  Retention › Logs\n" +
			"    NW_SHOP_RETENTION_LOGS_DAYS        how many days the log files are kept, 1 to 3650\n" +
			"    NW_SHOP_RETENTION_LOGS_SIZE_MB     how many megabytes all the servers' log files may take together, 10 to 100000; under 20 keeps no rotated file\n",
	} {
		if !strings.Contains(env, block) {
			t.Errorf("%q is not in the help:\n%s", block, env)
		}
	}
	if strings.Contains(env, "NW_SHOP_COMMANDS") || strings.Contains(env, "NW_SHOP_SHELVES") || strings.Contains(help, invented) {
		t.Errorf("a read-only or not-loaded key's variable, or a secret's value, is in the help:\n%s", help)
	}
	if !strings.Contains(help, "--diagnose") {
		t.Errorf("--diagnose is not among the flags:\n%s", help)
	}
}

// A thing's help names no variables: they are the app's, shown once at its root.
func TestAThingsHelpHasNoEnvironment(t *testing.T) {
	root := things()
	out, _, err := run(root, "server", "--help")
	if err != nil || strings.Contains(out, "Environment:") {
		t.Fatalf("%v\n%s", err, out)
	}
}
