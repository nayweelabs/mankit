//go:build mongodb

package mongostore_test

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/internal/crash"
	"go.naywee.com/mankit/v5/store/mongostore"
	"go.naywee.com/mankit/v5/store/storetest"
)

func TestMongoDBPassesTheConformanceSuite(t *testing.T) {
	storetest.Run(t, storetest.Harness{
		New: func(t *testing.T) func() *store.Scope {
			dir := t.TempDir()
			a := app(t, testURL, false)
			return func() *store.Scope { return mustServe(t, a, dir, filepath.Join(dir, ".queue")) }
		},
		Crash: crash.After,
	})
}

// Off before the replica set holds the scope, the feature changes nothing: the scope is kept in files.
func TestOffBeforeTheScopeIsKeptThereKeepsFiles(t *testing.T) {
	dir := t.TempDir()
	s := mustServe(t, app(t, testURL, true), dir, filepath.Join(dir, ".queue"))
	if err := put(s, key(t, "shop/a.yml"), "a", store.Absent()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "shop", "a.yml")); err != nil || string(got) != "a" {
		t.Fatalf("the file holds %q, %v; want a, kept in files", got, err)
	}
}

// Closed, a scope the replica set holds is still read there and every write is refused naming the feature: nothing goes to files instead.
func TestClosedItStillReadsTheReplicaSetAndRefusesEveryWrite(t *testing.T) {
	closedBy := func(by string) features.Closer {
		return features.Closer{By: by, Closed: func() ([]string, error) { return []string{mongostore.Feature.ID}, nil }}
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
			dir := t.TempDir()
			if err := put(mustServe(t, app(t, testURL, false), dir, filepath.Join(dir, ".queue")), key(t, "shop/a.yml"), "in mongodb", store.Absent()); err != nil {
				t.Fatal(err)
			}
			s := mustServe(t, app(t, testURL, c.off, c.closers...), dir, filepath.Join(dir, ".queue"))
			want := map[string]string{"shop/a.yml": "in mongodb"}
			if got := state(t, s); !maps.Equal(got, want) {
				t.Fatalf("closed, the scope reads %v, want the replica set's %v", got, want)
			}
			for _, k := range []string{"shop/b.yml", "till/c.yml"} {
				err := put(s, key(t, k), "x", store.Anything())
				var p *problem.Problem
				if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != c.reason || !strings.Contains(p.Detail, mongostore.Feature.ID) {
					t.Fatalf("put %s: err = %v, want refused as %s naming %s", k, err, c.reason, mongostore.Feature.ID)
				}
			}
			for _, thing := range []string{"shop", "till"} {
				if _, err := os.Stat(filepath.Join(dir, thing)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("%s was written to files: %v", thing, err)
				}
			}
		})
	}
}

// Off while the server cannot be asked whether it holds the scope, the scope is refused: it may be kept there, so files are never used instead.
// Two machines share one database, each with its own turns: a lost update can only come from the database, and none does.
func TestTwoMachinesLoseNoUpdate(t *testing.T) {
	dir := t.TempDir()
	a := app(t, testURL, false)
	views := []*store.Scope{mustServe(t, a, dir, filepath.Join(dir, ".queue-a")), mustServe(t, a, dir, filepath.Join(dir, ".queue-b"))}
	k := key(t, "count/n")
	if err := put(views[0], k, "0", store.Absent()); err != nil {
		t.Fatal(err)
	}
	const each = 15
	var wg sync.WaitGroup
	errs := make(chan error, each*len(views))
	refused := make(chan struct{}, 1000)
	for _, s := range views {
		for range each {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					err := s.Change(ctx, "count", "add one", func(tx store.Tx) error {
						item, _, err := tx.Get(k)
						if err != nil {
							return err
						}
						n, err := strconv.Atoi(string(item.Body))
						if err != nil {
							return err
						}
						return tx.Put(k, []byte(strconv.Itoa(n+1)), store.Holds(item.Sum))
					})
					// The other machine's change came between the read and the commit: read again and try again, as a writer does.
					if reason(err) == store.ReasonChanged {
						refused <- struct{}{}
						continue
					}
					errs <- err
					return
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := state(t, views[0])["count/n"]; got != strconv.Itoa(each*len(views)) {
		t.Fatalf("count is %s, want %d", got, each*len(views))
	}
	t.Logf("%d changes were refused as changed and tried again", len(refused))
}

// A Want met when the change staged its write but not when it commits is refused as changed, and nothing of the change is kept.
func TestAChangeMeetingAnotherMachinesIsAllOrNothing(t *testing.T) {
	dir := t.TempDir()
	a := app(t, testURL, false)
	here := mustServe(t, a, dir, filepath.Join(dir, ".queue-a"))
	there := mustServe(t, a, dir, filepath.Join(dir, ".queue-b"))
	for k, v := range map[string]string{"shop/a.yml": "a", "shop/b.yml": "b"} {
		if err := put(here, key(t, k), v, store.Absent()); err != nil {
			t.Fatal(err)
		}
	}
	err := here.Change(ctx, "shop", "three writes", func(tx store.Tx) error {
		if err := tx.Put(key(t, "shop/new/c.yml"), []byte("c"), store.Absent()); err != nil {
			return err
		}
		if err := tx.Remove(key(t, "shop/b.yml"), store.Anything()); err != nil {
			return err
		}
		if err := tx.Put(key(t, "shop/a.yml"), []byte("a2"), store.Holds(store.SumOf([]byte("a")))); err != nil {
			return err
		}
		// The other machine writes a.yml once this change has read it, before it commits.
		return put(there, key(t, "shop/a.yml"), "theirs", store.Anything())
	})
	if reason(err) != store.ReasonChanged {
		t.Fatalf("err = %v, want refused as changed", err)
	}
	want := map[string]string{"shop/a.yml": "theirs", "shop/b.yml": "b"}
	if got := state(t, here); !maps.Equal(got, want) {
		t.Fatalf("after the refused change %v, want %v", got, want)
	}
}

// A process killed half way through its commit leaves nothing of its change: the next process finds it all before, nothing unfinished, and its own change goes through.
func TestAProcessKilledHalfWayLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	a := app(t, testURL, false)
	s := mustServe(t, a, dir, filepath.Join(dir, ".queue"))
	before := map[string]string{"shop/a.yml": "a", "shop/b.yml": "b"}
	for k, v := range before {
		if err := put(s, key(t, k), v, store.Absent()); err != nil {
			t.Fatal(err)
		}
	}
	child := exec.Command(os.Args[0], "-test.run=^TestChild$", "-test.v")
	child.Env = append(os.Environ(), childVar+"=cut-short", dirVar+"="+dir)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("the child was not stopped dead: %v\n%s", err, out)
	}
	if got := state(t, s); !maps.Equal(got, before) {
		t.Fatalf("after the kill %v, want all before %v", got, before)
	}
	if left, err := s.Unfinished(""); err != nil || len(left) != 0 {
		t.Fatalf("unfinished after the kill: %v, %v", left, err)
	}
	start := time.Now()
	if err := put(s, key(t, "shop/a.yml"), "after", store.Holds(store.SumOf([]byte("a")))); err != nil {
		t.Fatalf("the next change after the kill: %v", err)
	}
	t.Logf("the next change to the same thing went through %s after the kill", time.Since(start).Round(time.Millisecond))
	if got := state(t, s)["shop/a.yml"]; got != "after" {
		t.Fatalf("a.yml is %q, want after", got)
	}
}

// Processes on one machine take turns: every change each makes is kept.
func TestTwoProcessesKeepEveryChange(t *testing.T) {
	dir := t.TempDir()
	s := mustServe(t, app(t, testURL, false), dir, filepath.Join(dir, ".queue"))
	if err := put(s, key(t, "count/n"), "0", store.Absent()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	outs := make([][]byte, 2)
	errs := make([]error, 2)
	for i := range outs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			child := exec.Command(os.Args[0], "-test.run=^TestChild$", "-test.v")
			child.Env = append(os.Environ(), childVar+"=count", dirVar+"="+dir)
			outs[i], errs[i] = child.CombinedOutput()
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("child %d: %v\n%s", i, err, outs[i])
		}
	}
	if got := state(t, s)["count/n"]; got != strconv.Itoa(2*childCount) {
		t.Fatalf("count is %s, want %d", got, 2*childCount)
	}
}

// The variables that tell a child process its role and its folder.
const (
	childVar = "NW_MANKIT_TEST_MONGOSTORE_CHILD"
	dirVar   = "NW_MANKIT_TEST_MONGOSTORE_DIR"
)

// childCount is how many changes each counting child makes.
const childCount = 10

// TestChild is the other process of the tests above, which start it with childVar set; alone it does nothing.
func TestChild(t *testing.T) {
	role := os.Getenv(childVar)
	if role == "" {
		return
	}
	dir := os.Getenv(dirVar)
	s := mustServe(t, app(t, testURL, false), dir, filepath.Join(dir, ".queue"))
	switch role {
	case "cut-short":
		crash.Exit(2, func() { os.Exit(3) })
		err := s.Change(ctx, "shop", "three writes", func(tx store.Tx) error {
			for _, k := range []string{"shop/a.yml", "shop/b.yml", "shop/c/d.yml"} {
				if err := tx.Put(key(t, k), []byte("cut short"), store.Anything()); err != nil {
					return err
				}
			}
			return nil
		})
		t.Fatalf("the change was not stopped: %v", err)
	case "count":
		k := key(t, "count/n")
		for range childCount {
			err := s.Change(ctx, "count", "add one", func(tx store.Tx) error {
				item, _, err := tx.Get(k)
				if err != nil {
					return err
				}
				n, err := strconv.Atoi(string(item.Body))
				if err != nil {
					return err
				}
				return tx.Put(k, []byte(strconv.Itoa(n+1)), store.Holds(item.Sum))
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	default:
		t.Fatalf("no role %q", role)
	}
}
