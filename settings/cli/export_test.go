package cli

import (
	"testing"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/configdoc"
)

// PlanAs makes `config check` print m, whatever the file holds, for the test: configdoc.Plan's own tests cover the facts, these how check prints them.
func PlanAs(t *testing.T, m configdoc.Moves) {
	t.Helper()
	was := plan
	t.Cleanup(func() { plan = was })
	plan = func(string, string, *yaml.Node) (configdoc.Moves, error) { return m, nil }
}
