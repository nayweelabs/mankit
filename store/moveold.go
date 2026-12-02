package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"go.naywee.com/mankit/v5/home"
)

// init makes MoveOld run by itself, saying its moves on stderr, the first time an app's folders are asked for (home.MoveWith); an app never calls it.
func init() {
	home.MoveWith(func(id string) {
		if err := MoveOld(os.Stderr, id); err != nil {
			fmt.Fprintln(os.Stderr, "warning:", err)
		}
	})
}

// MoveOld moves the folders the app named id kept under home.OldOrg to their places under home.Org, and says each move on w: its config, data and logs folders and its Migrate marks (home.Moves).
// A folder moves only while it is there and its new place is not, so it moves once and never over a folder made since; one that cannot move is left whole where it was, and the error names it.
// The org's own licenses (home.OldOrgDir) are copied, not moved, as apps still on mankit v4 read them where they are.
// It runs by itself, once per app, the first time anything asks for the app's folders (init).
func MoveOld(w io.Writer, id string) error {
	moves, err := home.Moves(id)
	if err != nil {
		return err
	}
	var errs []error
	for _, m := range moves {
		moved, err := move(m.From, m.To)
		if moved {
			fmt.Fprintf(w, "moved %s to %s\n", m.From, m.To)
		}
		errs = append(errs, err)
	}
	return errors.Join(append(errs, copyOrgLicenses(w))...)
}

// move renames from to to when from is there and to is not, across file systems by a whole copy and then removing from; it reports whether it moved from itself, not when another process did first.
func move(from, to string) (bool, error) {
	if !exists(from) || exists(to) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return false, fmt.Errorf("%s is not moved to %s: %w", from, to, err)
	}
	err := os.Rename(from, to)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist) && exists(to):
		return false, nil // another start of the app moved it first
	case errors.Is(err, syscall.EXDEV):
		if err := CopyOnce(from, to); err != nil {
			return false, fmt.Errorf("%s is not moved to %s: %w", from, to, err)
		}
		if err := os.RemoveAll(from); err != nil {
			return true, fmt.Errorf("%s is copied to %s, but the old folder stays: %w", from, to, err)
		}
		return true, nil
	}
	return false, fmt.Errorf("%s is not moved to %s: %w", from, to, err)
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
		if err := CopyOnce(from, to); err != nil {
			errs = append(errs, fmt.Errorf("the org's licenses in %s are not copied to %s: %w", from, to, err))
			continue
		}
		fmt.Fprintf(w, "copied the org's licenses from %s to %s\n", from, to)
	}
	return errors.Join(errs...)
}
