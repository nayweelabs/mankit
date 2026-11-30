package problem_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tugbayatilla/mankit/v4/problem"
)

// Is finds a Problem of the type, wrapped or not, and nothing else.
func TestIsFindsTheTypeWrappedOrNot(t *testing.T) {
	p := problem.Fail(problem.TypeNotFound, "", "gone")
	for _, c := range []struct {
		err  error
		typ  string
		want bool
	}{
		{p, problem.TypeNotFound, true},
		{fmt.Errorf("reading: %w", p), problem.TypeNotFound, true},
		{p, problem.TypeRefused, false},
		{errors.New("not_found"), problem.TypeNotFound, false},
		{nil, problem.TypeNotFound, false},
	} {
		if got := problem.Is(c.err, c.typ); got != c.want {
			t.Errorf("Is(%v, %q) = %v, want %v", c.err, c.typ, got, c.want)
		}
	}
}
