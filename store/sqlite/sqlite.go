// Package sqlite is the feature store-sqlite: while it is on, every scope the app opens through the store is kept in one SQLite database in the app's data folder instead of in files (ADR-S22);
// once that database is there, a closed feature still reads it and refuses every write, never falling back to files (store.Opener).
// It is sqlstore with bun's SQLite dialect over a driver in pure Go, so no build needs cgo. As every storage adapter but files, it is an enterprise feature (ADR-E9).
// A scope switched on starts empty: nothing moves from files yet (card b219).
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	_ "modernc.org/sqlite" // the driver "sqlite", in pure Go

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/internal/disk"
	"go.naywee.com/mankit/v5/store/sqlstore"
)

// Feature is the SQLite adapter for the app's list: off before its database is made, the app keeps everything in files as before; it needs no value (G-CODE-8).
// As an enterprise feature it starts on once the trial or a license unlocks it (ADR-E9).
var Feature = features.Feature{ID: "store-sqlite", Title: "SQLite storage", Covers: "keeps every scope the app opens in one SQLite database in its data folder, instead of in files", Tier: features.Enterprise}

// Attach puts the SQLite adapter on the app's feature list, which must hold Feature; while it is on, the store keeps every scope of the app in SQLite and never falls back to files.
func Attach(list *features.List) error {
	if list == nil {
		return errors.New("sqlite: needs the app's feature list")
	}
	if err := list.Attach(Feature.ID, module{}); err != nil {
		return fmt.Errorf("sqlite: %w", err)
	}
	return nil
}

type module struct{}

// Open is the scope at in the database of its app, made with its folder when it is not there, unless at is closed: Keeps said the database is there, and nothing is made.
func (module) Open(at store.Place) (store.Backend, error) {
	path, err := File(at.App.ID)
	if err != nil {
		return nil, err
	}
	tightened, err := disk.Private(filepath.Dir(path))
	if err != nil {
		reason := ""
		if errors.Is(err, disk.ErrNotOwned) || errors.Is(err, disk.ErrLink) {
			reason = store.ReasonNotOwned
		}
		return nil, problem.FailAt(problem.TypeFailed, reason, "", fmt.Sprintf("the folder of %s's database cannot be used: %v", at.App.ID, err))
	}
	at.App.Tightened(tightened)
	sqldb, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("the database %s cannot be opened: %v", path, err))
	}
	db := bun.NewDB(sqldb, sqlitedialect.New())
	if at.Closed {
		return store.KeeperBackend(sqlstore.Opened(db, at.Root)), nil
	}
	k, err := sqlstore.Open(context.Background(), db, at.Root)
	if err != nil {
		sqldb.Close()
		return nil, err
	}
	return store.KeeperBackend(k), nil
}

// Keeps reports whether at's app has its database: every scope of such an app is kept in it, so a closed feature still reads them there; anything but a regular file there is refused as not_owned.
func (module) Keeps(at store.Place) (bool, error) {
	path, err := File(at.App.ID)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("the database %s cannot be read: %v", path, err))
	}
	// A link would be followed by Open, out of the private folder, so only a regular file counts, as a scope's own folder refuses one.
	if !info.Mode().IsRegular() {
		return false, problem.FailAt(problem.TypeFailed, store.ReasonNotOwned, "", fmt.Sprintf("the database %s is not a regular file, such as a link, so it is not used", path))
	}
	return true, nil
}

// File is where app's database is: store.sqlite in the store's own folder of its data folder, private to this user (G-STACK-8).
// It is the data folder as it is, never its move, since the move itself opens scopes (home.ProductDataAsIs).
func File(id string) (string, error) {
	data, err := home.ProductDataAsIs(id)
	if err != nil {
		return "", problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("%s's data folder cannot be found: %v", id, err))
	}
	return filepath.Join(data, ".store", "store.sqlite"), nil
}

// dsn opens path so that a change takes the write lock as it begins, waits for another process's change instead of failing,
// lets readers read while one writes (WAL), and is on the disk once kept (synchronous FULL).
func dsn(path string) string {
	q := url.Values{}
	q.Set("_txlock", "immediate")
	q.Add("_pragma", "busy_timeout(30000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(FULL)")
	// As a URL, a ? or # in the path is escaped, which SQLite decodes, instead of cutting the path short.
	return (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
}
