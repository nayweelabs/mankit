package store_test

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/home"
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
	wantLogs := filepath.Join(os.Getenv("XDG_STATE_HOME"), "elderlygate", "acme")
	if runtime.GOOS == "darwin" {
		wantLogs = filepath.Join(h, "Library", "Logs", "elderlygate", "acme")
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

// A folder already in its new place is never written over: the old one stays as it was, and nothing is said.
func TestMoveOldKeepsAFolderAlreadyInItsNewPlace(t *testing.T) {
	olds(t)
	moves, _ := home.Moves("acme")
	putFile(t, filepath.Join(moves[0].From, "config.yaml"), "theme: nord\n")
	putFile(t, filepath.Join(moves[0].To, "config.yaml"), "theme: gruvbox\n")
	var said bytes.Buffer
	if err := store.MoveOld(&said, "acme"); err != nil || said.Len() != 0 {
		t.Fatalf("%v, said %q", err, said.String())
	}
	if read(t, filepath.Join(moves[0].To, "config.yaml")) != "theme: gruvbox\n" || read(t, filepath.Join(moves[0].From, "config.yaml")) != "theme: nord\n" {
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
	if err != nil || read(t, path) != "theme: nord\n" || read(t, filepath.Join(moves[1].To, "servers", "token")) != "abc\n" {
		t.Fatalf("after home.File: %q, %v", path, err)
	}
	if !strings.Contains(said.String(), "moved "+moves[0].From+" to "+moves[0].To) {
		t.Fatalf("the move is not said on stderr: %q", said.String())
	}
	putFile(t, filepath.Join(moves[0].From, "config.yaml"), "theme: gruvbox\n")
	if _, err := home.ProductData(id); err != nil || read(t, filepath.Join(moves[0].From, "config.yaml")) != "theme: gruvbox\n" {
		t.Fatal("a second ask moved again")
	}
}
