package github_test

import (
	"errors"
	"testing"

	"go.naywee.com/mankit/v5/github"
	"go.naywee.com/mankit/v5/problem"
)

func TestParseRepo(t *testing.T) {
	for _, s := range []string{"nayweelabs/hubman", "o/.github", "a_b/c.d-e"} {
		if r, err := github.ParseRepo(s); err != nil || string(r) != s {
			t.Errorf("ParseRepo(%q) = %q, %v; want it as it is", s, r, err)
		}
	}
	for _, s := range []string{"", "hubman", "o/r/x", "../r", "o/..", "o/.", "o r/x", "https://github.com/o/r"} {
		_, err := github.ParseRepo(s)
		var f *github.Failure
		if !errors.As(err, &f) || !problem.Is(err, problem.TypeRefused) {
			t.Errorf("ParseRepo(%q) = %v; want a refused Failure", s, err)
		}
	}
}
