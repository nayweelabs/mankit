package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store/internal/disk"
)

// Migrate copies each named file the app kept before in the system's config folder (<config dir>/<id>/<name>) to home.File(id, name), once per file:
// a done copy leaves a mark at home.MigratedMark, so a file the user deletes later never comes back. A missing old file or a copy that fails leaves no mark.
func Migrate(id string, names ...string) error {
	old, err := os.UserConfigDir()
	if err != nil {
		return nil // no old folder to copy from
	}
	var errs []error
	for _, name := range names {
		from := filepath.Join(old, id, name)
		mark, err := home.MigratedMark(id, name)
		if err != nil {
			return err
		}
		if exists(mark) || !exists(from) {
			continue
		}
		to, err := home.File(id, name)
		if err == nil {
			_, err = CopyOnce(from, to)
		}
		if err == nil {
			err = EditFile(mark, func([]byte, bool) ([]byte, error) { return []byte{}, nil }) // the empty mark
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// CopyOnce copies the file or folder from to to when to is missing and from exists, and leaves from as it was, and reports whether it copied; otherwise it does nothing and reports false.
// The copy goes through the store: a file in the turn of the folder it goes into, a folder in its own turn, made by the copy, so nothing beside to is touched. It is whole or not at all, a to made meanwhile is kept, never overwritten, a file that may be run stays so, and a link inside from is refused, as the store writes no link (ADR-S22).
// The store's own folders inside from (.queue, .store) are not copied.
func CopyOnce(from, to string) (bool, error) { return copyOnce(from, to, "") }

// copyOnce is CopyOnce in a scope of the app id, or of the app the folder it copies into names when id is "".
func copyOnce(from, to, id string) (bool, error) {
	if copied(to) {
		return false, nil
	}
	fi, err := os.Stat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	type file struct {
		body []byte
		exec bool
	}
	files := map[Key]file{}
	root, prefix := to, ""
	if !fi.IsDir() {
		b, err := os.ReadFile(from)
		if err != nil {
			return false, err
		}
		root, prefix = filepath.Dir(to), filepath.Base(to)
		files[Key(prefix)] = file{b, fi.Mode()&0o111 != 0}
	} else if err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.Type()&fs.ModeSymlink != 0:
			return problem.FailAt(problem.TypeRefused, ReasonOutside, disk.Named(p), fmt.Sprintf("%s is a link, and the store writes no link, so %s is not copied", disk.Named(p), disk.Named(from)))
		case d.IsDir() && p != from && reserved[d.Name()]:
			return fs.SkipDir // the store's own folder, never copied
		case d.IsDir():
			return nil
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		k, err := ParseKey(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		files[k] = file{b, info.Mode()&0o111 != 0}
		return err
	}); err != nil {
		return false, err
	}
	var s *Scope
	if id == "" {
		s, err = ownFolder(root)
	} else {
		s, err = Own(App{ID: id, Version: version()}, root)
	}
	if err != nil {
		return false, err
	}
	defer s.Close()
	did := false
	err = s.Change(context.Background(), "", "copy "+from, func(tx Tx) error {
		// Made meanwhile: the newer one stays.
		var at Key
		if prefix != "" {
			at = Key(prefix)
		}
		if there, err := ListIn(tx, at); err != nil || len(there) > 0 {
			return err
		}
		for k, f := range files {
			put := tx.Put
			if f.exec {
				put = func(k Key, b []byte, w Want) error { return PutExec(tx, k, b, w) }
			}
			if err := put(k, f.body, Absent()); err != nil {
				return err
			}
		}
		did = true
		return nil
	})
	if err != nil || prefix != "" || !did {
		return did && err == nil, err
	}
	// A folder copied took its turn inside itself; once made, its .queue goes, so the copy holds what from held and nothing more. A copy cut short keeps it, for the next run to put back.
	return true, os.RemoveAll(filepath.Join(to, ".queue"))
}

// copied says whether to holds something already: a file, or a folder with anything in it but the store's own .queue, which only a copy cut short leaves, for the next run to put back.
func copied(to string) bool {
	info, err := os.Lstat(to)
	if err != nil {
		return false
	}
	if !info.IsDir() {
		return true
	}
	entries, _ := os.ReadDir(to)
	for _, e := range entries {
		if !reserved[e.Name()] {
			return true
		}
	}
	return false
}

// exists reports whether something is at path.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
