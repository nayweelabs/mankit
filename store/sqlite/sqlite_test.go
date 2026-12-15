package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/testhome"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/internal/crash"
	"go.naywee.com/mankit/v5/store/sqlite"
	"go.naywee.com/mankit/v5/store/storetest"
)

func TestMain(m *testing.M) { testhome.Run(m) }

var ctx = context.Background()

// app is an app with the SQLite adapter on its list, switched off when off holds it, and closed further by closers.
func app(t testing.TB, off *bool, closers ...features.Closer) store.App {
	t.Helper()
	list := features.New([]features.Feature{sqlite.Feature}, features.Store{
		Off:  func() ([]string, error) { return map[bool][]string{true: {sqlite.Feature.ID}}[off != nil && *off], nil },
		Keep: func(string, bool) error { return nil },
	}, closers...)
	if err := sqlite.Attach(list); err != nil {
		t.Fatal(err)
	}
	return store.App{ID: "sqlitetest", Version: "1.0.0", Features: list, Log: io.Discard}
}

// fresh is a temporary folder that is also this test's data folder, so the database is the test's own.
func fresh(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	return dir
}

// served opens dir/served for a, each thing's turn in its own line, as e-designer keeps them.
func served(t testing.TB, a store.App, dir string) *store.Scope {
	t.Helper()
	root := filepath.Join(dir, "served")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := store.Served(a, root, func(thing store.Key) string {
		if thing == "" {
			return filepath.Join(root, ".queue", "root")
		}
		return filepath.Join(root, ".queue", "thing", string(thing))
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func put(t testing.TB, s *store.Scope, k, body string) {
	t.Helper()
	kk, err := store.ParseKey(k)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Change(ctx, "", "put "+k, func(tx store.Tx) error { return tx.Put(kk, []byte(body), store.Anything()) }); err != nil {
		t.Fatalf("put %s: %v", k, err)
	}
}

func state(t testing.TB, s *store.Scope) map[string]string {
	t.Helper()
	keys, err := s.List("")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, k := range keys {
		item, _, err := s.Get(k)
		if err != nil {
			t.Fatal(err)
		}
		out[string(k)] = string(item.Body)
	}
	return out
}

func TestSQLitePassesTheConformanceSuite(t *testing.T) {
	storetest.Run(t, storetest.Harness{
		New: func(t *testing.T) func() *store.Scope {
			dir := fresh(t)
			a := app(t, nil)
			return func() *store.Scope { return served(t, a, dir) }
		},
		Crash: crash.After,
	})
}

// An own scope stands for Config and Data, which differ only in where their folder is.
func TestAnOwnScopePassesTheConformanceSuite(t *testing.T) {
	storetest.Run(t, storetest.Harness{
		New: func(t *testing.T) func() *store.Scope {
			fresh(t)
			a := app(t, nil)
			return func() *store.Scope {
				s, err := store.Data(a)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.Close() })
				return s
			}
		},
		Crash: crash.After,
	})
}

func TestOnTheThingsAreInTheDatabase(t *testing.T) {
	dir := fresh(t)
	a := app(t, nil)
	put(t, served(t, a, dir), "shop/a.yml", "in sqlite")
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the database %s: %v", file, err)
	}
	if info, err := os.Stat(filepath.Dir(file)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the database's folder is %v, %v; want this user's alone", info.Mode().Perm(), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "served", "shop")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was written in the served folder: %v", err)
	}
}

// A data folder whose path holds a ? or a # still keeps the database at File, not at a path cut short there.
func TestADataPathWithURLSignsKeepsTheDatabaseAtFile(t *testing.T) {
	dir := fresh(t)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "da?ta #1%20"))
	a := app(t, nil)
	put(t, served(t, a, dir), "shop/a.yml", "in sqlite")
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the database %s: %v", file, err)
	}
	if got := state(t, served(t, a, dir)); got["shop/a.yml"] != "in sqlite" {
		t.Fatalf("opened again, the scope holds %v", got)
	}
}

func TestClosedItStillReadsItsDatabaseAndRefusesEveryWrite(t *testing.T) {
	closedBy := func(by string) features.Closer {
		return features.Closer{By: by, Closed: func() ([]string, error) { return []string{sqlite.Feature.ID}, nil }}
	}
	for _, c := range []struct {
		name    string
		off     bool
		closers []features.Closer
		reason  string
	}{
		{"switched off", true, nil, features.ReasonOff},
		{"unlicensed", false, []features.Closer{closedBy(features.License)}, features.ReasonLocked},
		{"off on this machine", false, []features.Closer{closedBy(features.Env)}, features.ReasonEnvOff},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := fresh(t)
			put(t, served(t, app(t, nil), dir), "shop/a.yml", "in sqlite")
			s := served(t, app(t, &c.off, c.closers...), dir)
			want := map[string]string{"shop/a.yml": "in sqlite"}
			if got := state(t, s); !maps.Equal(got, want) {
				t.Fatalf("closed, the scope reads %v, want its database's %v", got, want)
			}
			// One thing is there already and one is new, which takes the folder's turn first.
			for thing, k := range map[store.Key]store.Key{"shop": "shop/b.yml", "till": "till/c.yml"} {
				err := s.Change(ctx, thing, "put", func(tx store.Tx) error { return tx.Put(k, []byte("x"), store.Anything()) })
				var p *problem.Problem
				if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != c.reason || !strings.Contains(p.Detail, sqlite.Feature.ID) {
					t.Fatalf("put %s: err = %v, want refused as %s naming %s", k, err, c.reason, sqlite.Feature.ID)
				}
			}
			for _, thing := range []string{"shop", "till"} {
				if _, err := os.Stat(filepath.Join(dir, "served", thing)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("%s was written to files: %v", thing, err)
				}
			}
			if got := state(t, served(t, app(t, nil), dir)); !maps.Equal(got, want) {
				t.Fatalf("on again, the scope holds %v, want %v", got, want)
			}
		})
	}
}

// Closed, opening a scope the database never held only reads: no revision row and no thing is added.
func TestClosedANewScopeAddsNothingToTheDatabase(t *testing.T) {
	dir := fresh(t)
	a := app(t, nil)
	put(t, served(t, a, dir), "shop/a.yml", "in sqlite")
	off := true
	s := served(t, app(t, &off), filepath.Join(dir, "new"))
	if got := state(t, s); len(got) != 0 {
		t.Fatalf("a new scope reads %v, want nothing", got)
	}
	if err := s.Change(ctx, "shop", "put", func(tx store.Tx) error { return tx.Put("shop/b.yml", []byte("x"), store.Anything()) }); err == nil {
		t.Fatal("closed, a write was kept")
	}
	s.Close()
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for table, want := range map[string]int{"mankit_store_revisions": 1, "mankit_store_things": 1} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Fatalf("%s holds %d rows, %v; want %d, the one scope switched on", table, n, err, want)
		}
	}
}

func TestOffBeforeItsDatabaseIsMadeTheAppKeepsFiles(t *testing.T) {
	dir := fresh(t)
	off := true
	a := app(t, &off)
	put(t, served(t, a, dir), "shop/a.yml", "in a file")
	if body, err := os.ReadFile(filepath.Join(dir, "served", "shop", "a.yml")); err != nil || string(body) != "in a file" {
		t.Fatalf("the file holds %q, %v", body, err)
	}
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("switched off, a database was made: %v", err)
	}
}

// A database folder others could read is made this user's alone, and said on the app's log as a files scope says it.
func TestOpenSaysWhatItMadePrivate(t *testing.T) {
	dir := fresh(t)
	a := app(t, nil)
	var log strings.Builder
	a.Log = &log
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	served(t, a, dir)
	if !strings.Contains(log.String(), filepath.Dir(file)+" was open to other users") {
		t.Fatalf("the log says %q, want the folder made private", log.String())
	}
}

// A link where the database is kept is never followed: closed, the scope is refused as not_owned, never read through the link.
func TestClosedALinkAtTheDatabaseIsRefused(t *testing.T) {
	dir := fresh(t)
	off := true
	a := app(t, &off)
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere.sqlite"), file); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "served")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := store.Served(a, root, func(store.Key) string { return filepath.Join(root, ".queue") })
	if err == nil {
		s.Close()
		t.Fatal("a scope opened through a link at the database")
	}
	var p *problem.Problem
	if !errors.As(err, &p) || p.Reason != store.ReasonNotOwned {
		t.Fatalf("err = %v, want refused as %s", err, store.ReasonNotOwned)
	}
}

func TestOnButUnusableItRefusesAndNeverFallsBackToFiles(t *testing.T) {
	dir := fresh(t)
	a := app(t, nil)
	file, err := sqlite.File(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The database's folder is a file, so no database can be made in it.
	if err := os.MkdirAll(filepath.Dir(filepath.Dir(file)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(file), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "served")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := store.Served(a, root, func(store.Key) string { return filepath.Join(root, ".queue") })
	if err == nil {
		s.Close()
		t.Fatal("a scope opened though its database cannot be made")
	}
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeFailed {
		t.Fatalf("err = %v, want the store's failed Problem", err)
	}
}

// The steps of the tests that run this test binary again as another process.
const (
	roleVar  = "SQLITE_TEST_ROLE"
	dirVar   = "SQLITE_TEST_DIR"
	adds     = 25
	cutShort = 3
)

// TestProcess is one process of the tests below, which start it with roleVar set; alone it does nothing.
func TestProcess(t *testing.T) {
	role := os.Getenv(roleVar)
	if role == "" {
		return
	}
	s := served(t, app(t, nil), os.Getenv(dirVar))
	switch role {
	case "add":
		for range adds {
			if err := s.Change(ctx, "count", "add one", func(tx store.Tx) error {
				item, _, err := tx.Get("count/n")
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(string(item.Body))
				if err != nil {
					return err
				}
				return tx.Put("count/n", []byte(strconv.Itoa(n+1)), store.Holds(item.Sum))
			}); err != nil {
				t.Fatal(err)
			}
		}
	case "cut":
		// Killed after the second of three writes, inside its open transaction.
		crash.Exit(2, func() { os.Exit(cutShort) })
		_ = s.Change(ctx, "shop", "three writes", func(tx store.Tx) error {
			for _, k := range []store.Key{"shop/a.yml", "shop/b.yml", "shop/c/d.yml"} {
				if err := tx.Put(k, []byte("cut short"), store.Anything()); err != nil {
					return err
				}
			}
			return nil
		})
		t.Fatal("the change was not cut short")
	default:
		t.Fatalf("%s %q is no step", roleVar, role)
	}
}

// process starts this test binary as another process running TestProcess in role, on the scope in dir.
func process(t *testing.T, role, dir string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), roleVar+"="+role, dirVar+"="+dir)
	return cmd
}

func TestChangesFromTwoProcessesAreAllKept(t *testing.T) {
	dir := fresh(t)
	s := served(t, app(t, nil), dir)
	put(t, s, "count/n", "0")
	var wg sync.WaitGroup
	outs := make([][]byte, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], errs[i] = process(t, "add", dir).CombinedOutput()
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("process %d: %v\n%s", i, err, outs[i])
		}
	}
	if got := state(t, s)["count/n"]; got != strconv.Itoa(2*adds) {
		t.Fatalf("count is %s, want %d", got, 2*adds)
	}
}

func TestAChangeCutShortByAKilledProcessLeavesNothing(t *testing.T) {
	dir := fresh(t)
	s := served(t, app(t, nil), dir)
	put(t, s, "shop/a.yml", "a")
	before := state(t, s)
	r0, err := s.Revision()
	if err != nil {
		t.Fatal(err)
	}
	out, err := process(t, "cut", dir).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != cutShort {
		t.Fatalf("the process ended with %v, want killed with %d\n%s", err, cutShort, out)
	}
	next := served(t, app(t, nil), dir)
	if got := state(t, next); !maps.Equal(got, before) {
		t.Fatalf("after the kill the scope holds %v, want all before: %v", got, before)
	}
	if r1, _ := next.Revision(); r1 != r0 {
		t.Fatalf("a change never kept moved the revision: %s to %s", r0, r1)
	}
	if left, err := next.Unfinished(""); err != nil || len(left) != 0 {
		t.Fatalf("unfinished after the kill: %v, %v", left, err)
	}
	put(t, next, "shop/b.yml", "after")
	if got := fmt.Sprint(state(t, next)); got != "map[shop/a.yml:a shop/b.yml:after]" {
		t.Fatalf("the change after the kill left %s", got)
	}
}
