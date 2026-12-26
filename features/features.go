// Package features is an app's list of features, the parts it can run without and so can switch off, with the values each needs and what closes each; it knows no app, so the list, where switches are kept and how values are found are handed in.
package features

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"go.naywee.com/mankit/v5/internal/mankitset"
)

// Feature is one part of an app that can be switched off, what it covers, the values it needs, whether it starts off and its tier.
// A lockable feature (pro or enterprise) starts on whatever StartsOff says: the license keeps it off while locked, and the trial or a license opens it at once (ADR-E9).
type Feature struct {
	ID        string  `json:"id" yaml:"id"`
	Title     string  `json:"title" yaml:"title"`
	Covers    string  `json:"covers" yaml:"covers"`
	Needs     []Value `json:"needs,omitempty" yaml:"needs,omitempty"`
	StartsOff bool    `json:"startsOff,omitempty" yaml:"startsOff,omitempty"` // read only for a feature that is not Lockable
	Tier      Tier    `json:"tier,omitempty" yaml:"tier,omitempty"`
}

// Tier says whether a license can lock a feature; contracts mankit/v5 license-payload's tier says their order and what each opens (ADR-L2).
type Tier string

// The tiers; the zero value is Free, left out of an answer as contracts allows.
const (
	Free       Tier = "free"
	Pro        Tier = "pro"
	Enterprise Tier = "enterprise"
)

// tiers is every tier, lowest first: the order contracts mankit/v5 license-payload's tier names.
var tiers = []Tier{Free, Pro, Enterprise}

// orFree is t as an answer names it, the one home of "an empty tier is free".
func (t Tier) orFree() Tier {
	if t == "" {
		return Free
	}
	return t
}

// known reports whether t is one of the tiers, empty being free.
func (t Tier) known() bool { return slices.Contains(tiers, t.orFree()) }

// AtLeast reports whether t stands at or above o in the order free < pro < enterprise, empty being free; a tier not in the order is at least none.
func (t Tier) AtLeast(o Tier) bool {
	return t.known() && o.known() && slices.Index(tiers, t.orFree()) >= slices.Index(tiers, o.orFree())
}

// Lockable reports whether a license or the trial can lock the feature: its tier is pro or above (ADR-L2, L9).
func (f Feature) Lockable() bool { return f.Tier.AtLeast(Pro) }

// Enterprise reports whether the feature's tier is enterprise; whether a license can lock it is Lockable's.
func (f Feature) Enterprise() bool { return f.Tier == Enterprise }

// startsOff is whether the feature waits off for the owner's on, the one home of "a lockable feature never starts off".
func (f Feature) startsOff() bool { return f.StartsOff && !f.Lockable() }

// WaitsForOn reports whether the feature is off until the owner's on is kept, for a Store that keeps it in On rather than Off: StartsOff, never for a lockable feature.
func (f Feature) WaitsForOn() bool { return f.startsOff() }

// TierOrFree is the feature's tier as an answer names it, empty being free.
func (f Feature) TierOrFree() Tier { return f.Tier.orFree() }

// MCP is mankit's own feature in every app: `<app> mcp`, the MCP door, an enterprise feature open only while a license or the trial names it (ADR-S24, ADR-E9).
// No app names it: New, EnvOff and a license's closer add it to the app's features with WithBuiltIn.
var MCP = Feature{ID: "mcp", Title: "Assistant apps", Covers: "the mcp command: the Model Context Protocol on standard input and output, for a local assistant app", Tier: Enterprise}

// StreamingLogs is mankit's own feature in every app: GET /api/logs, the live stream of the server's own log, which serve serves (serve.App's log stream), free on every tier (its Tier left zero, features.Free) and on until switched off (ADR-E9).
// No app names it: New, EnvOff and a license's closer add it to the app's features with WithBuiltIn.
var StreamingLogs = Feature{ID: "streaming-logs", Title: "Streaming logs", Covers: "GET /api/logs, the live stream of the server's own log, and GET /api/logs/history, what it keeps"}

// WithBuiltIn is all, an app's features, and after them mankit's own every app has (MCP, StreamingLogs): the one home of which features mankit adds.
func WithBuiltIn(all []Feature) []Feature { return append(slices.Clip(all), MCP, StreamingLogs) }

// Value is one value a feature needs, such as an environment variable or a settings row, and what it is for.
type Value struct {
	Name    string `json:"name" yaml:"name"`
	Purpose string `json:"purpose" yaml:"purpose"`
}

// String is the value as people read it in a message: its name and what it is for.
func (v Value) String() string { return v.Name + " (" + v.Purpose + ")" }

// State is a feature, whether it is on, what keeps it off, and for one that is on, the values it needs and cannot find.
type State struct {
	Feature `yaml:",inline"`
	On      bool    `json:"on" yaml:"on"`
	By      string  `json:"by,omitempty" yaml:"by,omitempty"`
	Missing []Value `json:"missing,omitempty" yaml:"missing,omitempty"`
	// Variable is the variable that holds the feature off when By is Env (the closer's Variable); answered on envelope/v3 only, in every mankit set there (serve's Contract.Mankit), so a writer hands a StateList, never the bare slice.
	Variable string `json:"variable,omitempty" yaml:"variable,omitempty"`
}

// StateList is the feature states an answer gives, as a FeatureList: each with its Variable on envelope/v3, without it in the released forms (serve's inReleased).
type StateList []State

// ForMankit is l as the mankit set (serve's Contract.Mankit) answers it: without the pro features in a set before v5, whose feature list has no pro tier (serve's inMankit).
func (l StateList) ForMankit(set string) any {
	if mankitset.HasV5(set) {
		return l
	}
	return slices.DeleteFunc(slices.Clone(l), func(s State) bool { return s.Tier == Pro })
}

// Released is l without each state's Variable, as mankit/v1 defs' featureState holds it.
func (l StateList) Released() any {
	out := slices.Clone(l)
	for i := range out {
		out[i].Variable = ""
	}
	return out
}

// Broken is a feature that is on but cannot run, since values it needs are missing.
func (s State) Broken() bool { return s.On && len(s.Missing) > 0 }

// Switch is the closer the owner sets with `<app> disable feature`.
const Switch = "switch"

// Default is what keeps off a feature that starts off and that the owner has not switched on.
const Default = "default"

// License is the closer that keeps locked a lockable feature (pro or enterprise) no valid license or trial opens; it never closes a free feature (ADR-L2).
const License = "license"

// Env is the closer EnvOff makes: this machine switched the feature off with its variable, whatever the license or config says (ADR-E9).
const Env = "env"

// OffValue is the one value of a feature's off variable that switches it off; unset or any other value leaves it as the rest of the order says.
const OffValue = "true"

// ReasonNeedsValues is the reason of NeedsValues, with the type failed; a program decides by type and reason, never by the message (G-STACK-15).
const ReasonNeedsValues = "feature_needs_values"

// ReasonLocked is the reason of the refusal to switch on a feature a lock keeps closed: the license or the build's mode (Locked), with the type refused: no switch opens it, so nothing is asked and nothing kept (ADR-L2, G-STACK-19);
// and of a door that is such a feature, such as `<app> mcp`, refused as it starts or is called (ADR-S24).
const ReasonLocked = "feature_locked"

// ReasonEnvOff is the reason of the refusal to switch on a feature this machine switched off with its variable (EnvOff), with the type refused: no switch opens it, so nothing is asked and nothing kept (ADR-E9);
// and of a door that is such a feature, such as `<app> mcp`, refused as it starts or is called (ADR-S24).
const ReasonEnvOff = "feature_env_off"

// NeedsValues is a feature switched on, or on, without values it needs; Missing names every one.
type NeedsValues struct {
	ID      string
	Missing []Value
}

func (e *NeedsValues) Error() string {
	return fmt.Sprintf("the feature %s needs values that are not set: %s", e.ID, Names(e.Missing))
}

// Names is values as a message lists them.
func Names(values []Value) string {
	names := make([]string, len(values))
	for i, v := range values {
		names[i] = v.String()
	}
	return strings.Join(names, ", ")
}

// Missing is every value of needs that lookup cannot find now; a nil lookup finds none.
func Missing(needs []Value, lookup Lookup) []Value {
	var out []Value
	for _, v := range needs {
		if lookup == nil || !lookup(v.Name) {
			out = append(out, v)
		}
	}
	return out
}

// Store keeps the owner's switches; the app says where, and features/config's Store keeps them in the app's config.yaml, as every app does. Its funcs are called from every request, so they must be safe for concurrent use.
//
// A feature that starts off is on only while the owner's on is kept, so a list holding one needs On,
// and its Keep(id, false) keeps id in On as well as taking it out of Off; Keep(id, true) takes it out of On.
// An id in both Off and On is off: the owner's off wins.
type Store struct {
	// Off is the ids switched off now.
	Off func() ([]string, error)
	// Keep switches id off, or back on.
	Keep func(id string, off bool) error
	// On is the ids switched on now; needed only for a feature that starts off.
	On func() ([]string, error)
}

// Lookup says whether the value name is set now; the app says where values live. It must be safe for concurrent use.
type Lookup func(name string) bool

// Closer is one more source that can close features, such as public mode or a license; it closes and never opens.
// A closer by License is a lock; Lock makes any other one a lock too, such as the build's mode (ADR-L5): a lock stands above the rest of the order and no switch opens what it closes (G-STACK-19).
type Closer struct {
	By       string
	Closed   func() ([]string, error)
	Lock     bool
	Variable func(id string) string // for a closer by Env, the variable that holds id off, named in its State; nil for none, and read for no other closer
}

// locks reports whether c is a lock: by License, or Lock set.
func (c Closer) locks() bool { return c.Lock || c.By == License }

// rank is where c stands in the order States names, strongest first: every lock with the license.
func (c Closer) rank() int {
	if c.locks() {
		return rank(License)
	}
	return rank(c.By)
}

// EnvOff is the closer by Env of the features of all whose variable, as variable names it, is OffValue: NW_{PRODUCT}_FEATURE_{FEATURE}_OFF=true,
// built by serve's App.FeatureOffVariable. It reads every variable here, once, as the app starts, so a change needs a restart (ADR-E9);
// it switches a feature off only and never opens one a license keeps locked (G-STACK-19).
func EnvOff(all []Feature, variable func(id string) string) Closer {
	var off []string
	for _, f := range WithBuiltIn(all) {
		if os.Getenv(variable(f.ID)) == OffValue {
			off = append(off, f.ID)
		}
	}
	return Closer{By: Env, Closed: func() ([]string, error) { return off, nil }, Variable: variable}
}

// List is an app's features with what can close them: the owner's switch, the feature's default and each closer, named in the order States says.
// Attach and WithLookup come before serving; after that the list is safe for concurrent use.
type List struct {
	all     []Feature
	store   Store
	lookup  Lookup
	closers []Closer
	parts   map[string]any
}

// Part is the module attached to a feature, for the app's doors to reach while the feature is on.
type Part struct {
	ID   string
	Part any
}

// New is the list all with mankit's own features (WithBuiltIn), switched in store, closed further by closers.
func New(all []Feature, store Store, closers ...Closer) *List {
	return &List{all: WithBuiltIn(all), store: store, closers: append([]Closer{{By: Switch, Closed: store.Off}}, closers...)}
}

// WithLookup hands the list how the app finds a value, needed as soon as a feature needs one, before Attach; it returns the list.
func (l *List) WithLookup(lookup Lookup) *List {
	l.lookup = lookup
	return l
}

// wired refuses a list that cannot answer for its features: an id twice, such as an app naming one of mankit's own, a tier it does not know, one that needs values without a lookup, or starts off without a store that keeps on.
func (l *List) wired() error {
	for i, f := range l.all {
		if slices.ContainsFunc(l.all[:i], func(g Feature) bool { return g.ID == f.ID }) {
			if slices.ContainsFunc(WithBuiltIn(nil), func(b Feature) bool { return b.ID == f.ID }) {
				return fmt.Errorf("features: %s is in the list twice (mankit adds %s to every app itself)", f.ID, f.ID)
			}
			return fmt.Errorf("features: %s is in the list twice", f.ID)
		}
		if !f.Tier.known() {
			names := make([]string, len(tiers))
			for i, t := range tiers {
				names[i] = string(t)
			}
			return fmt.Errorf("features: %s has the tier %q; the tiers are %s and %s", f.ID, f.Tier, strings.Join(names[:len(names)-1], ", "), names[len(names)-1])
		}
		if len(f.Needs) > 0 && l.lookup == nil {
			return fmt.Errorf("features: %s needs values, and the list has no lookup (WithLookup)", f.ID)
		}
		if f.startsOff() && l.store.On == nil {
			return fmt.Errorf("features: %s starts off, and the store keeps no on (Store.On)", f.ID)
		}
	}
	return nil
}

// States is every feature in the list's order, off by the strongest of what closes it, else on, and broken when it misses a value.
// The order is G-STACK-19's, strongest first: a lock (License, which closes lockable features only, or a closer with Lock), this machine's variable (Env),
// the owner's switch in the config (Switch), the feature's start (Default); any other closer, such as public mode, after those. Among locks the license is named first, as LockedBy names it; other closers of one rank in the order handed in.
func (l *List) States() ([]State, error) {
	if err := l.wired(); err != nil {
		return nil, err
	}
	byID := map[string]Feature{}
	for _, f := range l.all {
		byID[f.ID] = f
	}
	by, ranks, variables := map[string]string{}, map[string]int{}, map[string]string{}
	for _, c := range l.closers {
		ids, err := c.Closed()
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if r, ok := ranks[id]; (!ok || c.rank() < r || c.rank() == r && c.By == License && by[id] != License) && closes(c, byID[id]) {
				by[id], ranks[id], variables[id] = c.By, c.rank(), ""
				if c.By == Env && c.Variable != nil {
					variables[id] = c.Variable(id)
				}
			}
		}
	}
	var on []string
	if l.store.On != nil {
		var err error
		if on, err = l.store.On(); err != nil {
			return nil, err
		}
	}
	out := make([]State, len(l.all))
	for i, f := range l.all {
		s := State{Feature: f, By: by[f.ID]}
		s.StartsOff = f.startsOff()
		if r, closed := ranks[f.ID]; (!closed || r > rank(Default)) && s.StartsOff && !slices.Contains(on, f.ID) {
			s.By = Default
		}
		s.On = s.By == ""
		if s.By == by[f.ID] {
			s.Variable = variables[f.ID]
		}
		if s.On {
			s.Missing = Missing(f.Needs, l.lookup)
		}
		out[i] = s
	}
	return out, nil
}

// rank is where by stands in the order States names, strongest first.
func rank(by string) int {
	switch by {
	case License:
		return 0
	case Env:
		return 1
	case Switch:
		return 2
	case Default:
		return 3
	}
	return 4
}

// closes reports whether the closer c may close the feature f: a closer by License closes lockable features only, any other closer closes any.
func closes(c Closer, f Feature) bool { return c.By != License || f.Lockable() }

// Locked reports whether a lock keeps the feature id closed whatever the owner switches: a closer by License closes it (id is lockable) or another lock does, whatever the order of the closers;
// a door refuses to switch on what stays locked before it asks.
func (l *List) Locked(id string) (bool, error) {
	by, err := l.LockedBy(id)
	return by != "", err
}

// LockedBy is the By of a lock that keeps the feature id closed, or empty when none does, so a refusal names it: License when the license does, whatever the order handed in,
// so the refusal keeps its `license show` hint; else the first other lock in that order.
func (l *List) LockedBy(id string) (string, error) {
	by, err := l.closing(id, func(c Closer) bool { return c.By == License })
	if by != "" || err != nil {
		return by, err
	}
	return l.closing(id, Closer.locks)
}

// OffByEnv reports whether this machine switched the feature id off with its variable (EnvOff), whatever the owner switches;
// a door refuses to switch on what the variable keeps off before it asks, as for Locked.
func (l *List) OffByEnv(id string) (bool, error) {
	by, err := l.closing(id, func(c Closer) bool { return c.By == Env })
	return by != "", err
}

// closing is the By of the first closer which, as which says, closes the feature id and may close it, or empty when none does.
func (l *List) closing(id string, which func(Closer) bool) (string, error) {
	f, err := l.feature(id)
	if err != nil {
		return "", err
	}
	if err := l.wired(); err != nil {
		return "", err
	}
	for _, c := range l.closers {
		if !closes(c, f) || !which(c) {
			continue
		}
		ids, err := c.Closed()
		if err != nil {
			return "", err
		}
		if slices.Contains(ids, id) {
			return c.By, nil
		}
	}
	return "", nil
}

// Broken is every feature that is on but misses values it needs, with the missing values, for the app to log at start.
func (l *List) Broken() ([]State, error) {
	states, err := l.States()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(states, func(s State) bool { return !s.Broken() }), nil
}

// Set switches the feature id off, or back on; switching on without every needed value is refused as NeedsValues and nothing is kept,
// and another closer still closes it, since a switch never opens what another closed.
func (l *List) Set(id string, on bool) error {
	f, err := l.feature(id)
	if err != nil {
		return err
	}
	if err := l.wired(); err != nil {
		return err
	}
	if missing := Missing(f.Needs, l.lookup); on && len(missing) > 0 {
		return &NeedsValues{ID: id, Missing: missing}
	}
	if err := l.store.Keep(id, !on); err != nil {
		return err
	}
	if m, ok := l.parts[id].(SwitchedOff); ok && !on {
		m.SwitchedOff()
	}
	return nil
}

// SwitchedOff is a module told at once when the owner switches its feature off, so it can let go of what it holds;
// a closer such as a license is not a switch, so the module still asks On before each use.
type SwitchedOff interface {
	SwitchedOff()
}

// Known refuses an id the list does not hold, naming the ones it does.
func (l *List) Known(id string) error {
	_, err := l.feature(id)
	return err
}

// feature is the feature id, or the refusal Known gives.
func (l *List) feature(id string) (Feature, error) {
	if i := slices.IndexFunc(l.all, func(f Feature) bool { return f.ID == id }); i >= 0 {
		return l.all[i], nil
	}
	return Feature{}, fmt.Errorf("unknown feature %q; the features are %s", id, strings.Join(l.IDs(), ", "))
}

// IDs is the id of every feature in the list, in its order, such as for a door with one route per feature.
func (l *List) IDs() []string {
	ids := make([]string, len(l.all))
	for i, f := range l.all {
		ids[i] = f.ID
	}
	return ids
}

// Features is a copy of every feature in the list, in its order, as wired: it reads no store and no closer, for a check of the wiring such as each feature's Tier.
func (l *List) Features() []Feature {
	return slices.Clone(l.all)
}

// On reports whether the feature id is on now, for a part of the app that asks before each use; on but broken, it is not, and the error is NeedsValues.
func (l *List) On(id string) (bool, error) {
	if err := l.Known(id); err != nil {
		return false, err
	}
	states, err := l.States()
	if err != nil {
		return false, err
	}
	s := states[slices.IndexFunc(states, func(s State) bool { return s.ID == id })]
	if s.Broken() {
		return false, &NeedsValues{ID: id, Missing: s.Missing}
	}
	return s.On, nil
}

// Attach hands the list the module that serves feature id, so the rest of the app reaches it only through the list; one per feature.
// It refuses a list that cannot answer for its features, so a wrong wiring shows at start.
func (l *List) Attach(id string, part any) error {
	if err := l.Known(id); err != nil {
		return err
	}
	if err := l.wired(); err != nil {
		return err
	}
	if _, taken := l.parts[id]; taken {
		return fmt.Errorf("feature %q already has its module", id)
	}
	if l.parts == nil {
		l.parts = map[string]any{}
	}
	l.parts[id] = part
	return nil
}

// Parts is every attached module in the list's order, on, off or broken: the door that uses one asks On before each use.
func (l *List) Parts() []Part {
	var out []Part
	for _, f := range l.all {
		if p, ok := l.parts[f.ID]; ok {
			out = append(out, Part{ID: f.ID, Part: p})
		}
	}
	return out
}
