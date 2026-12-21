package envname_test

import (
	"testing"

	"go.naywee.com/mankit/v5/internal/envname"
)

func TestNameIsInCapitalsWithUnderscores(t *testing.T) {
	if got := envname.Name("acme-app.x", "actor.source"); got != "NW_ACME_APP_X_ACTOR_SOURCE" {
		t.Errorf("Name = %s", got)
	}
}
