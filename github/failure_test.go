package github_test

import (
	"errors"
	"strings"
	"testing"
	"time"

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

func TestFaultWords(t *testing.T) {
	until := time.Date(2030, 1, 2, 3, 4, 5, 0, time.Local)
	cases := []struct {
		fault      github.Fault
		fix        string
		typ        string
		detailEnds string
	}{
		{github.Fault{Reason: github.ReasonToken, What: "o/r"}, "nw-x token set", problem.TypeRefused, "; nw-x token set"},
		{github.Fault{Reason: github.ReasonNotAllowed, What: "o/r", Need: []string{"contents=read"}}, "nw-x token set", problem.TypeRefused, "it needs contents=read; nw-x token set"},
		{github.Fault{Reason: github.ReasonRateLimited, What: "o/r", Until: until}, "", problem.TypeRefused, "asked again after 03:04:05"},
		{github.Fault{Reason: github.ReasonMoved, What: "o/r", NewName: "o/new"}, "", problem.TypeNotFound, "now o/new; change its name where it is set"},
		{github.Fault{Reason: github.ReasonOffline, What: "o/r"}, "", problem.TypeFailed, "check the network"},
		{github.Fault{Reason: github.ReasonFailed, What: "o/r", Said: "500"}, "", problem.TypeFailed, "(500); try again later"},
		{github.Fault{What: "o/r"}, "nw-x token set", problem.TypeNotFound, "if it is private, set a token: nw-x token set"},
		{github.Fault{What: "o/r"}, "", problem.TypeNotFound, "if it is private, a GitHub token is needed"},
		{github.Fault{What: "o/r", Token: true}, "nw-x token set", problem.TypeNotFound, "check what it can see; nw-x token set"},
		{github.Fault{What: "x in o/r v1", Token: true, Seen: true}, "nw-x token set", problem.TypeNotFound, "x in o/r v1 was not found"},
	}
	for _, c := range cases {
		f := c.fault.Failure(c.fix)
		if f.Type != c.typ || f.Reason != c.fault.Reason || !strings.HasSuffix(f.Detail, c.detailEnds) {
			t.Errorf("%+v said %s/%s %q; want %s/%s ending %q", c.fault, f.Type, f.Reason, f.Detail, c.typ, c.fault.Reason, c.detailEnds)
		}
		if f.Until != c.fault.Until || f.NewName != c.fault.NewName || strings.Join(f.Need, ",") != strings.Join(c.fault.Need, ",") {
			t.Errorf("%+v lost what a program needs: %+v", c.fault, f)
		}
	}
}
