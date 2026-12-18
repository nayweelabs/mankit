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

// An app's root help names the variables its commands read, and only those that work: NW_ACTOR; a setting's own variable is not named while settings does not read it.
func TestTheRootHelpListsTheEnvironment(t *testing.T) {
	diagnose.Use(diagnose.App{ID: "shop", Keys: settings.Keys("nw-shop", settings.Key{Name: "listen.addr", Default: "127.0.0.1:7480", Help: "where the shop serves"})})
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
	if !strings.Contains(env, "NW_ACTOR   who runs a command") || !strings.Contains(env, "otherwise the git user, otherwise the system user") {
		t.Errorf("NW_ACTOR is not said:\n%s", help)
	}
	if strings.Contains(env, "NW_SHOP_") || strings.Contains(env, "NW_LICENSE_KEY") {
		t.Errorf("a variable that is not read yet is named:\n%s", help)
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
