//go:build !mongodb

package mongodb_test

import (
	"testing"

	"go.naywee.com/mankit/v5/internal/testhome"
)

func TestMain(m *testing.M) { testhome.Run(m) }
