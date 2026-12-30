package settings

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/problem"
)

// pattern is the pattern at the path of keys, map keys and array indexes, in a schema file of contracts.
func pattern(t *testing.T, file string, keys ...string) string {
	t.Helper()
	b, err := contracts.FS.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i >= len(x) {
				t.Fatalf("%s: no %s", file, k)
			}
			v = x[i]
		default:
			t.Fatalf("%s: no %s", file, k)
		}
	}
	m, _ := v.(map[string]any)
	p, ok := m["pattern"].(string)
	if !ok {
		t.Fatalf("%s: no pattern at %v", file, keys)
	}
	return p
}

// The forms are the contracts' own patterns, so the Go copy cannot drift from the schema.
func TestTheFormsAreTheContractsPatterns(t *testing.T) {
	for _, c := range []struct {
		got, want, what string
	}{
		{durationForm.String(), pattern(t, "mankit/v1/queue-settings.schema.json", "$defs", "data", "properties", "wait", "properties", "value"), "queue-settings wait.value"},
		{wordForm.String(), pattern(t, "mankit/v5/notice.schema.json", "properties", "meaning"), "notice meaning"},
		{wordForm.String(), pattern(t, "mankit/v5/notice.shown.schema.json", "allOf", "1", "properties", "data", "properties", "place"), "notice.shown place"},
		{wordForm.String(), pattern(t, "mankit/v5/app-config.schema.json", "$defs", "spec", "properties", "notify.as.fallback"), "app-config notify.as.fallback"},
		{wordForm.String(), pattern(t, "mankit/v5/app-config.schema.json", "$defs", "placeWord"), "app-config place word"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, the schema says %s", c.what, c.got, c.want)
		}
	}
}

func TestDurationTakesTheContractsFormAboveZero(t *testing.T) {
	k := Key{Name: "notify.toast.time", Default: "10s"}
	for _, v := range []string{"10s", "1.5s", "0.5s", "2m0s", "1h30m"} {
		if _, err := Duration(k, v); err != nil {
			t.Errorf("%s refused: %v", v, err)
		}
	}
	for v, reason := range map[string]string{"": "empty", "500ms": "wrong_type", "10": "wrong_type", "-1s": "wrong_type", "ten": "wrong_type", "0s": "out_of_range", "0.0m": "out_of_range"} {
		_, err := Duration(k, v)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != reason {
			t.Errorf("%q: got %v, want refused %s", v, err, reason)
		}
	}
}
