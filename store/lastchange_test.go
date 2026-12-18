package store_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/store"
)

// Who made a change is left in every turn it held, so a server names the writer of a change it did not make itself.

func TestAChangeLeavesWhoMadeItInEachTurnItHeld(t *testing.T) {
	dir := fresh(t)
	s := served(t, dir)
	carol := actor.Actor{Name: "carol", Source: actor.FromHeader}
	if err := s.Change(actor.With(ctx, carol), "shop", "add an order", func(tx store.Tx) error {
		return tx.Put("shop/order-1.yml", []byte("total: 3\n"), store.Absent())
	}); err != nil {
		t.Fatal(err)
	}
	for _, thing := range []store.Key{"", "shop"} {
		got, ok, err := s.LastChange(thing)
		if err != nil || !ok || got.Actor != carol || got.App != app.ID || got.At.IsZero() || !slices.Equal(got.Keys, []store.Key{"shop/order-1.yml"}) {
			t.Fatalf("turn %q: %+v, %v, %v", thing, got, ok, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(lines(filepath.Join(dir, "served"))("shop"), ".queue", ".last-change.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v5/store-last-change.schema.json", raw); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
}

func TestWithoutAnActorInTheContextTheChangeIsTheProcesss(t *testing.T) {
	s := served(t, fresh(t))
	if err := s.Change(ctx, "shop", "add an order", func(tx store.Tx) error {
		return tx.Put("shop/order-1.yml", []byte("total: 3\n"), store.Absent())
	}); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.LastChange("shop"); err != nil || !ok || got.Actor != actor.Who() {
		t.Fatalf("%+v, %v, %v; want %+v", got, ok, err, actor.Who())
	}
}

func TestTheNextChangeReplacesWhoMadeTheLast(t *testing.T) {
	s := served(t, fresh(t))
	for _, name := range []string{"carol", "dave"} {
		if err := s.Change(actor.With(ctx, actor.Actor{Name: name, Source: actor.FromEnv}), "shop", "write the order", func(tx store.Tx) error {
			return tx.Put("shop/order-1.yml", []byte(name+"\n"), store.Anything())
		}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _, _ := s.LastChange("shop"); got.Actor.Name != "dave" {
		t.Fatalf("last change by %+v, want dave", got.Actor)
	}
}

func TestNoChangeYetIsNoLastChange(t *testing.T) {
	s := served(t, fresh(t))
	if _, ok, err := s.LastChange("shop"); ok || err != nil {
		t.Fatalf("%v, %v", ok, err)
	}
}

// A turn folder inside a project git tracks, as a design's .designer/ is: who made the last change never shows in git status, as the queue's own .gitignore holds it.
func TestWhoMadeTheLastChangeNeverShowsInGitStatus(t *testing.T) {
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
	if err := s.Change(ctx, "shop", "add an order", func(tx store.Tx) error {
		return tx.Put("shop/order-1.yml", []byte("total: 3\n"), store.Absent())
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.LastChange("shop"); !ok {
		t.Fatal("no last change was left")
	}
	status := strings.TrimSpace(gitIn("status", "--porcelain", "--untracked-files=all"))
	if status != "?? shop/order-1.yml" {
		t.Fatalf("git status shows more than the order:\n%s", status)
	}
}

func TestALastChangeCoversOnlyTheKeysItWroteFromItsTimeOn(t *testing.T) {
	s := served(t, fresh(t))
	before := time.Now().Add(-time.Second)
	if err := s.Change(ctx, "shop", "add an order", func(tx store.Tx) error {
		return tx.Put("shop/order-1.yml", []byte("total: 3\n"), store.Absent())
	}); err != nil {
		t.Fatal(err)
	}
	last, _, _ := s.LastChange("shop")
	for _, c := range []struct {
		key     store.Key
		changed time.Time
		want    bool
	}{
		{"shop/order-1.yml", before, true},
		{"shop", before, true},
		{"shop/order-2.yml", before, false},
		{"sho", before, false},
		{"shop/order-1.yml", last.At.Add(time.Second), false},
	} {
		if got := last.Covers(c.key, c.changed); got != c.want {
			t.Errorf("Covers(%s, %s) = %v, want %v", c.key, c.changed, got, c.want)
		}
	}
}
