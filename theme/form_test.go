package theme_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/theme"
)

// The app themeformtwo names config form v2, as hubman does in its init.
func init() { settings.ConfigForm("themeformtwo", 2) }

// The colours of an app on v2 are read only from its own form; another form is refused, naming the file, the form the app expects and the one it found.
func TestLoadConfigReadsOnlyTheAppsForm(t *testing.T) {
	for _, c := range []struct{ name, text, found string }{
		{"v2", "apiVersion: naywee/themeformtwo/config/v2\nkind: Config\nmetadata:\n  id: themeformtwo\nspec:\n  theme: nord\n", ""},
		{"v1", "apiVersion: naywee/themeformtwo/config/v1\nkind: Config\nmetadata:\n  id: themeformtwo\nspec:\n  theme: nord\n", "has apiVersion naywee/themeformtwo/config/v1"},
		{"bare", "theme: nord\n", "has no apiVersion line"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "themeformtwo")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := theme.LoadConfig(path)
			if c.found == "" {
				if err != nil || cfg.Theme != "nord" {
					t.Fatalf("LoadConfig = %+v, %v", cfg, err)
				}
				return
			}
			want := path + " " + c.found
			if !problem.Is(err, problem.TypeRefused) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "this app expects apiVersion naywee/themeformtwo/config/v2") {
				t.Fatalf("LoadConfig = %v", err)
			}
		})
	}
}
