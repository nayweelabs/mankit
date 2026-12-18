package events_test

import (
	"context"
	"fmt"
	"os"
	"testing"

	"go.naywee.com/mankit/v5/store"
)

// writeIn is the variable that makes this test binary another process writing a file into a served folder, as a CLI does, as whoever its NW_ACTOR names.
const writeIn = "NW_MANKIT_TEST_EVENTS_WRITE_IN"

// writeFile is the file that process writes.
const writeFile = "NW_MANKIT_TEST_EVENTS_WRITE_FILE"

// writeBody is what that process writes.
const writeBody = "NW_MANKIT_TEST_EVENTS_WRITE_BODY"

// serverActor is who runs the servers of these tests, so an event that names another made its change elsewhere.
const serverActor = "bob"

func TestMain(m *testing.M) {
	if dir := os.Getenv(writeIn); dir != "" {
		os.Exit(writeAsAnotherProcess(dir))
	}
	// Before anything asks who runs this process, which is read once.
	os.Setenv("NW_ACTOR", serverActor)
	os.Exit(m.Run())
}

func writeAsAnotherProcess(dir string) int {
	s, err := store.Served(store.App{ID: "shop", Version: "1.0.0"}, dir, func(store.Key) string { return dir })
	if err == nil {
		defer s.Close()
		err = s.Change(context.Background(), "", "add an order", func(tx store.Tx) error {
			return tx.Put(store.Key(os.Getenv(writeFile)), []byte(os.Getenv(writeBody)), store.Anything())
		})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
