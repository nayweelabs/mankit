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

func TestParseOrg(t *testing.T) {
	for _, s := range []string{"nayweelabs", "a_b.c-d"} {
		if o, err := github.ParseOrg(s); err != nil || o != s {
			t.Errorf("ParseOrg(%q) = %q, %v; want it as it is", s, o, err)
		}
	}
	for _, s := range []string{"", ".", "..", "o/r", "o r", "../x"} {
		if _, err := github.ParseOrg(s); !problem.Is(err, problem.TypeRefused) {
			t.Errorf("ParseOrg(%q) = %v; want it refused", s, err)
		}
	}
}
