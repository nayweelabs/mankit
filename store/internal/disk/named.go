package disk

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.naywee.com/mankit/v5/home"
)

// Named is the place at as every store failure names it, the one home of that rule (R21): a place inside the data folder relative to it, as "<id>/…", the data folder itself as "the data folder", and any other place as it is given. So a failure never shows where this user's data is; location list does.
// It works on the path as it is spelled, cleaned: it resolves no link, so a place reached through one is named by the path given.
func Named(at string) string {
	root, err := home.Data()
	if err != nil || root == "" || !filepath.IsAbs(at) {
		return at
	}
	rel, err := filepath.Rel(root, filepath.Clean(at))
	switch {
	case err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)):
		return at
	case rel == ".":
		return "the data folder"
	}
	return filepath.ToSlash(rel)
}

// Says is err as a store failure says it: the places of a path or link error are Named, so what the system says names no data folder path either; a nil one, typed or not, says <nil>.
func Says(err error) string {
	switch e := err.(type) {
	case nil:
		return fmt.Sprint(err)
	case *fs.PathError:
		if e == nil {
			return "<nil>"
		}
		return e.Op + " " + Named(e.Path) + ": " + fmt.Sprint(e.Err)
	case *os.LinkError:
		if e == nil {
			return "<nil>"
		}
		return e.Op + " " + Named(e.Old) + " " + Named(e.New) + ": " + fmt.Sprint(e.Err)
	}
	return err.Error()
}
