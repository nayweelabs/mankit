// Package sqlstore keeps store scopes in a SQL database through bun, in any dialect bun speaks (ADR-S22): one table of things by scope and key, one of revisions, and a change as one transaction.
// A database adapter is this package and a dialect: its store.Opener opens a bun.DB, hands it to Open and gives the port store.KeeperBackend of the keeper, as store/sqlite does.
package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/uptrace/bun"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

// thing is one key of one scope with its body.
type thing struct {
	bun.BaseModel `bun:"table:mankit_store_things"`

	Scope string `bun:"scope,pk"`
	Path  string `bun:"path,pk"`
	Body  []byte `bun:"body,notnull"`
	Exec  bool   `bun:"exec,notnull"`
}

// revision counts the changes made in one scope.
type revision struct {
	bun.BaseModel `bun:"table:mankit_store_revisions"`

	Scope string `bun:"scope,pk"`
	N     int64  `bun:"n,notnull"`
}

// keeper is one scope in db.
type keeper struct {
	db    *bun.DB
	scope string
}

// Open is the keeper of the scope named scope in db, a bun database of any dialect; it makes the tables it needs when they are not there, and closes db when it is closed.
func Open(ctx context.Context, db *bun.DB, scope string) (store.Keeper, error) {
	for _, model := range []any{(*thing)(nil), (*revision)(nil)} {
		if _, err := db.NewCreateTable().Model(model).IfNotExists().Exec(ctx); err != nil {
			return nil, failed(err, "", "the store's tables cannot be made")
		}
	}
	return Opened(db, scope), nil
}

// Keeps reports whether db holds scope already, making nothing; a database without the store's tables fails with its driver's error in the chain, for the adapter to tell by its code (G-STACK-15).
func Keeps(ctx context.Context, db bun.IDB, scope string) (bool, error) {
	there, err := db.NewSelect().Model((*revision)(nil)).Where("scope = ?", scope).Exists(ctx)
	if err != nil {
		return false, fmt.Errorf("the scope's revision cannot be read: %w", err)
	}
	return there, nil
}

// Opened is the keeper of the scope named scope in db, whose tables Open made before; it writes nothing until a Commit, so a closed feature opens its scopes with it (store.Place's Closed).
func Opened(db *bun.DB, scope string) store.Keeper { return &keeper{db: db, scope: scope} }

func (k *keeper) Close() error { return k.db.Close() }

func (k *keeper) Body(key store.Key) ([]byte, bool, error) {
	return reader{db: k.db, ctx: context.Background(), scope: k.scope}.Body(key)
}

func (k *keeper) Keys(prefix store.Key) ([]store.Key, error) {
	return reader{db: k.db, ctx: context.Background(), scope: k.scope}.Keys(prefix)
}

func (k *keeper) Revision() (string, error) {
	var n int64
	err := k.db.NewSelect().Model((*revision)(nil)).Column("n").Where("scope = ?", k.scope).Scan(context.Background(), &n)
	// A scope no change has reached has no row yet: its revision is the first.
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", failed(err, "", "the scope's revision cannot be read")
	}
	return fmt.Sprintf("sql:%d", n), nil
}

// Commit counts the change in the scope's revision first, making its row on the scope's first change, so changes of one scope take the database's write lock in the order they begin, then runs fn.
func (k *keeper) Commit(ctx context.Context, fn func(store.KeeperTx) error) error {
	var fnErr error
	err := k.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(&revision{Scope: k.scope}).Ignore().Exec(ctx); err != nil {
			return failed(err, "", "the scope's revision cannot be made")
		}
		if _, err := tx.NewUpdate().Model((*revision)(nil)).Set("n = n + 1").Where("scope = ?", k.scope).Exec(ctx); err != nil {
			return failed(err, "", "the scope's revision cannot be written")
		}
		fnErr = fn(writer{reader{db: tx, ctx: ctx, scope: k.scope}})
		return fnErr
	})
	var p *problem.Problem
	if err != nil && !errors.Is(err, fnErr) && !errors.As(err, &p) {
		return failed(err, "", "the change cannot be kept in the database")
	}
	return err
}

// reader reads one scope through db, the database or a transaction.
type reader struct {
	db    bun.IDB
	ctx   context.Context
	scope string
}

func (r reader) Body(key store.Key) ([]byte, bool, error) {
	var got thing
	err := r.db.NewSelect().Model(&got).Column("body").Where("scope = ?", r.scope).Where("path = ?", string(key)).Scan(r.ctx)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, false, nil
	case err != nil:
		return nil, false, failed(err, string(key), string(key)+" cannot be read")
	case got.Body == nil:
		return []byte{}, true, nil
	}
	return got.Body, true, nil
}

func (r reader) Keys(prefix store.Key) ([]store.Key, error) {
	var paths []string
	q := r.db.NewSelect().Model((*thing)(nil)).Column("path").Where("scope = ?", r.scope)
	if prefix != "" {
		q = within(q, prefix)
	}
	if err := q.Scan(r.ctx, &paths); err != nil {
		return nil, failed(err, string(prefix), "the scope cannot be listed")
	}
	keys := make([]store.Key, len(paths))
	for i, p := range paths {
		keys[i] = store.Key(p)
	}
	return keys, nil
}

// within keeps the rows at or inside at; substr, not LIKE, since LIKE ignores case in some dialects and the key may hold its wildcards.
func within(q *bun.SelectQuery, at store.Key) *bun.SelectQuery {
	inside := string(at) + "/"
	return q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("path = ?", string(at)).WhereOr("substr(path, 1, ?) = ?", utf8.RuneCountInString(inside), inside)
	})
}

// writer is a change's transaction.
type writer struct{ reader }

func (w writer) Put(key store.Key, body []byte, exec bool) error {
	if err := w.delete(key, false); err != nil {
		return err
	}
	if body == nil {
		body = []byte{}
	}
	if _, err := w.db.NewInsert().Model(&thing{Scope: w.scope, Path: string(key), Body: body, Exec: exec}).Exec(w.ctx); err != nil {
		return failed(err, string(key), string(key)+" cannot be written")
	}
	return nil
}

func (w writer) Delete(key store.Key) error { return w.delete(key, true) }

// delete removes the row at key, and with inside every row inside it too.
func (w writer) delete(key store.Key, inside bool) error {
	q := w.db.NewDelete().Model((*thing)(nil)).Where("scope = ?", w.scope)
	if inside {
		k := string(key) + "/"
		q = q.WhereGroup(" AND ", func(q *bun.DeleteQuery) *bun.DeleteQuery {
			return q.Where("path = ?", string(key)).WhereOr("substr(path, 1, ?) = ?", utf8.RuneCountInString(k), k)
		})
	} else {
		q = q.Where("path = ?", string(key))
	}
	if _, err := q.Exec(w.ctx); err != nil {
		return failed(err, string(key), string(key)+" cannot be removed")
	}
	return nil
}

// Move reads the rows at or inside from and writes them anew under to, since no one expression joins strings in every dialect.
func (w writer) Move(from, to store.Key) error {
	var rows []thing
	if err := within(w.db.NewSelect().Model(&rows).Where("scope = ?", w.scope), from).Scan(w.ctx); err != nil {
		return failed(err, string(from), string(from)+" cannot be read")
	}
	if err := w.delete(from, true); err != nil || len(rows) == 0 {
		return err
	}
	for i := range rows {
		rows[i].Path = string(to) + strings.TrimPrefix(rows[i].Path, string(from))
		if rows[i].Body == nil {
			rows[i].Body = []byte{}
		}
	}
	if _, err := w.db.NewInsert().Model(&rows).Exec(w.ctx); err != nil {
		return failed(err, string(to), fmt.Sprintf("%s cannot be moved to %s", from, to))
	}
	return nil
}

// failed is the database failing, said with what could not be done.
func failed(err error, key, what string) error {
	return problem.FailAt(problem.TypeFailed, "", key, fmt.Sprintf("%s: %v", what, err))
}
