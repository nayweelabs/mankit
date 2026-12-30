package store_test

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/store"
)

// olds points HOME and the XDG folders at temp dirs of the test's own and returns HOME.
func olds(t *testing.T) string {
	t.Helper()
	h, xdg := t.TempDir(), t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(xdg, "state"))
	return h
}

// putFile writes body to path, making its folders.
func putFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Each folder the app kept under the old name moves to its place under the new one, once, and is said; the logs folder is ~/Library/Logs on macOS (G-STACK-8).
func TestMoveOldMovesEachFolderOnceAndSaysSo(t *testing.T) {
	h := olds(t)
	moves, err := home.Moves("acme")
	if err != nil || len(moves) != 4 {
		t.Fatalf("moves = %+v, %v", moves, err)
	}
	logs := moves[2]
	wantLogs := filepath.Join(os.Getenv("XDG_STATE_HOME"), "elderlygate", home.Folder("acme"))
	if runtime.GOOS == "darwin" {
		wantLogs = filepath.Join(h, "Library", "Logs", "elderlygate", home.Folder("acme"))
	}
	if logs.From != wantLogs || logs.To != strings.Replace(wantLogs, "elderlygate", "naywee", 1) {
		t.Fatalf("the logs move = %+v, want from %s", logs, wantLogs)
	}
	for i, m := range moves {
		putFile(t, filepath.Join(m.From, "file"), m.From)
		if i == 0 && !strings.HasSuffix(m.From, filepath.Join("elderlygate", home.Folder("acme"))) {
			t.Fatalf("the config folder moves from %s", m.From)
		}
	}
	var said bytes.Buffer
	if err := store.MoveOld(&said, "acme"); err != nil {
		t.Fatal(err)
	}
	for _, m := range moves {
		if got := read(t, filepath.Join(m.To, "file")); got != m.From {
			t.Errorf("%s holds %q", m.To, got)
		}
		if _, err := os.Lstat(m.From); !os.IsNotExist(err) {
			t.Errorf("%s is still there", m.From)
		}
		if !strings.Contains(said.String(), "moved "+m.From+" to "+m.To+"\n") {
			t.Errorf("the move of %s is not said:\n%s", m.From, said.String())
		}
	}
	product, _ := home.Product("acme")
	if product != moves[0].To {
		t.Fatalf("the config folder moved to %s, not home.Product's %s", moves[0].To, product)
	}
	said.Reset()
	if err := store.MoveOld(&said, "acme"); err != nil || said.Len() != 0 {
		t.Fatalf("a second start: %v, said %q", err, said.String())
	}
}

// A folder that cannot move is named as its move is said, whole: the error reaches only the warning line on stderr, beside the moves said (moved <from> to <to>).
func TestAFolderThatCannotMoveIsNamedAsItsMoveIsSaid(t *testing.T) {
	olds(t)
	moves, _ := home.Moves("acme")
	data := moves[1]
	putFile(t, filepath.Join(data.From, "file"), "kept")
	putFile(t, filepath.Dir(data.To), "a file where the data folder goes")
	err := store.MoveOld(&bytes.Buffer{}, "acme")
	if err == nil || !strings.Contains(err.Error(), data.From+" is not moved to "+data.To+": ") {
		t.Fatalf("got %v, want %s and %s named whole", err, data.From, data.To)
	}
	if read(t, filepath.Join(data.From, "file")) != "kept" {
		t.Fatal("the old data folder changed")
	}
}

// A folder already in its new place is never written over: the old one stays as it was, and a warning names both.
func TestMoveOldKeepsAFolderAlreadyInItsNewPlace(t *testing.T) {
	olds(t)
	moves, _ := home.Moves("acme")
	putFile(t, filepath.Join(moves[0].From, "config.yaml"), "theme: nord\n")
	putFile(t, filepath.Join(moves[0].To, "config.yaml"), "theme: gruvbox\n")
	var said bytes.Buffer
	if err := store.MoveOld(&said, "acme"); err != nil || !strings.Contains(said.String(), "warning: "+moves[0].From+" and "+moves[0].To+" both hold files") {
		t.Fatalf("%v, said %q", err, said.String())
	}
	if read(t, filepath.Join(moves[0].To, "config.yaml")) != wrapped(t, "theme: gruvbox\n", "acme") || read(t, filepath.Join(moves[0].From, "config.yaml")) != "theme: nord\n" {
		t.Fatal("a folder changed")
	}
}

// With no old folders nothing is said and nothing is made.
func TestMoveOldWithNothingOldDoesNothing(t *testing.T) {
	olds(t)
	var said bytes.Buffer
	if err := store.MoveOld(&said, "acme"); err != nil || said.Len() != 0 {
		t.Fatalf("%v, said %q", err, said.String())
	}
	dir, _ := home.Dir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("%s was made", dir)
	}
}

// The org's licenses are copied once, and stay where they were for apps still on the old folders.
func TestMoveOldCopiesTheOrgsLicenses(t *testing.T) {
	olds(t)
	old, _ := home.OldOrgDir()
	putFile(t, filepath.Join(old, "licenses", "acme-2026.license"), "{}\n")
	putFile(t, filepath.Join(old, "license"), "{\"old\": true}\n")
	var said bytes.Buffer
	if err := store.MoveOld(&said, "acme"); err != nil {
		t.Fatal(err)
	}
	dir, _ := home.OrgDir()
	if read(t, filepath.Join(dir, "licenses", "acme-2026.license")) != "{}\n" || read(t, filepath.Join(old, "licenses", "acme-2026.license")) != "{}\n" {
		t.Fatal("the licenses are not in both places")
	}
	if read(t, filepath.Join(dir, "license")) != "{\"old\": true}\n" || read(t, filepath.Join(old, "license")) != "{\"old\": true}\n" {
		t.Fatal("the old single file is not in both places")
	}
	if !strings.Contains(said.String(), "copied the org's licenses from "+filepath.Join(old, "licenses")) || !strings.Contains(said.String(), "copied the org's licenses from "+filepath.Join(old, "license")+" ") {
		t.Fatalf("not said: %q", said.String())
	}
	said.Reset()
	if err := store.MoveOld(&said, "acme"); err != nil || said.Len() != 0 {
		t.Fatalf("a second start: %v, said %q", err, said.String())
	}
}

// An app that never calls MoveOld still gets its old folders moved: the first ask for its folders runs the move, once, and says it on stderr.
func TestTheFirstAskForAnAppsFoldersMovesThemByItself(t *testing.T) {
	olds(t)
	const id = "never-calls-moveold"
	moves, _ := home.Moves(id)
	putFile(t, filepath.Join(moves[0].From, "config.yaml"), "theme: nord\n")
	putFile(t, filepath.Join(moves[1].From, "servers", "token"), "abc\n")
	stderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	path, err := home.File(id, "config.yaml")
	os.Stderr = stderr
	w.Close()
	var said bytes.Buffer
	said.ReadFrom(r)
	if err != nil || read(t, path) != wrapped(t, "theme: nord\n", id) || read(t, filepath.Join(moves[1].To, "servers", "token")) != "abc\n" {
		t.Fatalf("after home.File: %q, %v", path, err)
	}
	if !strings.Contains(said.String(), "moved "+moves[0].From+" to "+moves[0].To) || !strings.Contains(said.String(), "moved "+path+" to the form naywee/"+id+"/config/v1, its keys under spec") {
		t.Fatalf("the moves are not said on stderr: %q", said.String())
	}
	putFile(t, filepath.Join(moves[0].From, "config.yaml"), "theme: gruvbox\n")
	if _, err := home.ProductData(id); err != nil || read(t, filepath.Join(moves[0].From, "config.yaml")) != "theme: gruvbox\n" {
		t.Fatal("a second ask moved again")
	}
}

// An app renamed since its old folders (home.Renamed) moves elderlygate/<old> to naywee/<id> in one step: config, data, logs and marks; a second run moves nothing.
func TestARenamedAppMovesItsOldFoldersToItsID(t *testing.T) {
	olds(t)
	home.Renamed("renamed-app", "e-renamed-app")
	moves, _ := home.Moves("renamed-app")
	for i, m := range moves {
		if !strings.Contains(m.From, "e-renamed-app") || strings.Contains(m.To, "e-renamed-app") || !strings.Contains(m.To, "renamed-app") {
			t.Fatalf("move %d = %+v", i, m)
		}
		putFile(t, filepath.Join(m.From, "file"), m.From)
	}
	var said bytes.Buffer
	if err := store.MoveOld(&said, "renamed-app"); err != nil {
		t.Fatal(err)
	}
	for _, m := range moves {
		if read(t, filepath.Join(m.To, "file")) != m.From {
			t.Fatalf("%s not moved to %s", m.From, m.To)
		}
	}
	product, _ := home.Product("renamed-app")
	if product != moves[0].To {
		t.Fatalf("config moved to %s, not %s", moves[0].To, product)
	}
	said.Reset()
	if err := store.MoveOld(&said, "renamed-app"); err != nil || said.Len() != 0 {
		t.Fatalf("a second run: %v, said %q", err, said.String())
	}
}

// Once the config folder moved, the app's licenses, choice and trial note are copied back to the old folder for a rollback; its settings stay moved, and the copies never warn.
func TestTheAppsLicensesAreCopiedBackForARollback(t *testing.T) {
	olds(t)
	store.KeepBack("licenses", "license-active", "trial")
	moves, _ := home.Moves("rollback-app")
	putFile(t, filepath.Join(moves[0].From, "config.yaml"), "theme: nord\n")
	putFile(t, filepath.Join(moves[0].From, "licenses", "acme.license"), "{}\n")
	putFile(t, filepath.Join(moves[0].From, "trial"), "note\n")
	var said bytes.Buffer
	if err := store.MoveOld(&said, "rollback-app"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(moves[0].From, "licenses", "acme.license")) != "{}\n" || read(t, filepath.Join(moves[0].From, "trial")) != "note\n" {
		t.Fatal("the licenses are not back in the old folder")
	}
	if _, err := os.Stat(filepath.Join(moves[0].From, "config.yaml")); !os.IsNotExist(err) {
		t.Fatal("the settings were copied back")
	}
	said.Reset()
	if err := store.MoveOld(&said, "rollback-app"); err != nil || said.Len() != 0 {
		t.Fatalf("a second run after the copy back: %v, said %q", err, said.String())
	}
}

// A new folder that holds only a cut-short copy's .queue is no folder in the way: the old one still moves into it.
func TestACutShortCopyDoesNotStopTheMove(t *testing.T) {
	olds(t)
	moves, _ := home.Moves("cut-app")
	putFile(t, filepath.Join(moves[1].From, "token"), "abc\n")
	if err := os.MkdirAll(filepath.Join(moves[1].To, ".queue"), 0o700); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	if err := store.MoveOld(&said, "cut-app"); err != nil || read(t, filepath.Join(moves[1].To, "token")) != "abc\n" {
		t.Fatalf("%v, said %q", err, said.String())
	}
	if _, err := os.Stat(moves[1].From); !os.IsNotExist(err) {
		t.Fatal("the old folder stays")
	}
}

// wrapped is bare in the Resource form of the app id, as MoveOld leaves a config.yaml.
func wrapped(t *testing.T, bare, id string) string {
	t.Helper()
	b, err := configdoc.Wrap([]byte(bare), id)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A bare config.yaml with no old folder to move is moved into the Resource form once, by itself, and said; a second run leaves it.
func TestABareConfigMovesIntoTheResourceFormOnce(t *testing.T) {
	olds(t)
	moves, _ := home.Moves("bare-app")
	path := filepath.Join(moves[0].To, "config.yaml")
	putFile(t, path, "# mine\ntheme: nord\n")
	var said bytes.Buffer
	if err := store.MoveOld(&said, "bare-app"); err != nil || read(t, path) != wrapped(t, "# mine\ntheme: nord\n", "bare-app") || !strings.Contains(said.String(), "naywee/bare-app/config/v1") {
		t.Fatalf("%v, said %q:\n%s", err, said.String(), read(t, path))
	}
	said.Reset()
	if err := store.MoveOld(&said, "bare-app"); err != nil || said.Len() != 0 {
		t.Fatalf("a second run: %v, said %q", err, said.String())
	}
}

// A bare config.yaml of two documents is never wrapped by itself: it stays as it is, and the move says why.
func TestAConfigOfTwoDocumentsStaysBare(t *testing.T) {
	olds(t)
	moves, _ := home.Moves("two-docs-app")
	path := filepath.Join(moves[0].To, "config.yaml")
	putFile(t, path, "theme: nord\n---\ntheme: gruvbox\n")
	var said bytes.Buffer
	err := store.MoveOld(&said, "two-docs-app")
	if err == nil || !strings.Contains(err.Error(), "more than one YAML document") || read(t, path) != "theme: nord\n---\ntheme: gruvbox\n" {
		t.Fatalf("%v, said %q:\n%s", err, said.String(), read(t, path))
	}
}
