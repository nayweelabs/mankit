package postgres_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	embedded "github.com/fergusstrange/embedded-postgres"
	_ "github.com/jackc/pgx/v5/stdlib"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/testhome"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/internal/crash"
	"go.naywee.com/mankit/v5/store/postgres"
	"go.naywee.com/mankit/v5/store/storetest"
)

// The variables these tests read: a server of the tester's own, and where embedded PostgreSQL keeps the binaries it downloads.
const (
	urlVar   = "NW_MANKIT_TEST_POSTGRES_URL"
	cacheVar = "NW_MANKIT_TEST_POSTGRES_CACHE"
)

var (
	ctx = context.Background()
	// server is the URL of the PostgreSQL every test makes its own schema in; empty with noServer saying why.
	server   string
	noServer string
)

// TestMain finds a PostgreSQL: the tester's own at NW_MANKIT_TEST_POSTGRES_URL, else an embedded one it starts and stops; a process a test starts uses its parent's.
func TestMain(m *testing.M) {
	testhome.RunAround(func() int {
		if os.Getenv(roleVar) != "" {
			return m.Run()
		}
		if server = os.Getenv(urlVar); server != "" {
			return m.Run()
		}
		stop, err := startEmbedded()
		if err != nil {
			noServer = fmt.Sprintf("no PostgreSQL to test against: %s is not set and embedded PostgreSQL did not start: %v", urlVar, err)
			return m.Run()
		}
		defer stop()
		return m.Run()
	})
}

// startEmbedded starts a PostgreSQL of its own on a free port, its data in a temp folder and its downloaded binaries kept outside the repository.
func startEmbedded() (stop func(), err error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "mankit-postgres-*")
	if err != nil {
		return nil, err
	}
	cache := os.Getenv(cacheVar)
	if cache == "" {
		cache = filepath.Join(os.TempDir(), "mankit-embedded-postgres")
	}
	var log bytes.Buffer
	pg := embedded.NewDatabase(embedded.DefaultConfig().Port(uint32(port)).Logger(&log).CachePath(cache).
		RuntimePath(filepath.Join(dir, "run")).DataPath(filepath.Join(dir, "data")).BinariesPath(filepath.Join(dir, "bin")))
	if err := pg.Start(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("%w\n%s", err, log.String())
	}
	server = fmt.Sprintf("postgres://postgres:postgres@localhost:%d/postgres?sslmode=disable", port)
	return func() {
		if err := pg.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, "embedded PostgreSQL did not stop:", err)
		}
		os.RemoveAll(dir)
	}, nil
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// database is the URL of a new schema of this test's own, removed when it ends, so tests never see each other's things.
func database(t testing.TB) string {
	t.Helper()
	if server == "" {
		t.Fatal(noServer)
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "mankit_test_" + hex.EncodeToString(b)
	admin, err := sql.Open("pgx", server)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Errorf("the test's schema %s stays: %v", schema, err)
		}
		admin.Close()
	})
	u, err := url.Parse(server)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// app is an app with the PostgreSQL adapter on its list, its URL dsn, switched off when off holds it.
func app(t testing.TB, dsn string, off *bool) store.App {
	t.Helper()
	list := features.New([]features.Feature{postgres.Feature}, features.Store{
		Off: func() ([]string, error) {
			return map[bool][]string{true: {postgres.Feature.ID}}[off != nil && *off], nil
		},
		Keep: func(string, bool) error { return nil },
	}).WithLookup(func(name string) bool { return name == postgres.Key && dsn != "" })
	if err := postgres.Attach(list, func() string { return dsn }); err != nil {
		t.Fatal(err)
	}
	return store.App{ID: "postgrestest", Version: "1.0.0", Features: list, Log: io.Discard}
}

// served opens dir/served for a, each thing's turn in its own line, as an app serving a folder keeps them.
func served(t testing.TB, a store.App, dir string) *store.Scope {
	t.Helper()
	s, err := openServed(a, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func openServed(a store.App, dir string) (*store.Scope, error) {
	root := filepath.Join(dir, "served")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	return store.Served(a, root, func(thing store.Key) string {
		if thing == "" {
			return filepath.Join(root, ".queue", "root")
		}
		return filepath.Join(root, ".queue", "thing", string(thing))
	})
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

// rows counts what the database itself holds for the scopes, read past the store.
func rows(t testing.TB, dsn string) int {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM mankit_store_things").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPostgreSQLPassesTheConformanceSuite(t *testing.T) {
	storetest.Run(t, storetest.Harness{
		New: func(t *testing.T) func() *store.Scope {
			dir, dsn := t.TempDir(), database(t)
			a := app(t, dsn, nil)
			return func() *store.Scope { return served(t, a, dir) }
		},
		Crash: crash.After,
	})
}

// An own scope stands for Config and Data, which differ only in where their folder is.
func TestAnOwnScopePassesTheConformanceSuite(t *testing.T) {
	storetest.Run(t, storetest.Harness{
		New: func(t *testing.T) func() *store.Scope {
			dir, dsn := t.TempDir(), database(t)
			t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
			a := app(t, dsn, nil)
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

func TestOnTheThingsAreInTheDatabaseAndOffInFiles(t *testing.T) {
	dir, dsn := t.TempDir(), database(t)
	off := false
	a := app(t, dsn, &off)
	put(t, served(t, a, dir), "shop/a.yml", "in postgres")
	if n := rows(t, dsn); n != 1 {
		t.Fatalf("the database holds %d things, want 1", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "served", "shop")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was written in the served folder: %v", err)
	}
	off = true
	if got := state(t, served(t, a, dir)); len(got) != 0 {
		t.Fatalf("switched off, the scope is its files, yet holds %v", got)
	}
	off = false
	if got := state(t, served(t, a, dir)); !maps.Equal(got, map[string]string{"shop/a.yml": "in postgres"}) {
		t.Fatalf("switched on again, the scope holds %v", got)
	}
}

// A change stopped after some of its writes leaves no row of them in the database and the revision where it was.
func TestACommitIsAllOrNothingInTheDatabase(t *testing.T) {
	dir, dsn := t.TempDir(), database(t)
	s := served(t, app(t, dsn, nil), dir)
	put(t, s, "shop/a.yml", "a")
	r0, err := s.Revision()
	if err != nil {
		t.Fatal(err)
	}
	fired := crash.After(2)
	err = s.Change(ctx, "shop", "three writes", func(tx store.Tx) error {
		for _, k := range []store.Key{"shop/a.yml", "shop/b.yml", "shop/c/d.yml"} {
			if err := tx.Put(k, []byte("half"), store.Anything()); err != nil {
				return err
			}
		}
		return nil
	})
	if !fired() || !errors.Is(err, crash.Err) {
		t.Fatalf("the change was not stopped after its second write: %v", err)
	}
	if n := rows(t, dsn); n != 1 {
		t.Fatalf("the database holds %d things after a change stopped half way, want the 1 before", n)
	}
	if got := state(t, s); !maps.Equal(got, map[string]string{"shop/a.yml": "a"}) {
		t.Fatalf("the scope holds %v", got)
	}
	if r1, _ := s.Revision(); r1 != r0 {
		t.Fatalf("a change never kept moved the revision: %s to %s", r0, r1)
	}
}

func TestOnWithoutItsURLItRefusesAndNeverFallsBackToFiles(t *testing.T) {
	_, err := openServed(app(t, "", nil), t.TempDir())
	var nv *features.NeedsValues
	if !errors.As(err, &nv) || nv.ID != postgres.Feature.ID {
		t.Fatalf("on without its URL: %v, want feature_needs_values naming %s", err, postgres.Feature.ID)
	}
}

func TestADatabaseThatCannotBeReachedIsRefusedWithoutItsPassword(t *testing.T) {
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	const password = "s3cret-Pa55"
	dsn := fmt.Sprintf("postgres://alice:%s@localhost:%d/db?sslmode=disable&connect_timeout=2", password, port)
	s, err := openServed(app(t, dsn, nil), t.TempDir())
	if err == nil {
		s.Close()
		t.Fatal("a scope opened though its database cannot be reached")
	}
	if strings.Contains(err.Error(), password) {
		t.Fatalf("the refusal shows the password: %v", err)
	}
	if !strings.Contains(err.Error(), "alice:xxxxx@localhost") {
		t.Fatalf("the refusal does not name the database: %v", err)
	}
}

func TestRedactedHidesThePasswordWhereverTheURLHoldsIt(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://alice:p%40ss@db:5432/app?sslmode=require": "postgres://alice:xxxxx@db:5432/app?sslmode=require",
		"postgres://db/app?user=alice&password=pass":          "postgres://db/app?password=xxxxx&user=alice",
		"postgres://alice@db/app":                             "postgres://alice@db/app",
		"host=db password=pass":                               "(a URL that cannot be read)",
	} {
		if got := postgres.Redacted(in); got != want {
			t.Errorf("Redacted(%q) = %q, want %q", in, got, want)
		}
	}
}

// The steps of the tests that run this test binary again as another process.
const (
	roleVar  = "NW_MANKIT_TEST_POSTGRES_ROLE"
	dirVar   = "NW_MANKIT_TEST_POSTGRES_DIR"
	dsnVar   = "NW_MANKIT_TEST_POSTGRES_DSN"
	adds     = 25
	cutShort = 3
)

// TestProcess is one process of the tests below, which start it with roleVar set; alone it does nothing.
func TestProcess(t *testing.T) {
	role := os.Getenv(roleVar)
	if role == "" {
		return
	}
	s := served(t, app(t, os.Getenv(dsnVar), nil), os.Getenv(dirVar))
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

// process starts this test binary as another process running TestProcess in role, on the scope in dir kept in dsn.
func process(t *testing.T, role, dir, dsn string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), roleVar+"="+role, dirVar+"="+dir, dsnVar+"="+dsn)
	return cmd
}

func TestChangesFromTwoProcessesAreAllKept(t *testing.T) {
	dir, dsn := t.TempDir(), database(t)
	s := served(t, app(t, dsn, nil), dir)
	put(t, s, "count/n", "0")
	var wg sync.WaitGroup
	outs := make([][]byte, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], errs[i] = process(t, "add", dir, dsn).CombinedOutput()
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

// Scopes opening at once, each on its own connections, in a database with no tables yet, all open.
func TestScopesOpeningAtOnceInANewDatabaseAllOpen(t *testing.T) {
	dsn := database(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := openServed(app(t, dsn, nil), t.TempDir())
			if err == nil {
				s.Close()
			}
			errs[i] = err
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
}

func TestAChangeCutShortByAKilledProcessLeavesNothing(t *testing.T) {
	dir, dsn := t.TempDir(), database(t)
	s := served(t, app(t, dsn, nil), dir)
	put(t, s, "shop/a.yml", "a")
	before := state(t, s)
	r0, err := s.Revision()
	if err != nil {
		t.Fatal(err)
	}
	out, err := process(t, "cut", dir, dsn).CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != cutShort {
		t.Fatalf("the process ended with %v, want killed with %d\n%s", err, cutShort, out)
	}
	next := served(t, app(t, dsn, nil), dir)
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
