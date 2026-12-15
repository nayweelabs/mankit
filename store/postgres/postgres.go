// Package postgres is the feature store-postgres: while it is on, every scope the app opens through the store is kept in one PostgreSQL database, named by a URL, instead of in files (ADR-S22);
// a scope that database keeps is still read there while the feature is closed, every write refused, never falling back to files (store.Opener).
// It is sqlstore with bun's PostgreSQL dialect over the pgx driver. As every storage adapter but files, it is an enterprise feature (ADR-E9).
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // the driver "pgx"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/sqlstore"
)

// Key is the setting that holds the database's URL, like postgres://user:password@host:5432/db?sslmode=require; the app reads it in the order of G-STACK-19, its variable NW_{PRODUCT}_STORE_POSTGRES_URL (G-STACK-20).
const Key = "store.postgres.url"

// Feature is the PostgreSQL adapter for the app's list: off, the app keeps everything in files as before.
// As an enterprise feature it starts on once the trial or a license unlocks it (ADR-E9); on without its URL, the list says so as feature_needs_values and no scope opens.
var Feature = features.Feature{ID: "store-postgres", Title: "PostgreSQL storage", Covers: "keeps every scope the app opens in one PostgreSQL database, instead of in files",
	Needs: []features.Value{{Name: Key, Purpose: "the URL of the PostgreSQL database the app keeps its scopes in, as NW_{PRODUCT}_STORE_POSTGRES_URL"}}, Tier: features.Enterprise}

// Setting is Key as the app lists it in its config keys (settings.Keys): secret, since the URL may hold the password, so no listing or answer shows it.
var Setting = settings.Key{Name: Key, Secret: true, Help: Feature.Needs[0].Purpose}

// openWait is how long opening a scope may wait for the database to answer.
const openWait = 30 * time.Second

// Attach puts the PostgreSQL adapter on the app's feature list, which must hold Feature; url reads Key as the app finds it. While it is on, the store keeps every scope of the app in that database and never falls back to files.
func Attach(list *features.List, url func() string) error {
	if list == nil || url == nil {
		return errors.New("postgres: needs the app's feature list and how it reads " + Key)
	}
	if err := list.Attach(Feature.ID, module{url: url}); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}
	return nil
}

type module struct{ url func() string }

// Open is the scope at in the database the URL names, with the store's tables made when they are not there, unless at is closed: Keeps said the scope is there, and nothing is made.
func (m module) Open(at store.Place) (store.Backend, error) {
	raw := strings.TrimSpace(m.url())
	db, err := connect(raw)
	if err != nil {
		return nil, err
	}
	if at.Closed {
		return store.KeeperBackend(sqlstore.Opened(db, at.Root)), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	k, err := open(ctx, db, at.Root)
	if err != nil {
		db.Close()
		return nil, fail(raw, "the scope cannot be opened in the PostgreSQL database", err)
	}
	return store.KeeperBackend(k), nil
}

// undefinedTable is PostgreSQL's code for a table that is not there: a database the store never kept a scope in.
const undefinedTable = "42P01"

// Keeps reports whether the database the URL names holds the scope at already; with no URL there is no database to hold it.
func (m module) Keeps(at store.Place) (bool, error) {
	raw := strings.TrimSpace(m.url())
	if raw == "" {
		return false, nil
	}
	db, err := connect(raw)
	if err != nil {
		return false, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	keeps, err := sqlstore.Keeps(ctx, db, at.Root)
	if pg := (*pgconn.PgError)(nil); errors.As(err, &pg) && pg.Code == undefinedTable {
		return false, nil
	}
	if err != nil {
		return false, fail(raw, "the PostgreSQL database cannot be read", err)
	}
	return keeps, nil
}

// connect is the database raw names, not reached yet.
func connect(raw string) (*bun.DB, error) {
	sqldb, err := sql.Open("pgx", raw)
	if err != nil {
		return nil, fail(raw, "the PostgreSQL database cannot be opened", err)
	}
	return bun.NewDB(sqldb, pgdialect.New()), nil
}

// open makes the store's tables on one connection holding a lock, since two processes making a table at once can collide in PostgreSQL's catalog; the pool is opened up again after.
func open(ctx context.Context, db *bun.DB, root string) (store.Keeper, error) {
	db.SetMaxOpenConns(1)
	defer db.SetMaxOpenConns(0)
	// Any number names the lock, the same in every app: "mankit store" as bytes.
	const lock = 0x6d616e6b6974
	if _, err := db.ExecContext(ctx, "SELECT pg_advisory_lock(?)", lock); err != nil {
		return nil, err
	}
	k, err := sqlstore.Open(ctx, db, root)
	// A fresh deadline, since ctx may be spent; a server gone silent must not hold Open past openWait.
	unlockCtx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	if _, unlockErr := db.ExecContext(unlockCtx, "SELECT pg_advisory_unlock(?)", lock); err == nil && unlockErr != nil {
		k.Close()
		return nil, unlockErr
	}
	return k, err
}

// fail says what could not be done, naming the database without its password and leaving the password out of the driver's words too (card secret-logs).
func fail(raw, what string, err error) error {
	return problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("%s %s: %s", what, Redacted(raw), hide(err.Error(), raw)))
}

// Redacted is the URL as it may be shown or logged: its password, in the user part or in a password= option, replaced; a URL that cannot be read shows as its scheme only.
func Redacted(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "(a URL that cannot be read)"
	}
	if q := u.Query(); q.Has("password") {
		q.Set("password", "xxxxx")
		u.RawQuery = q.Encode()
	}
	return u.Redacted()
}

// hide is text with every form of raw's password replaced, so a driver that repeats it says nothing secret.
func hide(text, raw string) string {
	for _, p := range passwords(raw) {
		if p != "" {
			text = strings.ReplaceAll(text, p, "xxxxx")
		}
	}
	return text
}

// passwords are raw's password as written and as decoded, from the user part and a password= option; none when raw cannot be read, so the whole of raw is hidden instead.
func passwords(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return []string{raw}
	}
	var out []string
	if p, ok := u.User.Password(); ok {
		out = append(out, p, url.UserPassword("", p).String()[1:])
	}
	if p := u.Query().Get("password"); p != "" {
		out = append(out, p, url.QueryEscape(p))
	}
	return out
}
