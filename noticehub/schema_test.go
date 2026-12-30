package noticehub_test

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/noticehub"
	"go.naywee.com/mankit/v5/settings"
)

const appConfig = "mankit/v5/app-config.schema.json"

// appConfigSpec is $defs.spec of contracts mankit/v5 app-config in the pinned module, and its $defs.
func appConfigSpec(t *testing.T) (spec, defs map[string]any) {
	t.Helper()
	b, err := contracts.FS.ReadFile(appConfig)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]any `json:"$defs"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	spec, _ = doc.Defs["spec"].(map[string]any)
	if spec == nil {
		t.Fatalf("%s: no $defs.spec", appConfig)
	}
	return spec, doc.Defs
}

func sortedStrings(t *testing.T, v any, what string) []string {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: no list at %s", appConfig, what)
	}
	var out []string
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// Keys is a copy of the schema's notify keys, as it holds what the schema writes only as text (defaults, help, checks), so a test keeps the two the same.
func TestKeysAreTheAppConfigNotifyKeys(t *testing.T) {
	spec, defs := appConfigSpec(t)
	var keys []string
	for _, k := range noticehub.Keys {
		keys = append(keys, k.Name)
	}
	slices.Sort(keys)

	var named []string
	props, _ := spec["properties"].(map[string]any)
	for name := range props {
		if strings.HasPrefix(name, "notify.") {
			named = append(named, name)
		}
	}
	slices.Sort(named)
	if !slices.Equal(keys, named) {
		t.Errorf("noticehub.Keys %v, the schema's properties %v", keys, named)
	}

	names, _ := spec["propertyNames"].(map[string]any)
	anyOf, _ := names["anyOf"].([]any)
	var enum []string
	var keyForm string
	for _, branch := range anyOf {
		m, _ := branch.(map[string]any)
		if e, ok := m["enum"]; ok {
			enum = sortedStrings(t, e, "propertyNames enum")
		}
		if p, ok := m["pattern"].(string); ok {
			keyForm = p
		}
	}
	if !slices.Equal(keys, enum) {
		t.Errorf("noticehub.Keys %v, the schema's propertyNames enum %v", keys, enum)
	}

	patterns, _ := spec["patternProperties"].(map[string]any)
	if _, ok := patterns[keyForm]; !ok || len(patterns) != 1 {
		t.Fatalf("the schema's patternProperties %v, want only its propertyNames pattern %q", patterns, keyForm)
	}
	form := regexp.MustCompile(keyForm)
	for _, m := range []string{noticehub.Question, noticehub.Success, noticehub.Info, noticehub.Warning, noticehub.Error, "harvest"} {
		if !form.MatchString(noticehub.ShowKey(m)) {
			t.Errorf("ShowKey(%q) is %q, which the schema's %s does not take", m, noticehub.ShowKey(m), keyForm)
		}
	}
	if form.MatchString(noticehub.ShowKey("Not A Word")) {
		t.Errorf("the schema's %s takes a key that is no notify.as.<word>.show", keyForm)
	}
	// notify.as.fallback.show has the pattern's form; the schema refuses it by its propertyNames not const alone.
	if err := validateSpec(map[string]any{noticehub.ShowKey("fallback"): noticehub.KindToast}); err == nil {
		t.Errorf("the schema takes %s, but fallback is no meaning word", noticehub.ShowKey("fallback"))
	}

	// Each notify key's form in the schema is the one Keys gives it: a display kind its Values, a place word Values of that word's form, a duration or the fallback word a Check.
	kind, _ := defs["displayKind"].(map[string]any)
	kinds := sortedStrings(t, kind["enum"], "$defs.displayKind enum")
	place, _ := defs["placeWord"].(map[string]any)
	placeForm := regexp.MustCompile(place["pattern"].(string))
	var placeWords []string
	for name, p := range props {
		if !strings.HasPrefix(name, "notify.") {
			continue
		}
		k, ok := settings.Find(noticehub.Keys, name)
		if !ok {
			continue
		}
		m, _ := p.(map[string]any)
		ref, _ := m["$ref"].(string)
		switch {
		case ref == "#/$defs/displayKind":
			if values := slices.Sorted(slices.Values(k.Values)); !slices.Equal(values, kinds) || k.Check != nil {
				t.Errorf("%s takes %v and a check %v; the schema gives it the display kinds %v alone", name, values, k.Check != nil, kinds)
			}
		case ref == "#/$defs/placeWord":
			if len(k.Values) == 0 || k.Check != nil {
				t.Errorf("%s has no known place words, or a check; the schema gives it a place word", name)
			}
			if placeWords == nil {
				placeWords = k.Values
			}
			if !slices.Equal(k.Values, placeWords) {
				t.Errorf("%s takes %v, another place key %v; every place word key takes the same places", name, k.Values, placeWords)
			}
			for _, v := range k.Values {
				if !placeForm.MatchString(v) || slices.Contains(kinds, v) {
					t.Errorf("%s takes %q, which is no place word of the schema's %s, or is a display kind", name, v, placeForm)
				}
			}
		case isDuration(m):
			if len(k.Values) != 0 || k.Check == nil || k.Check(k, "1.5s") != nil || k.Check(k, "500ms") == nil {
				t.Errorf("%s is no duration check; the schema gives it a duration", name)
			}
		case name == noticehub.FallbackKey && ref == "" && m["pattern"] != nil:
			if len(k.Values) != 0 || k.Check == nil || k.Check(k, "harvest") != nil || k.Check(k, "Not A Word") == nil {
				t.Errorf("%s is no word check; the schema gives it the meaning word", name)
			}
		default:
			t.Errorf("%s has a form in the schema this test does not know: %v", name, m)
		}
	}
}

// isDuration is a property that is null or mankit/v1 queue-settings' wait.value, the contracts' duration.
func isDuration(p map[string]any) bool {
	anyOf, _ := p["anyOf"].([]any)
	for _, branch := range anyOf {
		m, _ := branch.(map[string]any)
		if ref, _ := m["$ref"].(string); strings.HasSuffix(ref, "mankit/v1/queue-settings.schema.json#/$defs/data/properties/wait/properties/value") {
			return true
		}
	}
	return false
}

// validateSpec is contracts.Validate of an app's config whose spec is spec, against mankit/v5 app-config.
func validateSpec(spec map[string]any) error {
	doc, err := json.Marshal(map[string]any{"apiVersion": "naywee/shop/config/v1", "kind": "Config", "metadata": map[string]any{"id": "shop"}, "spec": spec})
	if err != nil {
		return err
	}
	return contracts.Validate(appConfig, doc)
}

// Every default of Keys is a value the schema takes.
func TestKeysDefaultsMeetTheAppConfig(t *testing.T) {
	spec := map[string]any{}
	for _, k := range noticehub.Keys {
		if k.Default != "" {
			spec[k.Name] = k.Default
		}
	}
	if err := validateSpec(spec); err != nil {
		t.Fatalf("the defaults %v: %v", spec, err)
	}
}
