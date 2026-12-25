package settings_test

import (
	"errors"
	"testing"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
)

// Every app has retention.events.days, retention.events.size-mb, retention.logs.days and retention.logs.size-mb, read through Load, so their variables work and the help names them; each takes a whole number within its limits and refuses the rest with ADR-S21's reasons.
func TestTheRetentionKeysTakeWholeNumbersWithinTheirLimits(t *testing.T) {
	keys := settings.Keys("app")
	for _, tt := range []struct {
		key         settings.Key
		def, lo, hi string
		under, past string
	}{
		{settings.RetentionEventsDays, "30", "1", "3650", "0", "3651"},
		{settings.RetentionEventsSize, "200", "10", "100000", "9", "100001"},
		{settings.RetentionLogsDays, "90", "1", "3650", "0", "3651"},
		{settings.RetentionLogsSize, "500", "10", "100000", "9", "100001"},
	} {
		k, ok := settings.Find(keys, tt.key.Name)
		if !ok || !k.Loaded || k.ReadOnly || k.Check == nil || k.Default != tt.def {
			t.Fatalf("%s in the keys: %v, %+v", tt.key.Name, ok, k)
		}
		for _, v := range []string{tt.lo, tt.hi, tt.def} {
			if err := k.Check(k, v); err != nil {
				t.Errorf("%s %s refused: %v", k.Name, v, err)
			}
		}
		for v, reason := range map[string]string{"": "empty", tt.under: "out_of_range", tt.past: "out_of_range", "-5": "out_of_range", "abc": "wrong_type", "1.5": "wrong_type", "+20": "wrong_type", "020": "wrong_type", "30d": "wrong_type"} {
			err := k.Check(k, v)
			var p *problem.Problem
			if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != reason {
				t.Errorf("%s %q: %v, want refused %s", k.Name, v, err, reason)
			}
		}
	}
}
