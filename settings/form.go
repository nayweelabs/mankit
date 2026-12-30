package settings

import (
	"fmt"
	"regexp"
	"time"

	"go.naywee.com/mankit/v5/problem"
)

// The contracts' forms of a value, their one home in Go; a test keeps each the same as the schema's pattern.
var (
	// durationForm is contracts mankit/v1 queue-settings' wait.value: hours, minutes and seconds, a fraction taken, such as 45s, 1.5s or 2m0s.
	durationForm = regexp.MustCompile(`^([0-9]+(\.[0-9]+)?(h|m|s))+$`)
	// wordForm is contracts mankit/v5 notice's meaning, and app-config's notify.as.fallback and place words: a lowercase letter, then lowercase letters, digits and '-'.
	wordForm = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// Duration is value of k as a duration in the contracts' form (durationForm), above zero; a key with a floor of its own, such as the queue's, checks it after.
// What it refuses is said with ADR-S21's reasons: empty for nothing, wrong_type for no duration of that form, out_of_range for zero.
func Duration(k Key, value string) (time.Duration, error) {
	such := ""
	if k.Default != "" {
		such = ", such as " + k.Default
	}
	if value == "" {
		return 0, problem.Fail(problem.TypeRefused, "empty", fmt.Sprintf("%s needs a duration of hours, minutes and seconds%s", k.Name, such))
	}
	d, err := time.ParseDuration(value)
	if !durationForm.MatchString(value) || err != nil {
		return 0, problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("%s is %q, which is no duration of hours, minutes and seconds%s", k.Name, value, such))
	}
	if d <= 0 {
		return 0, problem.Fail(problem.TypeRefused, "out_of_range", fmt.Sprintf("%s is %q; it takes a duration above zero%s", k.Name, value, such))
	}
	return d, nil
}

// Word says whether s is a word of the contracts' form (wordForm), such as a notice's meaning or a place.
func Word(s string) bool { return wordForm.MatchString(s) }
