//go:build mongodb

package mongostore_test

import (
	"fmt"
	"os"
	"testing"

	"go.naywee.com/mankit/v5/internal/testhome"
)

// testVar names the replica set the mongodb build's tests run against, which testdata/mongodb.sh starts.
const testVar = "NW_MANKIT_TEST_MONGODB_URL"

// testURL is the replica set's URL, set before any test runs.
var testURL string

// TestMain of the mongodb build refuses to run without a replica set, so no test of it is skipped.
func TestMain(m *testing.M) {
	testURL = os.Getenv(testVar)
	if testURL == "" {
		fmt.Fprintln(os.Stderr, "the mongodb tag needs "+testVar+", a replica set such as mongodb://127.0.0.1:27017/?replicaSet=rs0; testdata/mongodb.sh starts one")
		os.Exit(2)
	}
	testhome.Run(m)
}
