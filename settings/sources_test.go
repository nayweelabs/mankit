package settings_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/settings"
)

// acmeKeys are the keys of acme-app, an invented app with a free-text key, a dotted one and a secret.
var acmeKeys = settings.Keys("acme-app",
	settings.Key{Name: "listen.addr", Default: "127.0.0.1:7480", Help: "where acme-app serves"},
	settings.Key{Name: "sync-token", Secret: true, Help: "the sync token"})

// acmeFile is acme-app's config.yaml holding text, in a folder named by its product id, as the app's own is.
func acmeFile(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "acme-app", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// rowOf is the row of key in rows.
func rowOf(t *testing.T, rows []settings.Row, key string) settings.Row {
	t.Helper()
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no row %s", key)
	return settings.Row{}
}

// G-STACK-19: the variable NW_<APP>_<KEY> wins over config.yaml, which wins over the default; the file still says it sets the key.
func TestTheVariableBeatsTheFile(t *testing.T) {
	path := acmeFile(t, "theme: nord\nbackground: dark\n")
	t.Setenv("NW_ACME_APP_THEME", "gruvbox")
	t.Setenv("NW_ACME_APP_LISTEN_ADDR", "127.0.0.1:9000")
	rows, err := settings.Load(path, acmeKeys)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]settings.Row{
		"theme":       {Value: "gruvbox", Source: settings.SourceEnvironment, Set: true},
		"listen.addr": {Value: "127.0.0.1:9000", Source: settings.SourceEnvironment},
		"background":  {Value: "dark", Source: settings.SourceFile, Set: true},
		"sync-token":  {Value: "", Source: settings.SourceDefault},
	} {
		if r := rowOf(t, rows, key); r.Value != want.Value || r.Source != want.Source || r.Set != want.Set {
			t.Errorf("%s = %+v, want %+v", key, r, want)
		}
	}
}

// An empty variable sets nothing, as an empty value in the file does not, and a read-only key has no variable.
func TestAnEmptyVariableAndAReadOnlyKeyAreLeftAlone(t *testing.T) {
	path := acmeFile(t, "theme: nord\n")
	t.Setenv("NW_ACME_APP_THEME", "")
	t.Setenv("NW_ACME_APP_COMMANDS", "9")
	rows, err := settings.Load(path, acmeKeys)
	if err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "theme"); r.Value != "nord" || r.Source != settings.SourceFile {
		t.Errorf("theme = %+v, want nord from the file", r)
	}
	if r := rowOf(t, rows, "commands"); r.Value != "0 commands" || r.Source != settings.SourceDefault {
		t.Errorf("commands = %+v, want the default", r)
	}
}

// A file outside a product's folder, such as a test's own, names no app, so no variable is read.
func TestAFileOfNoAppReadsNoVariable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Not An App", "config.yaml")
	t.Setenv("NW_NOT_AN_APP_THEME", "nord")
	rows, err := settings.Load(path, acmeKeys)
	if err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "theme"); r.Value != "default" || r.Source != settings.SourceDefault {
		t.Errorf("theme = %+v, want the default", r)
	}
}

// A flag beats the variable; a key's flag is its name with '.' as '-'; a flag not given changes nothing.
func TestTheFlagBeatsTheVariable(t *testing.T) {
	path := acmeFile(t, "")
	t.Setenv("NW_ACME_APP_THEME", "gruvbox")
	t.Setenv("NW_ACME_APP_BACKGROUND", "light")
	flags := pflag.NewFlagSet("acme-app", pflag.ContinueOnError)
	flags.String("theme", "", "")
	flags.String("background", "", "")
	flags.String("listen-addr", "", "")
	if err := flags.Parse([]string{"--theme", "mono", "--listen-addr", "127.0.0.1:9001"}); err != nil {
		t.Fatal(err)
	}
	rows, err := settings.Load(path, acmeKeys)
	if err != nil {
		t.Fatal(err)
	}
	rows = settings.Flags(rows, acmeKeys, flags)
	for key, want := range map[string]settings.Row{
		"theme":       {Value: "mono", Source: settings.SourceFlag},
		"listen.addr": {Value: "127.0.0.1:9001", Source: settings.SourceFlag},
		"background":  {Value: "light", Source: settings.SourceEnvironment},
	} {
		if r := rowOf(t, rows, key); r.Value != want.Value || r.Source != want.Source {
			t.Errorf("%s = %+v, want %+v", key, r, want)
		}
	}
}

// A secret's value from a variable or a flag is shown Hidden, never itself, and its row says it is redacted.
func TestASecretFromAVariableOrAFlagIsHidden(t *testing.T) {
	const invented = "tok-invented-env-0001"
	path := acmeFile(t, "")
	t.Setenv("NW_ACME_APP_SYNC_TOKEN", invented)
	rows, err := settings.Load(path, acmeKeys)
	if err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, rows, "sync-token"); r.Value != settings.Hidden || !r.Redacted || r.Source != settings.SourceEnvironment {
		t.Errorf("sync-token = %+v, want hidden from the environment", r)
	}
	flags := pflag.NewFlagSet("acme-app", pflag.ContinueOnError)
	flags.String("sync-token", "", "")
	if err := flags.Parse([]string{"--sync-token", "tok-invented-flag-0002"}); err != nil {
		t.Fatal(err)
	}
	if r := rowOf(t, settings.Flags(rows, acmeKeys, flags), "sync-token"); r.Value != settings.Hidden || r.Source != settings.SourceFlag {
		t.Errorf("sync-token = %+v, want hidden from the flag", r)
	}
}
