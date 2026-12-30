package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/store/internal/disk"
)

// init makes MoveOld run by itself, saying its moves on stderr, the first time an app's folders are asked for (home.MoveWith); an app never calls it.
func init() {
	home.MoveWith(func(id string) {
		if err := MoveOld(os.Stderr, id); err != nil {
			fmt.Fprintln(os.Stderr, "warning:", err)
		}
	})
}

// keepBack are the names in an app's config folder that MoveOld copies back to its old place once moved, so a rollback to a build on the old folders keeps them; licenses names its files (KeepBack).
var keepBack []string

// KeepBack makes MoveOld copy names, files or folders of an app's config folder, back to the old folder once it moved it; licenses calls it for an app's own licenses, its choice and its trial note, and nothing else does.
func KeepBack(names ...string) { keepBack = append(keepBack, names...) }

// MoveOld moves the folders the app named id kept under home.OldOrg to their places under home.Org, and says each move on w: its config, data and logs folders and its Migrate marks (home.Moves).
// A folder moves only while it is there and its new place holds nothing (a cut-short copy's .queue or .store aside), so it moves once and never over a folder made since; when both hold something it moves nothing and warns once, naming both. One that cannot move is left whole where it was, and the error names it.
// Once the config folder moved, the KeepBack names are copied back to the old one, so a rollback to an older build keeps the app's licenses; its settings stay moved.
// The org's own licenses (home.OldOrgDir) are copied, not moved, as apps still on mankit v4 read them where they are.
// Then it moves a bare config.yaml into the Resource form (wrapConfig).
// It runs by itself, once per app, the first time anything asks for the app's folders (init).
func MoveOld(w io.Writer, id string) error {
	moves, err := home.Moves(id)
	if err != nil {
		return err
	}
	var errs []error
	for i, m := range moves {
		moved, err := move(w, m.From, m.To)
		if moved {
			fmt.Fprintf(w, "moved %s to %s\n", m.From, m.To)
			if i == 0 {
				errs = append(errs, copyBack(id, m.To, m.From))
			}
		}
		errs = append(errs, err)
	}
	errs = append(errs, wrapConfig(w, filepath.Join(moves[0].To, "config.yaml"), id))
	return errors.Join(append(errs, copyOrgLicenses(w))...)
}

// wrapConfig moves the app's config.yaml at path into the Resource form, naywee/<id>/config/v1 with its keys under spec (contracts mankit/v3 app-config), once, through the store, and says so on w; a missing file, or one already a Resource, is left alone.
func wrapConfig(w io.Writer, path, id string) error {
	if !exists(path) {
		return nil // nothing to move, and no folder made for it
	}
	wrapped := false
	err := EditFile(path, func(b []byte, there bool) ([]byte, error) {
		if !there {
			return nil, nil
		}
		out, err := configdoc.Wrap(b, id)
		wrapped = err == nil && !bytes.Equal(out, b)
		return out, err
	})
	if err != nil {
		return fmt.Errorf("%s is not moved to the form %s: %w", disk.Named(path), configdoc.APIVersion(id), err)
	}
	if wrapped {
		fmt.Fprintf(w, "moved %s to the form %s, its keys under spec\n", path, configdoc.APIVersion(id))
	}
	return nil
}

// move renames from to to when from holds something and to does not, across file systems, or into a to a cut-short copy left, by a whole copy and then removing from; it reports whether it moved from itself, not when another process did first.
func move(w io.Writer, from, to string) (bool, error) {
	switch {
	case !exists(from):
		return false, nil
	case copied(to):
		if leftover(from) {
			fmt.Fprintf(w, "warning: %s and %s both hold files; %s is used, and %s is left as it was\n", from, to, to, from)
		}
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return false, fmt.Errorf("%s is not moved to %s: %w", disk.Named(from), disk.Named(to), err)
	}
	err := errors.New("a cut-short copy is there")
	if !exists(to) {
		err = os.Rename(from, to)
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist) && exists(to):
		return false, nil // another start of the app moved it first
	}
	copied, err := CopyOnce(from, to)
	if err != nil {
		return false, fmt.Errorf("%s is not moved to %s: %w", disk.Named(from), disk.Named(to), err)
	}
	if !copied {
		fmt.Fprintf(w, "warning: %s and %s both hold files; %s is used, and %s is left as it was\n", from, to, to, from)
		return false, nil // to was made meanwhile; from stays whole
	}
	if err := os.RemoveAll(from); err != nil {
		return true, fmt.Errorf("%s is copied to %s, but the old folder stays: %w", disk.Named(from), disk.Named(to), err)
	}
	return true, nil
}

// leftover reports whether the old folder from holds anything beyond what MoveOld copied back to it and the store's own folders, so a rollback's copies never warn.
func leftover(from string) bool {
	entries, err := os.ReadDir(from)
	if err != nil {
		return true
	}
	for _, e := range entries {
		if !reserved[e.Name()] && !slices.Contains(keepBack, e.Name()) {
			return true
		}
	}
	return false
}

// copyBack copies each KeepBack name the config folder to holds back to the old folder from, once, in a scope of the app id, so its journal stays in the app's own data folder.
func copyBack(id, to, from string) error {
	var errs []error
	for _, name := range keepBack {
		if _, err := copyOnce(filepath.Join(to, name), filepath.Join(from, name), id); err != nil {
			errs = append(errs, fmt.Errorf("%s is not copied back to %s for an older build: %w", name, disk.Named(from), err))
		}
	}
	return errors.Join(errs...)
}

// copyOrgLicenses copies the org's licenses from home.OldOrgDir to home.OrgDir once, each while its new place is missing, and says so on w: the licenses folder, and v4's old single file, which licenses.Checker.Read then moves into the folder.
func copyOrgLicenses(w io.Writer) error {
	old, err := home.OldOrgDir()
	if err != nil {
		return err
	}
	dir, err := home.OrgDir()
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range []string{"licenses", "license"} {
		from, to := filepath.Join(old, name), filepath.Join(dir, name)
		if !exists(from) || exists(to) {
			continue
		}
		copied, err := CopyOnce(from, to)
		if err != nil {
			errs = append(errs, fmt.Errorf("the org's licenses in %s are not copied to %s: %w", disk.Named(from), disk.Named(to), err))
			continue
		}
		if copied {
			fmt.Fprintf(w, "copied the org's licenses from %s to %s\n", from, to)
		}
	}
	return errors.Join(errs...)
}
