package features_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.naywee.com/mankit/v5/features"
)

var all = []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files"}}

// memory is a store held in the test, as an app's config would hold it.
func memory(off ...string) features.Store {
	return features.Store{
		Off: func() ([]string, error) { return slices.Clone(off), nil },
		Keep: func(id string, shut bool) error {
			off = slices.DeleteFunc(off, func(o string) bool { return o == id })
			if shut {
				off = append(off, id)
			}
			return nil
		},
	}
}

func states(t *testing.T, l *features.List) []features.State {
	t.Helper()
	got, err := l.States()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEveryFeatureIsOnUntilSomethingClosesIt(t *testing.T) {
	want := []features.State{{Feature: all[0], On: true}, {Feature: all[1], On: true}, {Feature: features.MCP, On: true}, {Feature: features.StreamingLogs, On: true}}
	if got := states(t, features.New(all, memory())); !reflect.DeepEqual(got, want) {
		t.Fatalf("states = %+v", got)
	}
}

func TestTheSwitchClosesAndOpensOnlyWhatItClosed(t *testing.T) {
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"export"}, nil }}
	l := features.New(all, memory(), public)
	if err := l.Set("edit", false); err != nil {
		t.Fatal(err)
	}
	if err := l.Set("export", true); err != nil {
		t.Fatal(err)
	}
	got := states(t, l)
	if got[0].On || got[0].By != features.Switch || got[1].On || got[1].By != "public" {
		t.Fatalf("states = %+v, want edit off by switch and export still off by public", got)
	}
}

func TestTheSwitchIsNamedFirstWhenSeveralClose(t *testing.T) {
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"edit"}, nil }}
	if got := states(t, features.New(all, memory("edit"), public)); got[0].By != features.Switch {
		t.Fatalf("edit closed by %q", got[0].By)
	}
}

func TestAnUnknownIdIsRefusedWithTheListAndNothingIsKept(t *testing.T) {
	kept := false
	l := features.New(all, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { kept = true; return nil }})
	if err := l.Set("nope", false); err == nil || err.Error() != `unknown feature "nope"; the features are edit, export, mcp, streaming-logs` || kept {
		t.Fatalf("err = %v, kept = %v", err, kept)
	}
}

func TestAStoreThatCannotBeReadIsSaid(t *testing.T) {
	broken := errors.New("cannot read")
	if _, err := features.New(all, features.Store{Off: func() ([]string, error) { return nil, broken }}).States(); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
}

func TestOnSaysWhetherOneFeatureIsOnNow(t *testing.T) {
	l := features.New(all, memory("export"))
	edit, err := l.On("edit")
	if err != nil || !edit {
		t.Fatalf("edit on = %v, %v", edit, err)
	}
	if export, err := l.On("export"); err != nil || export {
		t.Fatalf("export on = %v, %v", export, err)
	}
	if _, err := l.On("nope"); err == nil {
		t.Fatal("an unknown id is on")
	}
}

func TestAModuleIsAttachedToItsFeatureOnce(t *testing.T) {
	l := features.New(all, memory())
	if err := l.Attach("export", "exporter"); err != nil {
		t.Fatal(err)
	}
	if got := l.Parts(); !reflect.DeepEqual(got, []features.Part{{ID: "export", Part: "exporter"}}) {
		t.Fatalf("parts = %+v", got)
	}
	if err := l.Attach("export", "another"); err == nil {
		t.Fatal("a second module was attached to export")
	}
	if err := l.Attach("nope", "x"); err == nil {
		t.Fatal("a module was attached to an unknown feature")
	}
}

// held is a module that lets go when its feature is switched off.
type held struct{ off int }

func (h *held) SwitchedOff() { h.off++ }

func TestSwitchingOffTellsTheModuleAtOnce(t *testing.T) {
	l := features.New(all, memory())
	m := &held{}
	if err := l.Attach("export", m); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		id string
		on bool
	}{{"export", true}, {"edit", false}, {"export", false}} {
		if err := l.Set(step.id, step.on); err != nil {
			t.Fatal(err)
		}
	}
	if m.off != 1 {
		t.Fatalf("the module was told %d times, want once", m.off)
	}
}

// keeping is a store that keeps on as well as off, as an app's config would, safe for concurrent use as serving needs.
type keeping struct {
	mu      sync.Mutex
	off, on []string
}

func (k *keeping) store() features.Store {
	read := func(ids *[]string) func() ([]string, error) {
		return func() ([]string, error) {
			k.mu.Lock()
			defer k.mu.Unlock()
			return slices.Clone(*ids), nil
		}
	}
	return features.Store{
		Off: read(&k.off),
		On:  read(&k.on),
		Keep: func(id string, off bool) error {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.off = slices.DeleteFunc(k.off, func(o string) bool { return o == id })
			k.on = slices.DeleteFunc(k.on, func(o string) bool { return o == id })
			if off {
				k.off = append(k.off, id)
			} else {
				k.on = append(k.on, id)
			}
			return nil
		},
	}
}

// needy is a free feature that needs two values and starts off, beside one that needs a value and starts on.
var needy = []features.Feature{
	{ID: "telemetry", Title: "Telemetry", Covers: "traces", StartsOff: true, Needs: []features.Value{
		{Name: "OTEL_EXPORTER_OTLP_ENDPOINT", Purpose: "where traces go"},
		{Name: "OTEL_SERVICE_NAME", Purpose: "the name traces carry"},
	}},
	{ID: "mail", Title: "Mail", Covers: "notices", Needs: []features.Value{{Name: "SMTP_HOST", Purpose: "the mail server"}}},
	{ID: "edit", Title: "Edit", Covers: "changes"},
}

// set is a lookup over values held in the test, as an app's environment would hold them.
func set(values map[string]bool) features.Lookup {
	var mu sync.Mutex
	return func(name string) bool {
		mu.Lock()
		defer mu.Unlock()
		return values[name]
	}
}

var everyValue = map[string]bool{"OTEL_EXPORTER_OTLP_ENDPOINT": true, "OTEL_SERVICE_NAME": true, "SMTP_HOST": true}

func TestAFeatureThatStartsOffIsOffUntilSwitchedOnAndTheOnIsKept(t *testing.T) {
	k := &keeping{}
	l := features.New(needy, k.store()).WithLookup(set(everyValue))
	if got := states(t, l); got[0].On || got[0].By != features.Default || !got[1].On || !got[2].On {
		t.Fatalf("states = %+v, want telemetry off by default and the rest on", got)
	}
	if err := l.Set("telemetry", true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(k.on, []string{"telemetry"}) {
		t.Fatalf("kept on %v, want telemetry", k.on)
	}
	fresh := features.New(needy, k.store()).WithLookup(set(everyValue))
	if got := states(t, fresh); !got[0].On || got[0].Broken() {
		t.Fatalf("telemetry read by a fresh list = %+v, want on", got[0])
	}
	if err := fresh.Set("telemetry", false); err != nil {
		t.Fatal(err)
	}
	if got := states(t, fresh); got[0].On || got[0].By != features.Switch {
		t.Fatalf("telemetry = %+v, want off by switch", got[0])
	}
}

func TestSwitchingOnWithoutItsValuesIsRefusedNamingEveryOneAndNothingIsKept(t *testing.T) {
	kept := false
	store := features.Store{
		Off:  func() ([]string, error) { return nil, nil },
		On:   func() ([]string, error) { return nil, nil },
		Keep: func(string, bool) error { kept = true; return nil },
	}
	l := features.New(needy, store).WithLookup(set(map[string]bool{}))
	err := l.Set("telemetry", true)
	var nv *features.NeedsValues
	if !errors.As(err, &nv) || nv.ID != "telemetry" || !reflect.DeepEqual(nv.Missing, needy[0].Needs) || kept {
		t.Fatalf("err = %v, kept = %v, want both values named and nothing kept", err, kept)
	}
	if want := "the feature telemetry needs values that are not set: OTEL_EXPORTER_OTLP_ENDPOINT (where traces go), OTEL_SERVICE_NAME (the name traces carry)"; err.Error() != want {
		t.Fatalf("message = %q", err)
	}
	if err := l.Set("telemetry", false); err != nil || !kept {
		t.Fatalf("switching off was refused: %v", err)
	}
}

func TestSwitchingOnSucceedsOnceItsValuesAreSet(t *testing.T) {
	values := map[string]bool{"OTEL_EXPORTER_OTLP_ENDPOINT": true}
	l := features.New(needy, (&keeping{}).store()).WithLookup(set(values))
	if err := l.Set("telemetry", true); err == nil {
		t.Fatal("switched on with a value missing")
	}
	values["OTEL_SERVICE_NAME"] = true
	if err := l.Set("telemetry", true); err != nil {
		t.Fatal(err)
	}
	if on, err := l.On("telemetry"); err != nil || !on {
		t.Fatalf("telemetry on = %v, %v", on, err)
	}
}

func TestAFeatureOnThatLosesAValueIsBrokenAloneAndSaysWhatItMisses(t *testing.T) {
	values := map[string]bool{"SMTP_HOST": true}
	l := features.New(needy, (&keeping{}).store()).WithLookup(set(values))
	if broken, err := l.Broken(); err != nil || len(broken) != 0 {
		t.Fatalf("broken = %+v, %v with every value set", broken, err)
	}
	delete(values, "SMTP_HOST")
	broken, err := l.Broken()
	if err != nil || len(broken) != 1 || broken[0].ID != "mail" || !reflect.DeepEqual(broken[0].Missing, needy[1].Needs) {
		t.Fatalf("broken = %+v, %v, want mail missing SMTP_HOST", broken, err)
	}
	on, err := l.On("mail")
	var nv *features.NeedsValues
	if on || !errors.As(err, &nv) || !reflect.DeepEqual(nv.Missing, needy[1].Needs) {
		t.Fatalf("mail on = %v, %v, want refused naming SMTP_HOST", on, err)
	}
	if on, err := l.On("edit"); err != nil || !on {
		t.Fatalf("edit on = %v, %v, want on beside the broken mail", on, err)
	}
	if got := states(t, l); got[0].Missing != nil {
		t.Fatalf("telemetry = %+v: a feature that is off is not broken", got[0])
	}
}

func TestAFeatureClosedAndMissingAValueIsOffByTheCloserNotBroken(t *testing.T) {
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"mail"}, nil }}
	l := features.New(needy, (&keeping{}).store(), public).WithLookup(set(map[string]bool{}))
	if got := states(t, l); got[1].On || got[1].By != "public" || got[1].Missing != nil {
		t.Fatalf("mail = %+v, want off by public and not broken", got[1])
	}
	if on, err := l.On("mail"); on || err != nil {
		t.Fatalf("mail on = %v, %v, want off and no error", on, err)
	}
}

func TestACloserStillClosesAFeatureSwitchedOnWithItsValues(t *testing.T) {
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"telemetry"}, nil }}
	l := features.New(needy, (&keeping{}).store(), public).WithLookup(set(everyValue))
	if err := l.Set("telemetry", true); err != nil {
		t.Fatal(err)
	}
	if got := states(t, l); got[0].On || got[0].By != "public" {
		t.Fatalf("telemetry = %+v, want off by public", got[0])
	}
}

func TestBrokenSaysAStoreThatCannotBeRead(t *testing.T) {
	broken := errors.New("cannot read")
	if _, err := features.New(all, features.Store{Off: func() ([]string, error) { return nil, broken }}).Broken(); !errors.Is(err, broken) {
		t.Fatalf("err = %v", err)
	}
}

func TestAListThatCannotAnswerForItsFeaturesIsRefusedAtAttach(t *testing.T) {
	if err := features.New(needy[1:], memory()).Attach("mail", "mailer"); err == nil {
		t.Fatal("attached a feature that needs a value to a list without a lookup")
	}
	if err := features.New(needy[:1], memory()).WithLookup(set(everyValue)).Attach("telemetry", "tracer"); err == nil {
		t.Fatal("attached a feature that starts off to a store that keeps no on")
	}
}

func TestSwitchingAndAskingAtOnceIsSafe(t *testing.T) {
	l := features.New(needy, (&keeping{}).store()).WithLookup(set(everyValue))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if err := l.Set("mail", i%2 == 0); err != nil {
					t.Error(err)
				}
				if _, err := l.On("mail"); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestAFeatureInBothOffAndOnIsOff(t *testing.T) {
	k := &keeping{off: []string{"telemetry"}, on: []string{"telemetry"}}
	if got := states(t, features.New(needy, k.store()).WithLookup(set(everyValue))); got[0].On || got[0].By != features.Switch {
		t.Fatalf("telemetry = %+v, want off by switch", got[0])
	}
}

func TestAFeatureThatStartsOffIsOffByItsDefaultBeforeACloser(t *testing.T) {
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"telemetry"}, nil }}
	if got := states(t, features.New(needy, (&keeping{}).store(), public).WithLookup(set(everyValue))); got[0].On || got[0].By != features.Default {
		t.Fatalf("telemetry = %+v, want off by default", got[0])
	}
}

// An enterprise feature that says StartsOff needs no Store.On, as it starts on once unlocked (ADR-E9).
func TestAnEnterpriseFeatureThatSaysStartsOffNeedsNoStoreOn(t *testing.T) {
	feats := []features.Feature{{ID: "sync", Title: "Sync", Covers: "copies", StartsOff: true, Tier: features.Enterprise}}
	store := memory()
	store.On = nil
	if _, err := features.New(feats, store).States(); err != nil {
		t.Fatalf("States() = %v, want no wiring error", err)
	}
}

// An enterprise feature starts on once unlocked, whatever StartsOff says (ADR-E9): the license keeps it off while locked, the owner's off is kept, and a free one still starts off.
func TestAnUnlockedEnterpriseFeatureStartsOn(t *testing.T) {
	feats := []features.Feature{
		{ID: "sync", Title: "Sync", Covers: "copies", StartsOff: true, Tier: features.Enterprise, Needs: []features.Value{{Name: "SYNC_URL", Purpose: "where copies go"}}},
		{ID: "tracing", Title: "Tracing", Covers: "traces", StartsOff: true},
	}
	unlocked := features.Closer{By: features.License, Closed: func() ([]string, error) { return nil, nil }}
	locked := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"sync"}, nil }}
	cases := map[string]struct {
		off    []string
		closer features.Closer
		values map[string]bool
		on     bool
		by     string
		miss   bool
	}{
		"trial or license, no switch":     {closer: unlocked, values: map[string]bool{"SYNC_URL": true}, on: true},
		"unlocked without its values":     {closer: unlocked, values: map[string]bool{}, on: true, miss: true},
		"locked":                          {closer: locked, values: map[string]bool{"SYNC_URL": true}, by: features.License},
		"unlocked, switched off by owner": {off: []string{"sync"}, closer: unlocked, values: map[string]bool{"SYNC_URL": true}, by: features.Switch},
	}
	for name, c := range cases {
		store := memory(c.off...)
		store.On = func() ([]string, error) { return nil, nil }
		got := states(t, features.New(feats, store, c.closer).WithLookup(set(c.values)))
		if got[0].On != c.on || got[0].By != c.by || got[0].Broken() != c.miss || got[0].StartsOff {
			t.Errorf("%s: sync = %+v, want on %v by %q, missing %v, and not starting off", name, got[0], c.on, c.by, c.miss)
		}
		if got[1].On || got[1].By != features.Default || !got[1].StartsOff {
			t.Errorf("%s: tracing = %+v, want off by default", name, got[1])
		}
	}
	raw, err := json.Marshal(states(t, features.New(feats[:1], memory(), unlocked).WithLookup(set(everyValue))))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "startsOff") {
		t.Fatalf("answer = %s, want no startsOff for a feature that starts on", raw)
	}
}

func TestATierIsAnsweredAndFreeIsLeftOut(t *testing.T) {
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	raw, err := json.Marshal(states(t, features.New(tiered, memory())))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); strings.Count(got, `"tier"`) != 2 || strings.Count(got, `"tier":"enterprise"`) != 2 {
		t.Fatalf("answer = %s, want only sync's and mcp's tier, enterprise", got)
	}
}

// Only an enterprise feature can be locked (ADR-L2): a license closer naming a free feature leaves it on.
func TestALicenseLocksEnterpriseFeaturesOnly(t *testing.T) {
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes", Tier: features.Free}, {ID: "export", Title: "Export", Covers: "files"}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"edit", "export", "sync"}, nil }}
	got := states(t, features.New(tiered, memory(), license))
	if !got[0].On || !got[1].On || got[2].On || got[2].By != features.License {
		t.Fatalf("states = %+v, want edit and export on, sync locked by license", got)
	}
}

func TestATierTheListDoesNotKnowIsRefused(t *testing.T) {
	l := features.New([]features.Feature{{ID: "sync", Title: "Sync", Covers: "copies", Tier: "gold"}}, memory())
	if _, err := l.States(); err == nil || err.Error() != `features: sync has the tier "gold"; the tiers are free, pro and enterprise` {
		t.Fatalf("states of a list with an unknown tier: err = %v", err)
	}
	if err := l.Attach("sync", struct{}{}); err == nil {
		t.Fatal("attached to a list with an unknown tier")
	}
}

// The tiers stand in the order free < pro < enterprise, an empty tier being free, and a tier outside the order is at least none (ADR-L2).
func TestTheTiersAreOrderedFreeProEnterprise(t *testing.T) {
	for _, c := range []struct {
		t, o features.Tier
		want bool
	}{
		{features.Free, features.Free, true}, {"", features.Free, true}, {features.Free, features.Pro, false},
		{features.Pro, features.Free, true}, {features.Pro, features.Pro, true}, {features.Pro, features.Enterprise, false},
		{features.Enterprise, features.Pro, true}, {features.Enterprise, "", true}, {"gold", features.Free, false}, {features.Enterprise, "gold", false},
	} {
		if got := c.t.AtLeast(c.o); got != c.want {
			t.Errorf("%q.AtLeast(%q) = %v, want %v", c.t, c.o, got, c.want)
		}
	}
}

// A list with a pro feature is taken and answers its tier; a license locks the pro feature as it locks an enterprise one, never a free one (ADR-L2).
func TestALicenseLocksAProFeature(t *testing.T) {
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"edit", "export", "sync"}, nil }}
	l := features.New(tiered, memory(), license)
	got := states(t, l)
	if !got[0].On || got[1].On || got[1].By != features.License || got[1].Tier != features.Pro || got[2].On {
		t.Fatalf("states = %+v, want edit on, export and sync locked by license", got)
	}
	if locked, err := l.Locked("export"); err != nil || !locked {
		t.Fatalf("export locked = %v, %v", locked, err)
	}
	if !tiered[1].Lockable() || !tiered[2].Lockable() || tiered[0].Lockable() {
		t.Fatal("lockable is not pro or enterprise")
	}
}

// A pro feature never starts off, as an enterprise one: it needs no store that keeps on, and starts on once unlocked (ADR-E9).
func TestAProFeatureThatSaysStartsOffNeedsNoStoreOn(t *testing.T) {
	got := states(t, features.New([]features.Feature{{ID: "export", Title: "Export", Covers: "files", StartsOff: true, Tier: features.Pro}}, memory()))
	if !got[0].On || got[0].StartsOff {
		t.Fatalf("states = %+v, want export on", got)
	}
}

// An empty tier is answered as free; a set tier as it is.
func TestTierOrFreeNamesAnEmptyTierFree(t *testing.T) {
	for tier, want := range map[features.Tier]features.Tier{"": features.Free, features.Free: features.Free, features.Enterprise: features.Enterprise} {
		if got := (features.Feature{ID: "sync", Tier: tier}).TierOrFree(); got != want {
			t.Errorf("tier %q: TierOrFree = %q, want %q", tier, got, want)
		}
	}
}

// Locked is true only for an enterprise feature a closer by License closes, never a free one, nor the switch or the default, whatever the order of the closers.
func TestLockedIsWhatNoSwitchOpensInAnyOrderOfClosers(t *testing.T) {
	feats := []features.Feature{{ID: "edit"}, {ID: "sync", StartsOff: true, Tier: features.Enterprise}, {ID: "publishing-events", Tier: features.Enterprise}}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"edit", "sync"}, nil }}
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"sync", "publishing-events"}, nil }}
	for name, closers := range map[string][]features.Closer{"license first": {license, public}, "license last": {public, license}} {
		store := memory("edit", "sync")
		store.On = func() ([]string, error) { return nil, nil }
		list := features.New(feats, store, closers...)
		for id, want := range map[string]bool{"edit": false, "sync": true, "publishing-events": false} {
			if locked, err := list.Locked(id); err != nil || locked != want {
				t.Fatalf("%s: %s locked %v, %v; want %v", name, id, locked, err, want)
			}
		}
		if _, err := list.Locked("nope"); err == nil {
			t.Fatalf("%s: an unknown id was taken", name)
		}
	}
}

// offVariable names a feature's off variable as serve's App.FeatureOffVariable does for nw-designer.
func offVariable(id string) string { return "NW_DESIGNER_FEATURE_" + strings.ToUpper(id) + "_OFF" }

// The machine's variable switches a feature off whatever a license opens or the owner switched on (ADR-E9), and only true counts.
func TestEnvOffBeatsALicenseYesAndAConfigOn(t *testing.T) {
	feats := []features.Feature{
		{ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise},
		{ID: "tracing", Title: "Tracing", Covers: "traces", StartsOff: true},
		{ID: "edit", Title: "Edit", Covers: "changes"},
	}
	t.Setenv("NW_DESIGNER_FEATURE_SYNC_OFF", "true")
	t.Setenv("NW_DESIGNER_FEATURE_TRACING_OFF", "true")
	t.Setenv("NW_DESIGNER_FEATURE_EDIT_OFF", "yes")
	unlocked := features.Closer{By: features.License, Closed: func() ([]string, error) { return nil, nil }}
	store := memory()
	store.On = func() ([]string, error) { return []string{"tracing"}, nil }
	list := features.New(feats, store, unlocked, features.EnvOff(feats, offVariable))
	got := states(t, list)
	if got[0].On || got[0].By != features.Env || got[1].On || got[1].By != features.Env || !got[2].On {
		t.Fatalf("states = %+v, want sync and tracing off by env, edit on", got)
	}
	if got[0].Variable != "NW_DESIGNER_FEATURE_SYNC_OFF" || got[1].Variable != "NW_DESIGNER_FEATURE_TRACING_OFF" || got[2].Variable != "" {
		t.Fatalf("variables %q %q %q, want each feature off by env to name its own, and no other", got[0].Variable, got[1].Variable, got[2].Variable)
	}
	if released := features.StateList(got).Released().(features.StateList); released[0].Variable != "" || got[0].Variable == "" {
		t.Fatalf("Released keeps the variable, or changed the states it was given: %+v", released)
	}
	if off, err := list.OffByEnv("tracing"); err != nil || !off {
		t.Fatalf("tracing off by env %v, %v", off, err)
	}
	if off, err := list.OffByEnv("edit"); err != nil || off {
		t.Fatalf("edit off by env %v, %v", off, err)
	}
}

// The variable only closes: a feature a license keeps locked stays locked, and is named by license, the stronger lock (G-STACK-19).
func TestEnvOffNeverOpensALockedFeature(t *testing.T) {
	feats := []features.Feature{{ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	locked := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"sync"}, nil }}
	for _, value := range []string{"true", "false", ""} {
		t.Setenv("NW_DESIGNER_FEATURE_SYNC_OFF", value)
		for name, closers := range map[string][]features.Closer{"license first": {locked, features.EnvOff(feats, offVariable)}, "env first": {features.EnvOff(feats, offVariable), locked}} {
			got := states(t, features.New(feats, memory(), closers...))
			if got[0].On || got[0].By != features.License || got[0].Variable != "" {
				t.Fatalf("%q, %s: sync = %+v, want off by license", value, name, got[0])
			}
		}
	}
}

// What closes a feature is named in G-STACK-19's order, whatever the order the closers are handed in: license, env, switch, default, then any other.
func TestTheStrongestCloserIsNamed(t *testing.T) {
	feats := []features.Feature{
		{ID: "a", Tier: features.Enterprise}, // license, env, switch and public
		{ID: "b"},                            // env, switch and public
		{ID: "c", StartsOff: true},           // switch, default and public
		{ID: "d", StartsOff: true},           // default and public
		{ID: "e"},                            // public
	}
	for _, id := range []string{"a", "b"} {
		t.Setenv(offVariable(id), "true")
	}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"a"}, nil }}
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"a", "b", "c", "d", "e"}, nil }}
	env := features.EnvOff(feats, offVariable)
	want := []string{features.License, features.Env, features.Switch, features.Default, "public"}
	for name, closers := range map[string][]features.Closer{"strongest first": {license, env, public}, "weakest first": {public, env, license}} {
		store := memory("a", "b", "c")
		store.On = func() ([]string, error) { return nil, nil }
		for i, s := range states(t, features.New(feats, store, closers...))[:len(feats)] {
			if s.On || s.By != want[i] {
				t.Errorf("%s: %s = %+v, want off by %s", name, s.ID, s, want[i])
			}
		}
	}
}

// The variables are read once, as EnvOff is made at start: setting or unsetting one later changes nothing until the next start.
func TestEnvOffIsReadOnceAtStart(t *testing.T) {
	t.Setenv("NW_DESIGNER_FEATURE_EDIT_OFF", "true")
	list := features.New(all, memory(), features.EnvOff(all, offVariable))
	t.Setenv("NW_DESIGNER_FEATURE_EDIT_OFF", "")
	t.Setenv("NW_DESIGNER_FEATURE_EXPORT_OFF", "true")
	if got := states(t, list); got[0].On || got[0].By != features.Env || !got[1].On {
		t.Fatalf("states = %+v, want edit off by env and export on", got)
	}
	if got := states(t, features.New(all, memory(), features.EnvOff(all, offVariable))); !got[0].On || got[1].By != features.Env {
		t.Fatalf("states after a restart = %+v, want edit on and export off by env", got)
	}
}

// A closer that says Lock ranks with the license and no switch opens it, as a build mode would (ADR-L5): it closes a free feature too, and Locked names it.
func TestALockCloserRanksWithTheLicense(t *testing.T) {
	feats := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes", StartsOff: true}, {ID: "export", Title: "Export", Covers: "files"}}
	t.Setenv(offVariable("edit"), "true")
	build := features.Closer{By: "build", Lock: true, Closed: func() ([]string, error) { return []string{"edit"}, nil }}
	public := features.Closer{By: "public", Closed: func() ([]string, error) { return []string{"export"}, nil }}
	for name, closers := range map[string][]features.Closer{"lock first": {build, features.EnvOff(feats, offVariable), public}, "lock last": {features.EnvOff(feats, offVariable), public, build}} {
		store := memory("edit")
		store.On = func() ([]string, error) { return nil, nil }
		list := features.New(feats, store, closers...)
		if got := states(t, list); got[0].On || got[0].By != "build" || got[1].By != "public" {
			t.Fatalf("%s: states = %+v, want edit off by build and export by public", name, got)
		}
		if by, err := list.LockedBy("edit"); err != nil || by != "build" {
			t.Fatalf("%s: edit locked by %q, %v", name, by, err)
		}
		if locked, err := list.Locked("export"); err != nil || locked {
			t.Fatalf("%s: export locked %v, %v; public is no lock", name, locked, err)
		}
	}
}

// With the license and another lock both closing a feature, LockedBy and States name the license, whatever the order the closers are handed in.
func TestLockedByNamesTheLicenseFirst(t *testing.T) {
	feats := []features.Feature{{ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	build := features.Closer{By: "build", Lock: true, Closed: func() ([]string, error) { return []string{"sync"}, nil }}
	license := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{"sync"}, nil }}
	for name, closers := range map[string][]features.Closer{"build first": {build, license}, "license first": {license, build}} {
		list := features.New(feats, memory(), closers...)
		if by, err := list.LockedBy("sync"); err != nil || by != features.License {
			t.Fatalf("%s: locked by %q, %v; want license", name, by, err)
		}
		if got := states(t, list); got[0].By != features.License {
			t.Fatalf("%s: sync = %+v, want off by license, as LockedBy says", name, got[0])
		}
	}
}

// mcp is mankit's own feature in every list, which no app names: an app naming it too is refused, and its variable closes it though the app handed EnvOff only its own features (ADR-S24).
func TestEveryListHoldsMCP(t *testing.T) {
	if _, err := features.New([]features.Feature{{ID: "mcp", Title: "Mine", Covers: "free"}}, memory()).States(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("an app naming mcp: %v", err)
	}
	t.Setenv(offVariable("mcp"), "true")
	got := states(t, features.New(all, memory(), features.EnvOff(all, offVariable)))
	if last := got[len(got)-2]; last.ID != "mcp" || last.On || last.By != features.Env || last.Tier != features.Enterprise {
		t.Fatalf("mcp = %+v, want enterprise, off by env", last)
	}
}

// streaming-logs is mankit's own free feature in every list (ADR-E9): an app naming it too is refused, its variable closes it, and a license never does.
func TestEveryListHoldsStreamingLogs(t *testing.T) {
	if _, err := features.New([]features.Feature{{ID: features.StreamingLogs.ID, Title: "Mine", Covers: "free"}}, memory()).States(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("an app naming streaming-logs: %v", err)
	}
	locking := features.Closer{By: features.License, Closed: func() ([]string, error) { return []string{features.StreamingLogs.ID}, nil }}
	if on, err := features.New(all, memory(), locking).On(features.StreamingLogs.ID); err != nil || !on {
		t.Fatalf("a license closing streaming-logs: on %v, %v", on, err)
	}
	t.Setenv(offVariable(features.StreamingLogs.ID), "true")
	got := states(t, features.New(all, memory(), features.EnvOff(all, offVariable)))
	if last := got[len(got)-1]; last.ID != features.StreamingLogs.ID || last.On || last.By != features.Env || last.TierOrFree() != features.Free {
		t.Fatalf("streaming-logs = %+v, want free, off by env", last)
	}
}
