package store_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
