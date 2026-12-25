package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/store"
)

// Who made each change is kept in every turn it held, with what it left at each key, so a server names the writer of a change it did not make itself.

// putAs puts body at key, a key under shop, in shop's turn, as who.
func putAs(t *testing.T, s *store.Scope, who actor.Actor, key store.Key, body string) {
	t.Helper()
	c := ctx
	if who.Name != "" {
		c = actor.With(ctx, who)
	}
	if err := s.Change(c, "shop", "write "+string(key), func(tx store.Tx) error {
		return tx.Put(key, []byte(body), store.Anything())
	}); err != nil {
		t.Fatal(err)
	}
}

var (
	carol = actor.Actor{Name: "carol", Source: actor.FromHeader}
	dave  = actor.Actor{Name: "dave", Source: actor.FromEnv}
)

func changesFile(dir string) string {
	return filepath.Join(lines(filepath.Join(dir, "served"))("shop"), ".queue", ".changes.json")
}

func TestAChangeLeavesWhoMadeItInEachTurnItHeld(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	putAs(t, s, carol, "shop/order-1.yml", "total: 3\n")
	for _, thing := range []store.Key{"", "shop"} {
		if who, ok, err := s.WhoLeft(thing, "shop/order-1.yml", store.SumOf([]byte("total: 3\n"))); err != nil || !ok || who != carol {
			t.Fatalf("turn %q: %+v, %v, %v", thing, who, ok, err)
		}
	}
	raw, err := os.ReadFile(changesFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v5/store-changes.schema.json", raw); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
}

func TestWithoutAnActorInTheContextTheChangeIsTheProcesss(t *testing.T) {
	s := served(t, fresh(t))
	putAs(t, s, actor.Actor{}, "shop/order-1.yml", "total: 3\n")
	if who, ok, err := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 3\n"))); err != nil || !ok || who != actor.Who() {
		t.Fatalf("%+v, %v, %v; want %+v", who, ok, err, actor.Who())
	}
}

// Two writers of one key close together: each is matched by the bytes it left, so neither is taken for the other.
func TestTwoWritersOfOneKeyAreToldApartByWhatTheyLeft(t *testing.T) {
	s := served(t, fresh(t))
	putAs(t, s, carol, "shop/order-1.yml", "total: 3\n")
	putAs(t, s, dave, "shop/order-1.yml", "total: 4\n")
	for body, want := range map[string]actor.Actor{"total: 3\n": carol, "total: 4\n": dave} {
		if who, ok, err := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte(body))); err != nil || !ok || who != want {
			t.Fatalf("%q: %+v, %v, %v; want %+v", body, who, ok, err, want)
		}
	}
	if _, ok, _ := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 5\n"))); ok {
		t.Fatal("bytes no change left are named")
	}
}

func TestTheSameBytesTwiceAreTheNewerWriters(t *testing.T) {
	s := served(t, fresh(t))
	putAs(t, s, carol, "shop/order-1.yml", "total: 3\n")
	putAs(t, s, dave, "shop/order-1.yml", "total: 3\n")
	if who, _, _ := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 3\n"))); who != dave {
		t.Fatalf("%+v, want dave", who)
	}
}

func TestAKeyTakenAwayIsMatchedByAnEmptySum(t *testing.T) {
	s := served(t, fresh(t))
	putAs(t, s, carol, "shop/order-1.yml", "total: 3\n")
	if err := s.Change(actor.With(ctx, dave), "shop", "remove the order", func(tx store.Tx) error {
		return tx.Remove("shop/order-1.yml", store.Anything())
	}); err != nil {
		t.Fatal(err)
	}
	if who, ok, err := s.WhoLeft("shop", "shop/order-1.yml", ""); err != nil || !ok || who != dave {
		t.Fatalf("%+v, %v, %v; want dave", who, ok, err)
	}
}

func TestTheLogKeepsTheLast32Changes(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	for i := range 33 {
		putAs(t, s, dave, "shop/order-1.yml", fmt.Sprintf("total: %d\n", i))
	}
	raw, err := os.ReadFile(changesFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Spec struct{ Changes []json.RawMessage }
	}
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Spec.Changes) != 32 {
		t.Fatalf("%d changes kept, %v", len(f.Spec.Changes), err)
	}
	if _, ok, _ := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 0\n"))); ok {
		t.Fatal("the oldest change was not dropped")
	}
	if _, ok, _ := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 32\n"))); !ok {
		t.Fatal("the newest change is not kept")
	}
}

func TestNoChangeYetNamesNobody(t *testing.T) {
	s := served(t, fresh(t))
	if _, ok, err := s.WhoLeft("shop", "shop/order-1.yml", ""); ok || err != nil {
		t.Fatalf("%v, %v", ok, err)
	}
}

// A turn folder inside a project git tracks, as a design's .designer/ is: the change log never shows in git status, as the queue's own .gitignore holds it.
func TestTheChangeLogNeverShowsInGitStatus(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := fresh(t)
	s := served(t, dir)
	// The served folder is the project, so the data folder the test keeps beside it is not in it.
	project := filepath.Join(dir, "served")
	gitIn := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", project}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	gitIn("init", "-q")
	putAs(t, s, carol, "shop/order-1.yml", "total: 3\n")
	if _, err := os.Stat(changesFile(dir)); err != nil {
		t.Fatalf("no change log: %v", err)
	}
	if status := strings.TrimSpace(gitIn("status", "--porcelain", "--untracked-files=all")); status != "?? shop/order-1.yml" {
		t.Fatalf("git status shows more than the order:\n%s", status)
	}
}

// Who makes a change is written before the change, so a reader that sees the new bytes always finds their writer.
func TestAReaderThatSeesAChangeAlwaysFindsWhoMadeIt(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	putAs(t, s, dave, "shop/order-1.yml", "total: 0\n")
	path := filepath.Join(dir, "served", "shop", "order-1.yml")
	stop := make(chan struct{})
	missed := make(chan string, 1)
	go func() {
		defer close(missed)
		for {
			select {
			case <-stop:
				return
			default:
			}
			body, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			if _, ok, err := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf(body)); err == nil && !ok {
				missed <- string(body)
				return
			}
		}
	}()
	for i := 1; i <= 20; i++ {
		putAs(t, s, dave, "shop/order-1.yml", fmt.Sprintf("total: %d\n", i))
	}
	close(stop)
	if body, ok := <-missed; ok {
		t.Fatalf("a reader saw %q with nobody named for it", body)
	}
}

// A change that is not made leaves no name behind.
func TestAChangeThatFailsLeavesNoName(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	putAs(t, s, dave, "shop/order-0.yml", "total: 0\n")
	err := s.Change(actor.With(ctx, carol), "shop", "add an order", func(tx store.Tx) error {
		if err := tx.Put("shop/order-1.yml", []byte("total: 3\n"), store.Absent()); err != nil {
			return err
		}
		// Another writer, outside the store, puts the file there first, so the change is refused at commit.
		return os.WriteFile(filepath.Join(dir, "served", "shop", "order-1.yml"), []byte("by hand\n"), 0o600)
	})
	if err == nil {
		t.Fatal("the change was made over another writer's file")
	}
	if _, ok, _ := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 3\n"))); ok {
		t.Fatal("the change that was not made still names carol")
	}
	if who, ok, _ := s.WhoLeft("shop", "shop/order-0.yml", store.SumOf([]byte("total: 0\n"))); !ok || who != dave {
		t.Fatalf("the change before it lost its name: %+v, %v", who, ok)
	}
}

// A change that writes one key twice is made as its last write alone: stopped after any of its writes, the disk never holds the middle version, which no change in the log names.
func TestAKeyWrittenTwiceInOneChangeNeverShowsItsMiddleVersion(t *testing.T) {
	const middle, last = "total: 3\n", "total: 4\n"
	for n := 1; ; n++ {
		dir := fresh(t)
		s := served(t, dir)
		putAs(t, s, actor.Actor{}, "shop/order-1.yml", "total: 2\n")
		fired := store.CrashAfter(n)
		_ = s.Change(actor.With(ctx, carol), "shop", "write twice", func(tx store.Tx) error {
			if err := tx.Put("shop/order-1.yml", []byte(middle), store.Anything()); err != nil {
				return err
			}
			if err := tx.Put("shop/order-2.yml", []byte("total: 1\n"), store.Anything()); err != nil {
				return err
			}
			return tx.Put("shop/order-1.yml", []byte(last), store.Holds(store.SumOf([]byte(middle))))
		})
		stopped := fired()
		body, err := os.ReadFile(filepath.Join(dir, "served", "shop", "order-1.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if string(body) == middle {
			t.Fatalf("stopped after write %d, the disk holds the middle version", n)
		}
		if !stopped {
			if string(body) != last {
				t.Fatalf("the change left %q, want %q", body, last)
			}
			if who, ok, err := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf(body)); err != nil || !ok || who != carol {
				t.Fatalf("what the disk holds is named %+v, %v, %v; want %+v", who, ok, err, carol)
			}
			return
		}
	}
}

// A file written twice in one change gets the mode the two writes in turn would have left it, run bit and all.
func TestAKeyWrittenTwiceInOneChangeKeepsTheModeOfTheWritesInTurn(t *testing.T) {
	scopes := map[string]func(t *testing.T, dir string) (*store.Scope, string){
		"served": func(t *testing.T, dir string) (*store.Scope, string) {
			return served(t, dir), filepath.Join(dir, "served")
		},
		"own": func(t *testing.T, dir string) (*store.Scope, string) {
			s, err := store.Data(app)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.Close() })
			return s, filepath.Join(dir, "data", "naywee", home.Folder(app.ID))
		},
	}
	orders := map[string][2]bool{"PutExec then Put": {true, false}, "Put then PutExec": {false, true}}
	write := func(tx store.Tx, run bool, body string) error {
		if run {
			return store.PutExec(tx, "tools/run.sh", []byte(body), store.Anything())
		}
		return tx.Put("tools/run.sh", []byte(body), store.Anything())
	}
	// modeAfter is the mode tools/run.sh is left with when its two writes are made in one change, or in two.
	modeAfter := func(t *testing.T, open func(*testing.T, string) (*store.Scope, string), runs [2]bool, together bool) os.FileMode {
		dir := fresh(t)
		s, root := open(t, dir)
		if together {
			if err := s.Change(ctx, "", "write twice", func(tx store.Tx) error {
				if err := write(tx, runs[0], "echo 1\n"); err != nil {
					return err
				}
				return write(tx, runs[1], "echo 2\n")
			}); err != nil {
				t.Fatal(err)
			}
		} else {
			for i, run := range runs {
				if err := s.Change(ctx, "", "write once", func(tx store.Tx) error { return write(tx, run, fmt.Sprintf("echo %d\n", i+1)) }); err != nil {
					t.Fatal(err)
				}
			}
		}
		info, err := os.Stat(filepath.Join(root, "tools", "run.sh"))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	for scope, open := range scopes {
		for order, runs := range orders {
			t.Run(scope+"/"+order, func(t *testing.T) {
				inTurn := modeAfter(t, open, runs, false)
				if got := modeAfter(t, open, runs, true); got != inTurn {
					t.Fatalf("one change left %v, the writes in turn %v", got, inTurn)
				}
			})
		}
	}
}

// A panic inside a change ends it unmade and gives its turn up, so the next change is not held behind it.
func TestAPanicInsideAChangeGivesItsTurnUp(t *testing.T) {
	s := served(t, fresh(t))
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the change swallowed the panic")
			}
		}()
		_ = s.Change(ctx, "", "panic", func(tx store.Tx) error {
			if err := tx.Put("notes.txt", []byte("never\n"), store.Anything()); err != nil {
				return err
			}
			panic("fn panicked")
		})
	}()
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.Change(wait, "", "after", func(tx store.Tx) error { return nil }); err != nil {
		t.Fatalf("the change after a panic: %v", err)
	}
	if _, there, err := s.Get("notes.txt"); err != nil || there {
		t.Fatalf("the panicked change left notes.txt: %v, %v", there, err)
	}
}

// A panic inside the store's own commit, after a write, takes the change out of the log: the next change puts the disk back, and nobody is named for what the panicked change wrote.
func TestAPanicInsideACommitLeavesNoWriterInTheLog(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	const body = "written\n"
	// The fifth step is the first after notes.txt is on disk; the ones before it are the change's marks and journal.
	store.PanicAfter(t, 5)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the change swallowed the store's panic")
			}
		}()
		_ = s.Change(actor.With(ctx, carol), "", "panic in commit", func(tx store.Tx) error {
			if err := tx.Put("notes.txt", []byte(body), store.Anything()); err != nil {
				return err
			}
			return tx.Put("todo.txt", []byte(body), store.Anything())
		})
	}()
	if got, err := os.ReadFile(filepath.Join(dir, "served", "notes.txt")); err != nil || string(got) != body {
		t.Fatalf("the panic came before notes.txt was written: %q, %v", got, err)
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.Change(wait, "", "after", func(tx store.Tx) error { return nil }); err != nil {
		t.Fatalf("the change after a panic: %v", err)
	}
	for _, key := range []store.Key{"notes.txt", "todo.txt"} {
		if who, ok, err := s.WhoLeft("", key, store.SumOf([]byte(body))); err != nil || ok {
			t.Fatalf("%s as the panicked change wrote it is named %+v, %v, %v; want nobody", key, who, ok, err)
		}
	}
}

// A scope opened Unlogged, as a server's event history, writes through the store but leaves the change log to the folder's other changes.
func TestAnUnloggedScopesChangesLeaveTheChangeLogAlone(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	putAs(t, s, carol, "shop/order-1.yml", "total: 3\n")
	before, err := os.ReadFile(changesFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	quiet := app
	quiet.Unlogged = true
	root := filepath.Join(dir, "served")
	u, err := store.Served(quiet, root, lines(root))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	for i := range 40 {
		putAs(t, u, dave, store.Key(fmt.Sprintf("shop/event-%d.jsonl", i)), "{}\n")
	}
	if item, there, err := u.Get("shop/event-39.jsonl"); err != nil || !there || string(item.Body) != "{}\n" {
		t.Fatalf("the unlogged write is not there: %q %v %v", item.Body, there, err)
	}
	after, err := os.ReadFile(changesFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("the change log moved:\n%s\nwant\n%s", after, before)
	}
	if who, ok, err := s.WhoLeft("shop", "shop/order-1.yml", store.SumOf([]byte("total: 3\n"))); err != nil || !ok || who != carol {
		t.Fatalf("the logged change is gone: %+v, %v, %v", who, ok, err)
	}
}
