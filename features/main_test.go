package features_test

import (
	"testing"

	"go.naywee.com/mankit/v5/internal/testhome"
)

// TestMain runs the tests in a home of their own (testhome.Run), so none reads or writes the real one.
func TestMain(m *testing.M) { testhome.Run(m) }
