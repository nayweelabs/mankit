// Package routetest checks in a package's tests that each serve.Route.Command names a command its cobra tree has, so renaming a command cannot silently change the CLI-only variable built from it (ADR-S04).
package routetest

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tugbayatilla/mankit/v4/serve"
)

// Commands fails t for each route whose Command is not exactly a command under root, word for word, and for routes that name no command at all.
func Commands(t *testing.T, root *cobra.Command, routes []serve.Route) {
	t.Helper()
	named := 0
	for _, rt := range routes {
		if rt.Command == "" {
			continue
		}
		named++
		words := strings.Fields(rt.Command)
		c, rest, err := root.Find(words)
		if err != nil || len(rest) != 0 || c.CommandPath() != root.Name()+" "+rt.Command {
			t.Errorf("route %q names the command %q, which %s does not have (found %q, left %v, err %v)", rt.Pattern, rt.Command, root.Name(), c.CommandPath(), rest, err)
		}
	}
	if named == 0 {
		t.Errorf("no route names a command")
	}
}
