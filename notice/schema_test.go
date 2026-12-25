package notice_test

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/notice"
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
	for _, k := range notice.Keys {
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
		t.Errorf("notice.Keys %v, the schema's properties %v", keys, named)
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
		t.Errorf("notice.Keys %v, the schema's propertyNames enum %v", keys, enum)
	}

	patterns, _ := spec["patternProperties"].(map[string]any)
	if _, ok := patterns[keyForm]; !ok || len(patterns) != 1 {
		t.Fatalf("the schema's patternProperties %v, want only its propertyNames pattern %q", patterns, keyForm)
	}
	form := regexp.MustCompile(keyForm)
	for _, m := range []string{notice.Question, notice.Success, notice.Info, notice.Warning, notice.Error, "harvest"} {
		if !form.MatchString(notice.ShowKey(m)) {
			t.Errorf("ShowKey(%q) is %q, which the schema's %s does not take", m, notice.ShowKey(m), keyForm)
		}
	}
	if form.MatchString(notice.FallbackKey) || form.MatchString(notice.ShowKey("Not A Word")) {
		t.Errorf("the schema's %s takes a key that is no notify.as.<word>.show", keyForm)
	}

	kind, _ := defs["displayKind"].(map[string]any)
	kinds := sortedStrings(t, kind["enum"], "$defs.displayKind enum")
	for _, name := range []string{notice.ShowKey(notice.Question), notice.UndoKindKey} {
		k, _ := settings.Find(notice.Keys, name)
		values := slices.Sorted(slices.Values(k.Values))
		if !slices.Equal(values, kinds) {
			t.Errorf("%s takes %v, the schema's display kinds are %v", name, values, kinds)
		}
	}
}

// Every default of Keys is a value the schema takes.
func TestKeysDefaultsMeetTheAppConfig(t *testing.T) {
	spec := map[string]any{}
	for _, k := range notice.Keys {
		if k.Default != "" {
			spec[k.Name] = k.Default
		}
	}
	doc, err := json.Marshal(map[string]any{"apiVersion": "naywee/shop/config/v1", "kind": "Config", "metadata": map[string]any{"id": "shop"}, "spec": spec})
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate(appConfig, doc); err != nil {
		t.Fatalf("the defaults %v: %v", spec, err)
	}
}
