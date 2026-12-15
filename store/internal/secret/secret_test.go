package secret_test

import (
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/store/internal/secret"
)

func TestRedactedHidesThePasswordWhereverTheURLHoldsIt(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://alice:p%40ss@db:5432/app?sslmode=require": "postgres://alice:xxxxx@db:5432/app?sslmode=require",
		"postgres://db/app?user=alice&password=pass":          "postgres://db/app?password=xxxxx&user=alice",
		"postgres://alice@db/app":                             "postgres://alice@db/app",
		"host=db password=pass":                               "(a URL that cannot be read)",
	} {
		if got := secret.Redacted(in); got != want {
			t.Errorf("Redacted(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHideLeavesNoFormOfThePasswordInTheText(t *testing.T) {
	for raw, text := range map[string]string{
		"postgres://alice:p%40ss@db/app":    "dial db: p@ss and p%40ss",
		"postgres://db/app?password=p%40ss": "dial db: p@ss and p%40ss",
		"host=db password=p@ss":             "dial host=db password=p@ss", // not a URL: the whole of it is hidden
	} {
		got := secret.Hide(text, raw)
		if strings.Contains(got, "p@ss") || strings.Contains(got, "p%40ss") {
			t.Errorf("Hide for %q left the password: %q", raw, got)
		}
	}
}
