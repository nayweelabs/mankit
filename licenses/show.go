package licenses

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/mankitset"
	"go.naywee.com/mankit/v5/problem"
)

// ShowKind is the kind of the `<app> license show` answer; contracts mankit/v3 license-show says what each field of Show means, and mankit/v5 license-list what its license's products are.
const ShowKind = "LicenseShow"

// ListKind is the kind of the `<app> license list` answer; contracts mankit/v3 license-list says what each field of List means, and mankit/v5 license-list what each license's products are.
const ListKind = "LicenseList"

// LicenseKind is the kind of the `<app> license show <id>` answer, one row of List.Licenses; contracts mankit/v3 license says what it holds, and mankit/v5 license-list what its products are.
const LicenseKind = "License"

// The words of Show.State.
const (
	StateFree     = "free"
	StateTrial    = "trial"
	StateLicensed = "licensed"
)

// Show is the `<app> license show` answer, the same for the CLI, its JSON and the License group of the app's Settings page (ADR-L8).
type Show struct {
	State    string       `json:"state" yaml:"state"`
	EndedOn  string       `json:"endedOn,omitempty" yaml:"endedOn,omitempty"`
	Sentence string       `json:"sentence,omitempty" yaml:"sentence,omitempty"`
	Warn     bool         `json:"warn" yaml:"warn"`
	Build    Build        `json:"build" yaml:"build"`
	License  *ShownFile   `json:"license,omitempty" yaml:"license,omitempty"` // the active license, List's row of it; nil when none is active
	Trial    *ShownTrial  `json:"trial,omitempty" yaml:"trial,omitempty"`
	Counts   Counts       `json:"counts" yaml:"counts"`
	Features []FeatureRow `json:"features" yaml:"features"`
}

// List is the `<app> license list` answer: every license the app took, the active one marked, and every file it refused, the one home of a license's fields (ADR-L8).
type List struct {
	Licenses []ShownFile  `json:"licenses" yaml:"licenses"`
	Refused  []RefusedRow `json:"refused" yaml:"refused"`
}

// Build is whether the app's build is a release.
type Build struct {
	Release bool `json:"release" yaml:"release"`
}

// ShownFile is one license taken.
type ShownFile struct {
	ID       string              `json:"id" yaml:"id"`
	Place    Place               `json:"place" yaml:"place"`
	For      string              `json:"for" yaml:"for"`
	Products *map[string]Product `json:"products,omitempty" yaml:"products,omitempty"` // answered only in the mankit set that has it, as ForMankit says
	Lines    *map[string][]int   `json:"lines,omitempty" yaml:"lines,omitempty"`       // a pointer, so a row stays comparable
	Issued   string              `json:"issued" yaml:"issued"`
	Until    string              `json:"until,omitempty" yaml:"until,omitempty"`
	DaysLeft int                 `json:"daysLeft" yaml:"daysLeft"` // written only when Until has a day
	Ended    bool                `json:"ended" yaml:"ended"`
	KeyID    string              `json:"keyId" yaml:"keyId"`
	Window   *Window             `json:"window,omitempty" yaml:"window,omitempty"`
	Active   bool                `json:"active" yaml:"active"`
}

// ForMankit is r as the mankit set (serve's Contract.Mankit) answers it: what it opens per product in mankit/v5 only, as the sets before it have no products (serve's inMankit).
func (r ShownFile) ForMankit(set string) any { return r.inSet(set) }

// inSet is r without its products unless set is mankit/v5, the one home of which set has them.
func (r ShownFile) inSet(set string) ShownFile {
	if !mankitset.HasV5(set) {
		r.Products = nil
	}
	return r
}

// ForMankit is l as the mankit set answers it, each row as ShownFile.ForMankit says.
func (l List) ForMankit(set string) any {
	l.Licenses = slices.Clone(l.Licenses)
	for i := range l.Licenses {
		l.Licenses[i] = l.Licenses[i].inSet(set)
	}
	return l
}

// Ends is the last day DaysLeft counts to, the license's until; empty when there is none.
func (r ShownFile) Ends() string { return r.Until }

// MarshalJSON writes daysLeft only when the row has a last day, as contracts mankit/v3 license-show takes it.
func (r ShownFile) MarshalJSON() ([]byte, error) {
	type row ShownFile
	out := struct {
		row
		DaysLeft *int `json:"daysLeft,omitempty"`
	}{row: row(r)}
	if r.Ends() != "" {
		out.DaysLeft = &r.DaysLeft
	}
	return json.Marshal(out)
}

// MarshalYAML writes the row as MarshalJSON does, so -o yaml and any YAML encoder leave daysLeft out alike.
func (r ShownFile) MarshalYAML() (any, error) {
	raw, err := r.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = json.Unmarshal(raw, &out)
	return out, err
}

// ShownTrial is the app's trial, a rule and not a license (ADR-L9).
type ShownTrial struct {
	Until    string  `json:"until" yaml:"until"`
	DaysLeft int     `json:"daysLeft" yaml:"daysLeft"`
	Ended    bool    `json:"ended" yaml:"ended"`
	Window   *Window `json:"window,omitempty" yaml:"window,omitempty"`
}

// Window is the countdown the License group's bar shows; its days left are the DaysLeft beside it.
type Window struct {
	Of int `json:"of" yaml:"of"`
}

// RefusedRow is one license file refused.
type RefusedRow struct {
	ID     string `json:"id,omitempty" yaml:"id,omitempty"` // the id show <id> and license remove take for it, from its file's name
	File   string `json:"file" yaml:"file"`
	Type   string `json:"type" yaml:"type"`
	Reason string `json:"reason" yaml:"reason"`
}

// Counts is how many features there are of each tier, on and locked; Pro is answered only in the mankit set that has it, as Show.ForMankit says.
type Counts struct {
	Free       int `json:"free" yaml:"free"`
	Pro        int `json:"pro" yaml:"pro"`
	Enterprise int `json:"enterprise" yaml:"enterprise"`
	On         int `json:"on" yaml:"on"`
	Locked     int `json:"locked" yaml:"locked"`
	noPro      bool
}

// MarshalJSON writes pro unless the answer's mankit set has none (Show.Released, Show.ForMankit).
func (c Counts) MarshalJSON() ([]byte, error) {
	type counts Counts
	out := struct {
		counts
		Pro *int `json:"pro,omitempty"`
	}{counts: counts(c)}
	if !c.noPro {
		out.Pro = &c.Pro
	}
	return json.Marshal(out)
}

// MarshalYAML writes the counts as MarshalJSON does, so -o yaml and any YAML encoder leave pro out alike.
func (c Counts) MarshalYAML() (any, error) {
	raw, err := c.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = json.Unmarshal(raw, &out)
	return out, err
}

// FeatureRow is one feature in its feature state, its tier always written, and where it is unlocked from.
type FeatureRow struct {
	features.State `yaml:",inline"`
	From           From   `json:"from" yaml:"from"`
	Until          string `json:"until,omitempty" yaml:"until,omitempty"`
}

// Released is s without each feature's Variable and the count of pro features, as mankit/v3 license-show holds it (serve's inReleased).
func (s Show) Released() any {
	s.Features = slices.Clone(s.Features)
	for i := range s.Features {
		s.Features[i].Variable = ""
	}
	s.Counts.noPro = true
	return s
}

// ForMankit is s as the mankit set (serve's Contract.Mankit) answers it: the pro features, their count and the active license's products in mankit/v5 only, as the sets before it have none;
// a pro feature left out is taken out of the on and locked counts too, so the counts add up to the rows (serve's inMankit).
func (s Show) ForMankit(set string) any {
	s.Counts.noPro = s.Counts.noPro || !mankitset.HasV5(set)
	if !mankitset.HasV5(set) {
		kept := make([]FeatureRow, 0, len(s.Features))
		for _, row := range s.Features {
			if row.Tier != features.Pro {
				kept = append(kept, row)
				continue
			}
			if row.On {
				s.Counts.On--
			}
			if row.By == features.License {
				s.Counts.Locked--
			}
		}
		s.Features = kept
	}
	if s.License != nil {
		r := s.License.inSet(set)
		s.License = &r
	}
	return s
}

// Show is the answer for the features list holds, which the Checker's Closer closes: its active license as List's row, its trial as read now, the state and warn as verdict works them out once, and each feature's state and where it is unlocked from.
func (c *Checker) Show(list *features.List) (Show, error) {
	states, err := list.States()
	if err != nil {
		return Show{}, err
	}
	f, err := c.Read()
	if err != nil {
		return Show{}, err
	}
	v, rows := f.verdict(), f.list()
	out := Show{State: v.state, Warn: v.warn, Build: Build{Release: c.Release()}, Features: []FeatureRow{}}
	if !v.endedOn.IsZero() {
		out.EndedOn = v.endedOn.Format(day)
	}
	for _, row := range rows.Licenses {
		if row.Active {
			out.License = &row
			break
		}
	}
	if t := f.Trial; t != nil {
		out.Trial = &ShownTrial{Until: t.LastDay.Format(day), DaysLeft: t.DaysLeft, Ended: t.Ended}
		if !t.Ended {
			out.Trial.Window = &Window{Of: trialDays}
		}
	}
	for _, s := range states {
		switch s.Tier = s.TierOrFree(); s.Tier {
		case features.Enterprise:
			out.Counts.Enterprise++
		case features.Pro:
			out.Counts.Pro++
		default:
			out.Counts.Free++
		}
		if s.On {
			out.Counts.On++
		}
		if s.By == features.License {
			out.Counts.Locked++
		}
		from, until := f.From(s.Feature)
		row := FeatureRow{State: s, From: from}
		if !until.IsZero() {
			row.Until = until.Format(day)
		}
		out.Features = append(out.Features, row)
	}
	out.Sentence = f.says(v, c.c.Title, c.name())
	return out, nil
}

// List is the `<app> license list` answer: every license the app took and every file it refused, as read now.
func (c *Checker) List() (List, error) {
	f, err := c.Read()
	if err != nil {
		return List{}, err
	}
	return f.list(), nil
}

// License is the `<app> license show <id>` answer, List's row of the license id, or the Problem why there is none: refused when the file of that id is refused, not_found when there is no such license.
func (c *Checker) License(id string) (ShownFile, error) {
	f, err := c.Read()
	if err != nil {
		return ShownFile{}, err
	}
	for _, row := range f.list().Licenses {
		if row.ID == id {
			return row, nil
		}
	}
	return ShownFile{}, f.missing(id)
}

// list is the rows of f's licenses and refused files, built here alone, so license list, show and show <id> give a license alike (ADR-L8): a refused file's id is the one refusal gives it.
func (f Found) list() List {
	out := List{Licenses: []ShownFile{}, Refused: []RefusedRow{}}
	for _, t := range f.Taken {
		row := ShownFile{ID: t.ID, Place: t.Place, For: t.For, Issued: t.Issued.Format(day), DaysLeft: t.DaysLeft, Ended: t.Ended, KeyID: t.KeyID, Active: t.Active}
		if opened := t.opened(); len(opened) > 0 {
			row.Products = &opened
		}
		if len(t.Lines) > 0 {
			row.Lines = &t.Lines
		}
		if !t.Until.IsZero() {
			row.Until = t.Until.Format(day)
		}
		if t.Running() && !t.LastDay.IsZero() && t.DaysLeft <= LicenseExpiring.Paid {
			row.Window = &Window{Of: LicenseExpiring.Paid}
		}
		out.Licenses = append(out.Licenses, row)
	}
	for _, r := range f.Refused {
		out.Refused = append(out.Refused, RefusedRow{ID: r.ID, File: r.File, Type: problem.TypeRefused, Reason: r.Reason})
	}
	return out
}

// name is the app as the sentence names it: its title and, when it has one, its line, like Designer 1 (V-10).
func (c *Checker) name() string {
	if c.c.Line > 0 {
		return c.c.Title + " " + strconv.Itoa(c.c.Line)
	}
	return c.c.Title
}

// verdict is the app's license state, worked out once for every surface (ADR-L3): the state, whether it warns and the day the active license ended.
type verdict struct {
	state   string
	warn    bool
	endedOn time.Time
}

// verdict is the license state of f; contracts mankit/v3 license-show says what each state and warn mean (CT-RULE-5). Only the active license counts, as the app never takes another by itself (ADR-L8).
func (f Found) verdict() verdict {
	a, t := f.Active(), f.Trial
	switch {
	case a != nil && a.Running():
		return verdict{state: StateLicensed, warn: !a.LastDay.IsZero() && a.DaysLeft <= LicenseExpiring.Paid}
	case t != nil && !t.Ended:
		return verdict{state: StateTrial, warn: t.DaysLeft <= LicenseExpiring.Trial}
	}
	v := verdict{state: StateFree, warn: t != nil && t.Ended}
	if a != nil && a.Ended {
		v.warn, v.endedOn = true, a.Until
	}
	return v
}

// says is the sentence for the verdict v of f, naming the app as name and its lines by title: licensed names whom for; otherwise why the active license does not run when it has ended, has not started or is for another line, or why none is active when the chosen one is refused or gone or the choice cannot be read, then the trial while it runs, or that it ended.
func (f Found) says(v verdict, title, name string) string {
	a, t := f.Active(), f.Trial
	if v.state == StateLicensed {
		return fmt.Sprintf("Licensed to %s · %s", a.For, name)
	}
	var parts []string
	switch {
	case a != nil && a.Ended:
		parts = append(parts, fmt.Sprintf("The license for %s ended on %s", a.For, a.Until.Format(day)))
	case a != nil && a.Early:
		parts = append(parts, fmt.Sprintf("The license %s starts on %s", a.ID, a.Issued.Format(day)))
	case a != nil && a.Elsewhere && len(a.Lines[f.product]) == 0:
		parts = append(parts, fmt.Sprintf("The license %s names no line of %s", a.ID, title))
	case a != nil && a.Elsewhere:
		lines := make([]string, len(a.Lines[f.product]))
		for i, n := range a.Lines[f.product] {
			lines[i] = strconv.Itoa(n)
		}
		parts = append(parts, fmt.Sprintf("The license %s is for %s %s, not this build", a.ID, title, strings.Join(lines, ", ")))
	case f.unread != "":
		parts = append(parts, "The choice of license cannot be read ("+f.unread+"), so no license is active")
	case a == nil && f.Chosen != "":
		why := "is not among this app's licenses"
		for _, r := range f.Refused {
			if r.ID == f.Chosen {
				why = "was refused: " + r.Detail
				break
			}
		}
		parts = append(parts, fmt.Sprintf("The chosen license %s %s", f.Chosen, why))
	}
	switch {
	case t != nil && !t.Ended:
		days := "days"
		if t.DaysLeft == 1 {
			days = "day"
		}
		parts = append(parts, fmt.Sprintf("Trial: %d %s left, until %s", t.DaysLeft, days, t.LastDay.Format(day)))
	case t != nil && len(parts) == 0:
		parts = append(parts, "The trial ended on "+t.LastDay.Format(day))
	}
	return strings.Join(parts, " · ")
}
