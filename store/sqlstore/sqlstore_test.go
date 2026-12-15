package sqlstore_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "modernc.org/sqlite"

	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/sqlstore"
)

var ctx = context.Background()

// keeper is scope in a new SQLite database, the one dialect at hand without a server; store/sqlite runs the conformance suite through the feature.
func keeper(t *testing.T, scope string) store.Keeper {
	t.Helper()
	sqldb, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "store.sqlite")+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	k, err := sqlstore.Open(ctx, bun.NewDB(sqldb, sqlitedialect.New()), scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k.Close() })
	return k
}

func keys(t *testing.T, r store.Reader, prefix store.Key) string {
	t.Helper()
	got, err := r.Keys(prefix)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	return fmt.Sprint(got)
}

func TestAKeeperKeepsBodiesByKeyInOneTransaction(t *testing.T) {
	k := keeper(t, "/served")
	r0, _ := k.Revision()
	err := k.Commit(ctx, func(tx store.KeeperTx) error {
		for key, body := range map[store.Key]string{"shop/a.yml": "a", "shop/f/b.yml": "b", "shop/f_x.yml": "x", "shop/empty.yml": "", "other.yml": "o"} {
			if err := tx.Put(key, []byte(body), false); err != nil {
				return err
			}
		}
		if got := keys(t, tx, "shop/f"); got != "[shop/f/b.yml]" {
			t.Errorf("Keys(shop/f) in the transaction = %s; an underscore or a sibling is not inside", got)
		}
		return tx.Move("shop/f", "shop/g")
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(t, k, ""); got != "[other.yml shop/a.yml shop/empty.yml shop/f_x.yml shop/g/b.yml]" {
		t.Fatalf("Keys() = %s", got)
	}
	if body, there, err := k.Body("shop/empty.yml"); err != nil || !there || body == nil || len(body) != 0 {
		t.Fatalf("an empty body reads as %q %v %v, want there and empty", body, there, err)
	}
	if r1, _ := k.Revision(); r1 == r0 {
		t.Fatal("a change left the revision where it was")
	}

	boom := errors.New("boom")
	r1, _ := k.Revision()
	err = k.Commit(ctx, func(tx store.KeeperTx) error {
		if err := tx.Delete("shop"); err != nil {
			return err
		}
		if got := keys(t, tx, ""); got != "[other.yml]" {
			t.Errorf("Keys() after Delete(shop) in the transaction = %s", got)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Commit = %v, want fn's own error", err)
	}
	if got := keys(t, k, "shop"); got != "[shop/a.yml shop/empty.yml shop/f_x.yml shop/g/b.yml]" {
		t.Fatalf("a transaction whose fn failed kept %s", got)
	}
	if r2, _ := k.Revision(); r2 != r1 {
		t.Fatal("a change that failed moved the revision")
	}
}

// Two scopes in one database never see each other's things.
func TestScopesInOneDatabaseAreApart(t *testing.T) {
	sqldb, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "store.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db := bun.NewDB(sqldb, sqlitedialect.New())
	defer db.Close()
	a, err := sqlstore.Open(ctx, db, "/a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := sqlstore.Open(ctx, db, "/b")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Commit(ctx, func(tx store.KeeperTx) error { return tx.Put("x.yml", []byte("a"), false) }); err != nil {
		t.Fatal(err)
	}
	if _, there, err := b.Body("x.yml"); there || err != nil {
		t.Fatalf("scope b sees scope a's thing: %v %v", there, err)
	}
	ra, _ := a.Revision()
	rb, _ := b.Revision()
	if ra == rb {
		t.Fatalf("a change in a moved b's revision too: %s, %s", ra, rb)
	}
}
