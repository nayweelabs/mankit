package configcheck_test

import (
	"os"
	"path/filepath"
	"testing"

	"go.naywee.com/mankit/v5/internal/configcheck"
	"go.naywee.com/mankit/v5/internal/configdoc"
)

// Check honours configdoc.Register: a file on a registered test schema is checked against that schema, each failure at its line and place as a contracts schema gives it.
func TestCheckReadsARegisteredTestSchema(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "configdoc", "testdata", "acme-config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	const schema = "test/check/config/v1"
	if err := configdoc.Register(schema, text); err != nil {
		t.Fatal(err)
	}
	file := func(size string) string {
		return "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  size: " + size + "\n"
	}
	got, err := configcheck.Check(schema, file("small"), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("a valid file: %+v, %v", got, err)
	}
	got, err = configcheck.Check(schema, file("huge"), nil)
	if err != nil || len(got) != 1 || got[0].Line != 6 || got[0].Path != "/spec/size" || got[0].Detail == "" {
		t.Fatalf("an invalid file: %+v, %v", got, err)
	}
}
