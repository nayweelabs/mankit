package settings_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/configdoc/configdoctest"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/queue"
	"go.naywee.com/mankit/v5/theme"
)

var prefix = settings.Key{Name: "prefix", Help: "free text"}

var keys = settings.Keys("app", prefix, settings.Key{Name: "github", Default: "https", Values: []string{"https", "ssh"}})

func row(t *testing.T, path, key string) settings.Row {
	t.Helper()
	rows, err := settings.Load(path, keys)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("no row %s", key)
	return settings.Row{}
}

func TestPathTakesADirOverride(t *testing.T) {
	if got := settings.Path("app", "/x"); got != filepath.Join("/x", home.Folder("app"), "config.yaml") {
		t.Fatal(got)
	}
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOME", t.TempDir())
	if got := settings.Path("app", ""); got != filepath.Join(xdg, "naywee", home.Folder("app"), "config.yaml") {
		t.Fatal(got)
	}
}

func TestPathCopiesNothingMigrateTakesTheOldConfigAlong(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	old, _ := os.UserConfigDir()
	old = filepath.Join(old, "app", "config.yaml")
	os.MkdirAll(filepath.Dir(old), 0o755)
	os.WriteFile(old, []byte("theme: nord\n"), 0o644)
	if got := row(t, settings.Path("app", ""), "theme"); got.Set {
		t.Fatalf("theme = %+v before Migrate, want the default", got)
	}
	if err := store.Migrate("app", "config.yaml"); err != nil {
		t.Fatal(err)
	}
	if got := row(t, settings.Path("app", ""), "theme"); got.Value != "nord" || !got.Set {
		t.Fatalf("theme = %+v, want nord from the old file", got)
	}
	if b, _ := os.ReadFile(old); string(b) != "theme: nord\n" {
		t.Fatalf("old file changed: %q", b)
	}
}

func TestLoadMissingFileIsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if r := row(t, path, "theme"); r.Value != "default" || r.Set {
		t.Fatalf("%+v", r)
	}
	if r := row(t, path, "commands"); r.Value != "0 commands" || r.Set {
		t.Fatalf("%+v", r)
	}
}

func TestSetKeepsCommentsUnknownKeysAndCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	orig := `# yaml-language-server: $schema=x
# my notes
theme: nord # my theme
other: kept # mine
commands:
  - id: a
    label: A
    run: echo a
  - {id: b, label: B, run: echo b}
`
	os.WriteFile(path, []byte(orig), 0o644)
	if err := settings.Set(path, keys, "theme", "gruvbox"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(path, keys, "github", "ssh"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	s := string(b)
	for _, want := range []string{"# yaml-language-server: $schema=x\n# my notes\n", "theme: gruvbox # my theme\n", "other: kept # mine\n", "  - id: a\n    label: A\n    run: echo a\n", "{id: b, label: B, run: echo b}", "github: ssh\n"} {
		if !strings.Contains(s, want) {
			t.Fatalf("lost %q:\n%s", want, s)
		}
	}
	if r := row(t, path, "commands"); r.Value != "2 commands" || !r.Set {
		t.Fatalf("%+v", r)
	}
	if r := row(t, path, "github"); r.Value != "ssh" || !r.Set {
		t.Fatalf("%+v", r)
	}
}

func TestSetEmptyRemovesTheKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte("theme: nord\nbackground: dark\n"), 0o644)
	if err := settings.Set(path, keys, "theme", ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != configdoctest.InFull("background: dark\n", "theme") {
		t.Fatalf("%q", b)
	}
	if r := row(t, path, "theme"); r.Value != "default" || r.Set {
		t.Fatalf("%+v", r)
	}
}

func TestSetMakesTheFileAndFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if err := settings.Set(path, keys, "background", "light"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != inFormOf(t, configdoctest.InFull("background: light\n")) {
		t.Fatalf("%q", b)
	}
}

func TestSetKeepsAFileOfOnlyComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	os.WriteFile(path, []byte("# theme: default\n"), 0o644)
	if err := settings.Set(path, keys, "theme", "mono"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != configdoctest.InFull("# theme: default\ntheme: mono\n") {
		t.Fatalf("%q", b)
	}
}

func TestSetRefusesBadKeysAndValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, c := range []struct{ key, value, want string }{
		{"colour", "x", "have: theme, background, prefix, github"},
		{"background", "dim", "auto, dark, light"},
		{"theme", "pink", "nord"},
		{"commands", "x", "app command edit"},
		{"prefix", "a\nb", "control"},
	} {
		err := settings.Set(path, keys, c.key, c.value)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s=%q: %v", c.key, c.value, err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a refused value wrote the file")
	}
}

func TestSetFreeTextKeepsAnyValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, v := range []string{"my repos", "true", "# not a comment", "a: b"} {
		if err := settings.Set(path, keys, "prefix", v); err != nil {
			t.Fatal(err)
		}
		if r := row(t, path, "prefix"); r.Value != v || !r.Set {
			t.Fatalf("%q: %+v", v, r)
		}
	}
}

func TestNextCycles(t *testing.T) {
	bg := settings.Background
	for cur, want := range map[string]string{"": "dark", "auto": "dark", "dark": "light", "light": "auto", "odd": "auto"} {
		if got := settings.Next(bg, cur); got != want {
			t.Fatalf("Next(%q) = %q, want %q", cur, got, want)
		}
	}
	if got := settings.Next(prefix, "x"); got != "x" {
		t.Fatal(got)
	}
}

func TestThemeResolvesFromTheSetFile(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	path := settings.Path("app", t.TempDir())
	if err := settings.Set(path, keys, "theme", "solarized"); err != nil {
		t.Fatal(err)
	}
	settings.Set(path, keys, "background", "light")
	ch, err := theme.ResolveIn(path, "", false)
	if err != nil || ch.Base.Name != "solarized" || ch.Colors != theme.Solarized.Light {
		t.Fatalf("%s %v", ch.Base.Name, err)
	}
}

func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func set(t *testing.T, path, key, value, want string) {
	t.Helper()
	if err := settings.Set(path, keys, key, value); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != want {
		t.Fatalf("%s=%q:\ngot  %q\nwant %q", key, value, b, want)
	}
}

func TestRemovingACommentedFirstKeyKeepsItsComments(t *testing.T) {
	path := write(t, "# yaml-language-server: $schema=x\n# the colours\ntheme: nord # mine\nbackground: dark\n")
	set(t, path, "theme", "", configdoctest.InFull("# yaml-language-server: $schema=x\n# the colours\nbackground: dark\n", "theme"))
}

func TestSetChangesOnlyTheKeysLine(t *testing.T) {
	body := "# top\n\ncommands:\n    - id: a\n      label: A\n\n      run: echo a   # spaced\n\nbackground:   dark    # wide\n\n\nother:    [1,   2]\n"
	path := write(t, body)
	set(t, path, "background", "light", configdoctest.InFull(strings.Replace(body, "background:   dark", "background:   light", 1)))
}

func TestSetKeepsTheQuotingStyle(t *testing.T) {
	path := write(t, "theme: \"nord\" # dq\nprefix: 'my repos'\n")
	set(t, path, "theme", "gruvbox", configdoctest.InFull("theme: \"gruvbox\" # dq\nprefix: 'my repos'\n"))
	set(t, path, "prefix", "it's", configdoctest.InFull("theme: \"gruvbox\" # dq\nprefix: 'it''s'\n"))
	set(t, path, "github", "ssh", configdoctest.InFull("theme: \"gruvbox\" # dq\nprefix: 'it''s'\n")+"github: ssh\n")
	set(t, path, "github", "", configdoctest.InFull("theme: \"gruvbox\" # dq\nprefix: 'it''s'\n"))
}

func TestSetFillsAnEmptyValueAndKeepsAMissingNewline(t *testing.T) {
	path := write(t, "theme:   # pick one\nother: 1")
	set(t, path, "theme", "nord", configdoctest.InFull("theme: nord   # pick one\nother: 1"))
	set(t, path, "prefix", "true", configdoctest.InFull("theme: nord   # pick one\nother: 1")+"\nprefix: 'true'")
}

func TestSetKeepsPermissions(t *testing.T) {
	path := write(t, "theme: nord\n")
	os.Chmod(path, 0o600)
	set(t, path, "theme", "mono", configdoctest.InFull("theme: mono\n"))
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatal(fi.Mode())
	}
}

// A config.yaml that is a link, to a dotfiles repository say, is refused, never followed and never replaced (ADR-S22: nothing follows a link out); the link and what it leads to stay as they were.
func TestSetRefusesALinkedConfigAndKeepsTheLink(t *testing.T) {
	real := write(t, "theme: nord\n")
	link := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	err := settings.Set(link, keys, "theme", "mono")
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != store.ReasonOutside {
		t.Fatalf("a linked config.yaml = %v, want refused outside", err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if b, _ := os.ReadFile(real); string(b) != "theme: nord\n" {
		t.Fatalf("what the link leads to changed: %q", b)
	}
	// Reading still follows it.
	rows, err := settings.Load(link, keys)
	if err != nil || len(rows) == 0 {
		t.Fatalf("Load through the link: %v, %v", rows, err)
	}
}

func TestSetRefusesWhatItCannotPatchInPlace(t *testing.T) {
	for name, body := range map[string]string{
		"two documents": "theme: nord\n---\ntheme: mono\n",
		"anchor":        "theme: &t nord\n",
		"alias":         "x: &t nord\ntheme: *t\n",
		"duplicate":     "theme: nord\ntheme: mono\n",
		"block":         "theme: |\n  nord\n",
		"next line":     "theme:\n  nord\n",
		"two lines":     "theme: \"no\n  rd\"\n",
		"list":          "theme: [nord]\n",
		"not keys":      "- nord\n",
	} {
		path := write(t, body)
		if err := settings.Set(path, keys, "theme", "mono"); err == nil {
			t.Errorf("%s: patched", name)
		}
		if b, _ := os.ReadFile(path); string(b) != body {
			t.Errorf("%s: the file changed to %q", name, b)
		}
	}
}

func TestNullOrEmptyIsNotSet(t *testing.T) {
	path := write(t, "theme: ~\nbackground: \"\"\ncommands:\n")
	for _, key := range []string{"theme", "background", "commands"} {
		if r := row(t, path, key); r.Set {
			t.Errorf("%+v", r)
		}
	}
}

func TestRowsSayDefaultAndReadOnly(t *testing.T) {
	path := write(t, "")
	if r := row(t, path, "background"); r.Default != "auto" || r.ReadOnly {
		t.Fatalf("%+v", r)
	}
	if r := row(t, path, "commands"); !r.ReadOnly {
		t.Fatalf("%+v", r)
	}
}

func TestKeysCopiesTheValues(t *testing.T) {
	ks := settings.Keys("app")
	ks[1].Values[0] = "changed"
	if settings.Background.Values[0] != "auto" || settings.Keys("app")[1].Values[0] != "auto" {
		t.Fatal("Keys shares Values")
	}
}

func TestSetRefusesToLoseOrChangeOtherKeys(t *testing.T) {
	for name, c := range map[string]struct{ body, key, value string }{
		"remove from braces":      {"{theme: nord, other: 1}\n", "theme", ""},
		"add to braces":           {"{theme: nord}\n", "prefix", "x"},
		"append after open block": {"prefix: |\n  a\n  b", "theme", "nord"},
	} {
		path := write(t, c.body)
		if err := settings.Set(path, keys, c.key, c.value); err == nil {
			t.Errorf("%s: patched", name)
		}
		if b, _ := os.ReadFile(path); string(b) != c.body {
			t.Errorf("%s: the file changed to %q", name, b)
		}
	}
}

func TestSetQuotesFlowCharactersInBraces(t *testing.T) {
	// In braces no key can be added, so the file holds every key the full write would add.
	full := strings.Join(configdoctest.MankitFull, ", ")
	path := write(t, "{prefix: a, "+full+"}\n")
	set(t, path, "prefix", "a, b", "{prefix: 'a, b', "+full+"}\n")
}

func TestSetRefusesInvisibleCharacters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, v := range []string{"a\u2028b", "a\u2029b", "a\u0085b", "\ufeffa", "a\tb"} {
		if err := settings.Set(path, keys, "prefix", v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
	set(t, path, "prefix", "my repos", configdoctest.InFull("prefix: my repos\n"))
}

func TestSetKeepsCRLF(t *testing.T) {
	path := write(t, "theme: nord\r\n")
	set(t, path, "background", "dark", configdoctest.InFull("theme: nord\r\nbackground: dark\r\n"))
	set(t, path, "theme", "mono", configdoctest.InFull("theme: mono\r\nbackground: dark\r\n"))
}

func TestSetKeepsAByteOrderMark(t *testing.T) {
	path := write(t, "\ufefftheme: nord # c\n")
	set(t, path, "theme", "mono", configdoctest.InFull("\ufefftheme: mono # c\n"))
	set(t, path, "theme", "", "\ufeff"+strings.TrimPrefix(configdoctest.InFull("\ufefftheme: mono # c\n"), "\ufefftheme: mono # c\n"))
}

func TestSetRefusesABrokenLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "config.yaml")
	if err := os.Symlink(filepath.Join("real", "config.yaml"), link); err != nil {
		t.Skip(err)
	}
	var p *problem.Problem
	if err := settings.Set(link, keys, "theme", "mono"); !errors.As(err, &p) || p.Reason != store.ReasonOutside {
		t.Fatalf("a broken link = %v, want refused outside", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "real", "config.yaml")); !os.IsNotExist(err) {
		t.Fatal("a file was made where the link leads")
	}
}

// Every one of mankit's own keys says its purpose in one line; an app's own keys are its own test's to check.
func TestEveryOneOfMankitsOwnKeysHasAPurposeLine(t *testing.T) {
	all := append(settings.Keys("app"), queue.WaitKey, queue.LimitKey)
	for _, typ := range ask.Types() {
		all = append(all, settings.Confirm(typ))
	}
	for _, k := range all {
		if strings.TrimSpace(k.Help) == "" || strings.Contains(k.Help, "\n") {
			t.Errorf("key %s has no one-line Help", k.Name)
		}
	}
}

// inForm is bare, a config's keys, as the file the door or a first write makes of it for the app "app": in the Resource form, its keys under spec.
func inFormOf(t *testing.T, bare string) string {
	t.Helper()
	b, err := configdoc.Wrap([]byte(bare), "app")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
