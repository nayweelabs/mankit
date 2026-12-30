package settings_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/store"
)

// token is a secret key of the door's app.
var token = settings.Key{Name: "token", Help: "the sync server's token", Secret: true}

// door is the config door of an app whose config.yaml is at path, with the secret token.
func door(path string) settings.Door {
	return settings.Door{Path: func() string { return path }, Keys: settings.Keys("app", token)}
}

// configAt writes text as the config.yaml in a folder of the test's own and gives its path.
func configAt(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if text != "" {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func content(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// refusedAtLine checks err is a refusal at line n of path, its place naming the file by its name (problem/v1 takes no machine path) and its detail the bare reason, as an editor shows it beside the line: no path, no line again.
func refusedAtLine(t *testing.T, err error, path string, n int) {
	t.Helper()
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || len(p.At) != 1 || p.At[0].File != filepath.Base(path) || p.At[0].Line != n || strings.Contains(p.Detail, path) || strings.HasPrefix(p.Detail, "line ") {
		t.Fatalf("want refused at %s line %d, got %#v (%v)", path, n, p, err)
	}
}

const withSecret = "# the sync\ntheme: nord\ntoken: \"abc,123\" # keep me\nserver: example.test\n"

// Read shows the file as it is, but for the secret, hidden in place with its comment, and names the version of the text it shows, so the version gives no secret away.
func TestReadHidesSecretsInPlace(t *testing.T) {
	path := configAt(t, withSecret)
	f, err := door(path).Read()
	if err != nil {
		t.Fatal(err)
	}
	want := "# the sync\ntheme: nord\ntoken: \"<hidden>\" # keep me\nserver: example.test\n"
	if f.Text != want || f.Path != path || f.Hidden != settings.Hidden || f.Version != store.SumOf([]byte(want)) {
		t.Fatalf("read %#v", f)
	}
}

// A secret that cannot be hidden in place, a block, has the file shown anew from its keys, never the secret.
func TestReadNeverShowsABlockSecret(t *testing.T) {
	path := configAt(t, "token: |\n  s3cret-block\n")
	f, err := door(path).Read()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.Text, "s3cret-block") || !strings.Contains(f.Text, settings.Hidden) {
		t.Fatalf("shown:\n%s", f.Text)
	}
}

// No file reads as empty text at version "", and a first write must find none there still.
func TestReadOfNoFileAndFirstWrite(t *testing.T) {
	path := configAt(t, "")
	f, err := door(path).Read()
	if err != nil || f.Text != "" || f.Version != "" {
		t.Fatalf("read %#v %v", f, err)
	}
	if err := door(path).Write(context.Background(), []byte("theme: nord\n"), f.Version); err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); got != inForm(t, "theme: nord\n") {
		t.Fatalf("file %q", got)
	}
}

// What Read shows, changed and sent back, is written whole, the hidden secret kept as it was, in its own quotes.
func TestWriteKeepsTheHiddenSecret(t *testing.T) {
	path := configAt(t, withSecret)
	d := door(path)
	f, _ := d.Read()
	text := strings.Replace(f.Text, "theme: nord", "theme: dracula", 1)
	if err := d.Write(context.Background(), []byte(text), f.Version); err != nil {
		t.Fatal(err)
	}
	want := inForm(t, strings.Replace(withSecret, "theme: nord", "theme: dracula", 1))
	if got := content(t, path); got != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	// A new value for the secret is written as sent.
	f, _ = d.Read()
	if err := d.Write(context.Background(), []byte(strings.Replace(f.Text, `"<hidden>"`, "new", 1)), f.Version); err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); !strings.Contains(got, "token: new # keep me") {
		t.Fatalf("file:\n%s", got)
	}
}

// A Hidden for a secret the file holds no value for, or away from its key's line, is refused at its line, and nothing is written.
func TestWriteRefusesAHiddenWithNothingToKeep(t *testing.T) {
	path := configAt(t, "theme: nord\n")
	d := door(path)
	f, _ := d.Read()
	err := d.Write(context.Background(), []byte("theme: nord\ntoken: <hidden>\n"), f.Version)
	refusedAtLine(t, err, path, 2)
	if got := content(t, path); got != "theme: nord\n" {
		t.Fatalf("written: %q", got)
	}

	path = configAt(t, withSecret)
	d = door(path)
	f, _ = d.Read()
	refusedAtLine(t, d.Write(context.Background(), []byte("token:\n  <hidden>\n"), f.Version), path, 2)
}

// Text that is not YAML, or not keys at the top, is refused at its line before anything is written; where YAML cannot read a piece, the line is the one YAML names, where that piece's section starts.
func TestWriteRefusesBadYAMLAtItsLine(t *testing.T) {
	path := configAt(t, withSecret)
	d := door(path)
	f, _ := d.Read()
	for _, c := range []struct {
		text string
		line int
	}{
		{"theme: nord\nsync:\n  token: x\n\tserver: tab\n", 3},
		{"theme: nord\n  bad: indent\n", 2},
		{"- a list\n", 1},
		{"theme: nord\n---\ntheme: other\n", 2},
	} {
		refusedAtLine(t, d.Write(context.Background(), []byte(c.text), f.Version), path, c.line)
		if got := content(t, path); got != withSecret {
			t.Fatalf("%q written: %q", c.text, got)
		}
	}
}

// A value CheckText refuses, as the app's Check gives it, is refused at its line with the bare reason: CheckText names no path, so the page's detail holds no absolute one.
func TestAWriteCheckTextRefusesNamesNoPath(t *testing.T) {
	path := configAt(t, withSecret)
	d := door(path)
	keys := []settings.Key{{Name: "theme", Values: []string{"nord", "dracula"}}}
	d.Check = func(path string, text []byte) error { return settings.CheckText(path, text, keys) }
	f, _ := d.Read()
	err := d.Write(context.Background(), []byte(strings.Replace(f.Text, "theme: nord", "theme: solar", 1)), f.Version)
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Detail != `theme: "solar" is not one of nord, dracula` || len(p.At) != 1 || p.At[0].File != "config.yaml" || p.At[0].Line == 0 || strings.Contains(err.Error(), filepath.Dir(path)) {
		t.Fatalf("want refused at a line of config.yaml with the bare reason, got %#v (%v)", p, err)
	}
}

// The app's Check sees the text as it would be written, secrets kept; its refusal is answered at the line its message names, or as its own Problem.
func TestWriteAsksTheAppsCheck(t *testing.T) {
	path := configAt(t, withSecret)
	d := door(path)
	var seen string
	d.Check = func(_ string, text []byte) error {
		seen = string(text)
		if strings.Contains(seen, "theme: bad") {
			return errors.New("line 2: theme: bad is no theme")
		}
		if strings.Contains(seen, "theme: own") {
			return problem.FailAt(problem.TypeRefused, "unknown_key", path, "own")
		}
		return nil
	}
	f, _ := d.Read()
	refusedAtLine(t, d.Write(context.Background(), []byte(strings.Replace(f.Text, "theme: nord", "theme: bad", 1)), f.Version), path, 2)
	if !strings.Contains(seen, `"abc,123"`) {
		t.Fatalf("check saw the placeholder, not the secret:\n%s", seen)
	}
	var p *problem.Problem
	if err := d.Write(context.Background(), []byte(strings.Replace(f.Text, "theme: nord", "theme: own", 1)), f.Version); !errors.As(err, &p) || p.Reason != "unknown_key" {
		t.Fatalf("own problem lost: %v", err)
	}
	if got := content(t, path); got != withSecret {
		t.Fatalf("written: %q", got)
	}
}

// A config.yaml that cannot be read is failed, naming the file by its name in the detail as in the place, never its absolute path; its cause keeps its type.
func TestAFileThatCannotBeReadNamesNoPath(t *testing.T) {
	path := configAt(t, "")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := door(path).Read()
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeFailed || len(p.At) != 1 || p.At[0].File != "config.yaml" || !strings.HasPrefix(p.Detail, "config.yaml cannot be read: read config.yaml: ") || strings.Contains(p.Detail, filepath.Dir(path)) {
		t.Fatalf("want failed naming config.yaml and no folder, got %#v (%v)", p, err)
	}
}

// A file changed since it was read is refused with reason changed, before the app makes anything, and nothing is written.
func TestWriteRefusesAFileChangedSinceRead(t *testing.T) {
	path := configAt(t, withSecret)
	d := door(path)
	applied := false
	d.Apply = func(_ context.Context, text []byte, write func([]byte) error) error {
		applied = true
		return write(text)
	}
	f, _ := d.Read()
	if err := os.WriteFile(path, []byte("theme: other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := d.Write(context.Background(), []byte("theme: mine\n"), f.Version)
	if p := (*problem.Problem)(nil); !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != store.ReasonChanged || !strings.HasPrefix(p.Detail, "config.yaml changed") || strings.Contains(p.Detail, filepath.Dir(path)) {
		t.Fatalf("want changed, naming config.yaml and no folder, got %v", err)
	}
	if applied || content(t, path) != "theme: other\n" {
		t.Fatal("written over a change")
	}
}

// The app's Apply runs with the text to write and mankit's writer, which still refuses a file changed while Apply ran; AnyVersion, as `config apply <file>` writes, replaces whatever is there.
func TestWriteGoesThroughTheAppsApply(t *testing.T) {
	path := configAt(t, "theme: nord\n")
	d := door(path)
	var made []string
	d.Apply = func(_ context.Context, text []byte, write func([]byte) error) error {
		made = append(made, "projects")
		if strings.Contains(string(text), "race") {
			if err := os.WriteFile(path, []byte("theme: meanwhile\n"), 0o600); err != nil {
				return err
			}
		}
		return write(text)
	}
	f, _ := d.Read()
	err := d.Write(context.Background(), []byte("theme: race\n"), f.Version)
	if p := (*problem.Problem)(nil); !errors.As(err, &p) || p.Reason != store.ReasonChanged || content(t, path) != "theme: meanwhile\n" {
		t.Fatalf("written over a change made while Apply ran: %v %q", err, content(t, path))
	}
	if err := d.Write(context.Background(), []byte("theme: applied\n"), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if len(made) != 2 || content(t, path) != inForm(t, "theme: applied\n") {
		t.Fatalf("made %v, file %q", made, content(t, path))
	}
}

// A write waits for the config folder's turn, which every write of the folder takes (ADR-S14), and replaces the file in one step, leaving no file of its own beside it.
func TestReplaceTakesTheFoldersTurnAndLeavesNothingBeside(t *testing.T) {
	path := configAt(t, "theme: nord\n")
	dir := filepath.Dir(path)
	scope, err := store.Own(store.App{ID: "app"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	holding, release, done := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		_ = scope.Change(context.Background(), "", "hold", func(store.Tx) error {
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	go func() {
		done <- door(path).Write(context.Background(), []byte("theme: dracula\n"), settings.AnyVersion)
	}()
	select {
	case err := <-done:
		t.Fatalf("written while another change held the turn: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); got != inForm(t, "theme: dracula\n") {
		t.Fatalf("file %q", got)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "config.yaml" && e.Name() != ".queue" {
			t.Fatalf("left beside the config: %s", e.Name())
		}
	}
}

// config list shows a secret Hidden too, as the door does.
func TestLoadHidesASecret(t *testing.T) {
	path := configAt(t, "secret: abc\n")
	rows, err := settings.Load(path, []settings.Key{{Name: "secret", Secret: true}})
	if err != nil || rows[0].Value != settings.Hidden || !rows[0].Set {
		t.Fatalf("rows %#v %v", rows, err)
	}
}

// secret is the value of a test config's token, an app's real secret.
const secret = "SECRET-VALUE"

// noSecret fails when err, or the file Read shows, holds the secret.
func noSecret(t *testing.T, what string, err error) {
	t.Helper()
	var p *problem.Problem
	if errors.As(err, &p) && (strings.Contains(p.Detail, secret) || strings.Contains(p.Title, secret)) || err != nil && strings.Contains(err.Error(), secret) {
		t.Fatalf("%s: the secret shows: %v", what, err)
	}
}

// A key written twice, an anchor, an alias or a merge key could carry a secret past the key that hides it: Read fails naming the line and shows no text, and a write refuses at the line.
func TestNoKeyTwiceAnchorAliasOrMergeKey(t *testing.T) {
	for _, c := range []struct {
		name, text string
		line       int
	}{
		{"twice", "token: aaa\ntoken: " + secret + "\n", 2},
		{"anchor and alias", "x: &t " + secret + "\ntoken: *t\n", 1},
		{"merge key", "base: {a: 1}\nother:\n  <<: {token: " + secret + "}\n", 3},
		{"twice in a section", "confirm:\n  delete: name\n  delete: never\n", 3},
	} {
		path := configAt(t, c.text)
		d := door(path)
		f, err := d.Read()
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeFailed || p.At[0].Line != c.line || f.Text != "" || !strings.Contains(p.Detail, "config apply") {
			t.Fatalf("%s: read %#v %v", c.name, f, err)
		}
		noSecret(t, c.name+" read", err)
		good := configAt(t, "theme: nord\n")
		gf, _ := door(good).Read()
		err = door(good).Write(context.Background(), []byte(c.text), gf.Version)
		refusedAtLine(t, err, good, c.line)
		noSecret(t, c.name+" write", err)
		if err := door(good).Write(context.Background(), []byte(c.text), settings.AnyVersion); err == nil {
			t.Fatalf("%s: config apply took it", c.name)
		}
	}
}

// A refusal's line is data, never read back from its text: a secret whose value is the line's number, hidden in the text, still leaves the line.
func TestARefusalKeepsItsLineBesideASecretLikeIt(t *testing.T) {
	path := configAt(t, "theme: nord\n")
	err := door(path).Write(context.Background(), []byte("token: 2\ntheme: &a nord\n"), settings.AnyVersion)
	refusedAtLine(t, err, path, 2)
}

// No refusal holds a secret: not a Check that quotes the text, nor YAML that quotes a value, nor an app's own Problem.
func TestNoRefusalHoldsASecret(t *testing.T) {
	path := configAt(t, "theme: nord\ntoken: "+secret+"\n")
	d := door(path)
	f, _ := d.Read()
	d.Check = func(_ string, text []byte) error { return errors.New("line 2: cannot take " + string(text)) }
	noSecret(t, "check", d.Write(context.Background(), []byte(f.Text), f.Version))
	d.Check = func(_ string, text []byte) error {
		return problem.FailAt(problem.TypeRefused, "own", path, "own: "+string(text))
	}
	err := d.Write(context.Background(), []byte(f.Text), f.Version)
	noSecret(t, "own problem", err)
	var p *problem.Problem
	if !errors.As(err, &p) || p.Reason != "own" {
		t.Fatalf("own reason lost: %v", err)
	}
	d.Check = func(_ string, text []byte) error { return errors.New("sent " + string(text)) }
	noSecret(t, "a secret sent", d.Write(context.Background(), []byte("token: other-SECRET-VALUE-x\n"), f.Version))
}

// The version gives no secret away: two files told apart only by their secret have the same version, and a secret changed after the read is still kept as it is when the text sent says Hidden.
func TestTheVersionIsOfTheShownText(t *testing.T) {
	a, _ := door(configAt(t, "token: aaa\n")).Read()
	b, _ := door(configAt(t, "token: bbb\n")).Read()
	if a.Version != b.Version || a.Version != store.SumOf([]byte("token: <hidden>\n")) {
		t.Fatalf("versions %s %s", a.Version, b.Version)
	}
	path := configAt(t, "theme: nord\ntoken: old\n")
	d := door(path)
	f, _ := d.Read()
	if err := os.WriteFile(path, []byte("theme: nord\ntoken: rotated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Write(context.Background(), []byte(strings.Replace(f.Text, "nord", "dracula", 1)), f.Version); err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); got != inForm(t, "theme: dracula\ntoken: rotated\n") {
		t.Fatalf("file %q", got)
	}
}

// The value a Hidden keeps is the one the file holds in the write's own turn: a secret changed while the app's Apply runs is kept as it is then.
func TestHiddenTakesTheValueInTheTurn(t *testing.T) {
	path := configAt(t, "token: old\n")
	d := door(path)
	d.Apply = func(_ context.Context, text []byte, write func([]byte) error) error {
		if err := os.WriteFile(path, []byte("token: rotated\n"), 0o600); err != nil {
			return err
		}
		return write(text)
	}
	f, _ := d.Read()
	if err := d.Write(context.Background(), []byte(f.Text+"theme: nord\n"), f.Version); err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); got != inForm(t, "token: rotated\ntheme: nord\n") {
		t.Fatalf("file %q", got)
	}
}

// The app's Apply can write only the text the door checked.
func TestApplyWritesOnlyTheCheckedText(t *testing.T) {
	path := configAt(t, "theme: nord\n")
	d := door(path)
	d.Apply = func(_ context.Context, _ []byte, write func([]byte) error) error {
		return write([]byte("theme: sneaked\n"))
	}
	f, _ := d.Read()
	var p *problem.Problem
	if err := d.Write(context.Background(), []byte("theme: dracula\n"), f.Version); !errors.As(err, &p) || p.Type != problem.TypeFailed {
		t.Fatalf("want failed, got %v", err)
	}
	if got := content(t, path); got != "theme: nord\n" {
		t.Fatalf("written: %q", got)
	}
}

// A kept secret holding a line break is written double-quoted with escapes, on its key's line, and reads back as it was.
func TestAKeptSecretWithALineBreak(t *testing.T) {
	path := configAt(t, "token: |\n  line one\n  line \"two\"\n")
	d := door(path)
	f, err := d.Read()
	if err != nil || strings.Contains(f.Text, "line one") {
		t.Fatalf("read %#v %v", f, err)
	}
	if err := d.Write(context.Background(), []byte("token: <hidden>\ntheme: nord\n"), f.Version); err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); got != inForm(t, "token: \"line one\\nline \\\"two\\\"\\n\"\ntheme: nord\n") {
		t.Fatalf("file %q", got)
	}
	var back struct{ Token string }
	if err := configdoc.Decode([]byte(content(t, path)), &back); err != nil || back.Token != "line one\nline \"two\"\n" {
		t.Fatalf("reads back %q %v", back.Token, err)
	}
}

// config set never takes Hidden as a secret's value.
func TestSetRefusesHiddenForASecret(t *testing.T) {
	path := configAt(t, "token: abc\n")
	if err := settings.Set(path, settings.Keys("app", token), "token", settings.Hidden); err == nil || content(t, path) != "token: abc\n" {
		t.Fatalf("set took %s: %v", settings.Hidden, err)
	}
}

// A broken file's version matches nothing: a write sending the word it would have, or any version not in Read's form, is refused and the file stays.
func TestABrokenFilesVersionMatchesNothing(t *testing.T) {
	broken := "token: aaa\ntoken: bbb\n"
	path := configAt(t, broken)
	for _, v := range []string{"unreadable", "sha256:short", "SHA256:" + strings.Repeat("0", 64), " "} {
		err := door(path).Write(context.Background(), []byte("theme: nord\n"), v)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused {
			t.Fatalf("version %q: %v", v, err)
		}
	}
	if got := content(t, path); got != broken {
		t.Fatalf("written over a broken file: %q", got)
	}
}

// A broken config reads once with its file and line, as a person at a terminal sees it.
func TestABrokenConfigNamesItsFileAndLineOnce(t *testing.T) {
	_, err := door(configAt(t, "token: aaa\ntoken: bbb\n")).Read()
	if err == nil || err.Error() != "config.yaml:2: it cannot be read as a config, so it is not shown; write a good one with config apply <file>" {
		t.Fatalf("read of a broken config: %v", err)
	}
}

// A Check that quotes the text with %q shows no secret either, nor does one quoting it YAML's way, for a secret holding quotes, a backslash or a line break.
func TestNoQuotedFormOfASecretShows(t *testing.T) {
	for _, file := range []string{
		"token: 'SE\"CR\\ET-1'\n",
		"token: |\n  SECRET-2 line\n  next \"q\"\n",
	} {
		path := configAt(t, file)
		d := door(path)
		f, err := d.Read()
		if err != nil {
			t.Fatal(err)
		}
		d.Check = func(_ string, text []byte) error { return fmt.Errorf("line 1: %q", text) }
		err = d.Write(context.Background(), []byte(f.Text+"theme: nord\n"), f.Version)
		if err == nil {
			t.Fatal("check passed")
		}
		got := err.Error()
		for _, form := range []string{"SE", "CR", "SECRET-2", "next"} {
			if strings.Contains(got, form) {
				t.Fatalf("%q shows in %s", form, got)
			}
		}
	}
}

// The app's Check runs again on the text with the secrets as the write's own turn puts them back, so a secret changed after Prepare is checked before it is written.
func TestCheckRunsAgainInTheTurn(t *testing.T) {
	path := configAt(t, "token: good\n")
	d := door(path)
	d.Check = func(_ string, text []byte) error {
		if strings.Contains(string(text), "token: bad") {
			return errors.New("line 1: that token is not taken")
		}
		return nil
	}
	d.Apply = func(_ context.Context, text []byte, write func([]byte) error) error {
		if err := os.WriteFile(path, []byte("token: bad\n"), 0o600); err != nil {
			return err
		}
		return write(text)
	}
	f, _ := d.Read()
	refusedAtLine(t, d.Write(context.Background(), []byte(f.Text+"theme: nord\n"), f.Version), path, 1)
	if got := content(t, path); got != "token: bad\n" {
		t.Fatalf("written: %q", got)
	}
}

// inForm is bare, a config's keys, as the file the door or a first write makes of it for the app "app": in the Resource form, its keys under spec.
func inForm(t *testing.T, bare string) string {
	t.Helper()
	b, err := configdoc.Wrap([]byte(bare), "app")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// release is the contracts release this test build carries, as a created file names it.
func release(t *testing.T) string {
	t.Helper()
	info, ok := debug.ReadBuildInfo()
	if ok {
		for _, m := range info.Deps {
			if m.Path == "go.naywee.com/contracts/v2" {
				return strings.TrimPrefix(m.Version, "v")
			}
		}
	}
	t.Fatal("the test build names no contracts release")
	return ""
}

// configV1Door is the config door of the app app at path, checked against a schema that builds on mankit/config/v1, so a file it creates names its version.
func configV1Door(path string) settings.Door {
	return settings.Door{Path: func() string { return path }, Schema: "mankit/config/v1/config.schema.json"}
}

// A file a door whose Schema builds on mankit/config/v1 creates names this build's contracts release, so it reads today's defaults (R4, R4b); a file already there is never given one.
func TestACreatedFileNamesItsContracts(t *testing.T) {
	path := configAt(t, "")
	if err := configV1Door(path).Write(context.Background(), []byte("theme: nord\n"), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	want := "apiVersion: naywee/app/config/v1\nkind: Config\nmetadata:\n  id: app\n  contracts: " + release(t) + "\nspec:\n  theme: nord\n"
	if got := content(t, path); got != want {
		t.Fatalf("file %q, want %q", got, want)
	}
	there := configAt(t, "theme: nord\n")
	if err := configV1Door(there).Write(context.Background(), []byte("theme: dracula\n"), settings.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if got := content(t, there); strings.Contains(got, "contracts:") {
		t.Fatalf("a file already there got a version: %q", got)
	}
}

// A file created for an old app-config schema, or by a door or settings.Set that names no schema, names no version (R4b).
func TestACreatedFileWithoutAConfigV1SchemaNamesNoContracts(t *testing.T) {
	for name, schema := range map[string]string{"old app-config": "mankit/v3/app-config.schema.json", "no schema": ""} {
		path := configAt(t, "")
		d := settings.Door{Path: func() string { return path }, Schema: schema}
		if err := d.Write(context.Background(), []byte("theme: nord\n"), settings.AnyVersion); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := content(t, path); got != inForm(t, "theme: nord\n") {
			t.Errorf("%s: file %q", name, got)
		}
	}
	path := configAt(t, "")
	if err := settings.Set(path, settings.Keys("app"), "theme", "nord"); err != nil {
		t.Fatal(err)
	}
	if got := content(t, path); got != inForm(t, "theme: nord\n") {
		t.Errorf("settings.Set: file %q", got)
	}
}

// newerFile is a config.yaml a newer release of the app wrote: its metadata.contracts is newer than this build's.
const newerFile = "apiVersion: naywee/app/config/v1\nkind: Config\nmetadata:\n  id: app\n  contracts: 99.0.0\nspec:\n  theme: nord\n"

// A whole write, as the page's PUT and `config apply` make, writes nothing to a newer file.
func TestAWholeWriteWritesNothingToANewerFile(t *testing.T) {
	path := configAt(t, newerFile)
	err := door(path).Write(context.Background(), []byte("theme: dracula\n"), settings.AnyVersion)
	if !problem.Is(err, problem.TypeRefused) || !strings.Contains(err.Error(), "your settings were moved by a newer") {
		t.Fatalf("write = %v, want refused as newer", err)
	}
	if got := content(t, path); got != newerFile {
		t.Fatalf("written: %q", got)
	}
}
