package queue

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/home"
)

// unusable names its places in its answer and leaves the caller's args as they were given.
func TestUnusableLeavesItsArgsAsGiven(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root, err := home.Data()
	if err != nil {
		t.Fatal(err)
	}
	place, cause := filepath.Join(root, "shop", ".queue"), errors.New("the disk is full")
	args := []any{place, cause}
	err = unusable("in %s cannot be used: %s", args...)
	if !strings.Contains(err.Error(), "in shop/.queue cannot be used: the disk is full") {
		t.Fatalf("got %v", err)
	}
	if args[0] != place || args[1] != cause {
		t.Fatalf("args are now %v, want %v and %v", args, place, cause)
	}
}
