package licenses_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/licenses"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

var all = []features.Feature{
	{ID: "edit", Title: "Change a design", Covers: "apply and edit"},
	{ID: "publishing-events", Title: "Live events", Covers: "the /api/events stream", Tier: features.Enterprise},
	{ID: "sync", Title: "Sync designs", Covers: "designs on several machines", Tier: features.Enterprise},
}

// org is the folder of the org's own files in a test (home.OrgDir), set through XDG_CONFIG_HOME as on a machine: <Org>-dev, as a test binary is a dev build.
func org(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	return filepath.Join(base, "naywee-dev")
}

// orgFile is the license file of the id in the org's licenses folder.
func orgFile(t *testing.T, id string) string {
	t.Helper()
	dir, err := home.OrgDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "licenses", id+".license")
}

// appFile is the license file of the id in app's own licenses folder.
func appFile(t *testing.T, app, id string) string {
	t.Helper()
	return appPath(t, app, filepath.Join("licenses", id+".license"))
}

// appPath is name in app's config folder (home.File).
func appPath(t *testing.T, app, name string) string {
	t.Helper()
	path, err := home.File(app, name)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// oldOrgFile and oldAppFile are the old single files of mankit v4, which Read moves into the licenses folder.
func oldOrgFile(t *testing.T) string {
	t.Helper()
	dir, err := home.OrgDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "license")
}

func oldAppFile(t *testing.T) string { t.Helper(); return appPath(t, "designer", "license") }

// checker is designer's Checker in Designer 1 on the day.
func checker(t *testing.T, trust licenses.Trust, today string) *licenses.Checker {
	t.Helper()
	return checkerOf(t, "designer", trust, today, 1)
}

func checkerOf(t *testing.T, app string, trust licenses.Trust, today string, line int) *licenses.Checker {
	t.Helper()
	c, err := licenses.New(licenses.Config{ID: app, Line: line, Trust: trust, Now: func() time.Time { return day(today).Add(15 * time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func put(t *testing.T, path string, raw []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func list(c *licenses.Checker) *features.List {
	return features.New(all, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, c.Closer(all))
}

func on(t *testing.T, l *features.List) []string {
	t.Helper()
	states, err := l.States()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range states {
		if s.On {
			ids = append(ids, s.ID)
		} else if s.By != features.License {
			t.Fatalf("%s off by %q", s.ID, s.By)
		}
	}
	return ids
}

// read is what designer's Checker reads on the day.
func found(t *testing.T, trust licenses.Trust, today string) licenses.Found {
	t.Helper()
	f, err := checker(t, trust, today).Read()
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// active is the id of the active license, empty with none.
func active(f licenses.Found) string {
	if a := f.Active(); a != nil {
		return a.ID
	}
	return ""
}

// named is license with its id, issued day and features.
func named(id, issued string, ids ...string) licenses.License {
	l := license
	l.ID, l.Issued, l.Products = id, day(issued), map[string][]string{"designer": ids}
	return l
}

// noteOn is a trial note of app started on the day, as the app writes it.
func noteOn(app, on string) []byte {
	return []byte(`{"apiVersion":"naywee/mankit/trial/v2","kind":"TrialStarted","metadata":{"id":"` + app + `"},"spec":{"day":"` + on + `","binary":"/home/ada/.local/bin/designer","fileTime":"` + on + `T09:14:05Z"}}`)
}

func TestWithNoLicenseOnlyFreeFeaturesRun(t *testing.T) {
	org(t)
	_, release, _ := signer(t)
	if got := on(t, list(checker(t, release, "2026-11-19"))); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
		t.Fatalf("on = %v", got)
	}
}

// An org license that names the app opens what it names until its last day (ADR-L3).
func TestALicenseOpensWhatItNamesUntilItsLastDay(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, orgFile(t, "acme-2026"), sign(t, k, license))
	if got := on(t, list(checker(t, release, "2026-11-19"))); !slices.Equal(got, []string{"edit", "publishing-events", features.StreamingLogs.ID}) {
		t.Fatalf("on = %v", got)
	}
	if got := on(t, list(checker(t, release, "2027-11-07"))); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
		t.Fatalf("on after its last day = %v", got)
	}
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 1 || f.Taken[0].Place != licenses.PlaceOrg || !f.Taken[0].Active {
		t.Fatalf("found = %+v", f)
	}
}

// mcp is mankit's own enterprise feature in every app, named by no app (ADR-S24): closed with no license, open while the trial runs, and after it open only by a license that names it.
func TestMCPOpensByTheTrialOrALicenseNamingIt(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	open := func(today string) bool {
		return slices.Contains(on(t, list(checker(t, release, today))), features.MCP.ID)
	}
	if open("2026-11-19") {
		t.Fatal("mcp open with no license and no trial")
	}
	put(t, appPath(t, "designer", "trial"), noteOn("designer", "2026-11-15"))
	if !open("2026-11-19") {
		t.Fatal("mcp closed while the trial runs")
	}
	put(t, appFile(t, "designer", "no-mcp"), sign(t, k, named("no-mcp", "2026-11-01", "publishing-events")))
	if open("2026-12-01") {
		t.Fatal("mcp open after the trial by a license that does not name it")
	}
	put(t, appFile(t, "designer", "with-mcp"), sign(t, k, named("with-mcp", "2026-11-02", "publishing-events", "mcp")))
	if !open("2026-12-01") {
		t.Fatal("mcp closed by a license that names it")
	}
}

// A pro feature is locked with no license and opened by the trial, as an enterprise one is (ADR-L2, L9).
func TestAProFeatureIsLockedWithoutALicenseAndOpenedByTheTrial(t *testing.T) {
	org(t)
	_, release, _ := signer(t)
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	open := func(today string) []string {
		c := checkerOf(t, "acme-app", release, today, 1)
		return on(t, features.New(tiered, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, c.Closer(tiered)))
	}
	if got := open("2026-11-19"); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
		t.Fatalf("on with no license and no trial = %v", got)
	}
	put(t, appPath(t, "acme-app", "trial"), noteOn("acme-app", "2026-11-15"))
	if got := open("2026-11-19"); !slices.Equal(got, []string{"edit", "export", "sync", features.MCP.ID, features.StreamingLogs.ID}) {
		t.Fatalf("on while the trial runs = %v", got)
	}
	f, err := checkerOf(t, "acme-app", release, "2026-11-19", 1).Read()
	if err != nil {
		t.Fatal(err)
	}
	if from, _ := f.From(tiered[1]); from != licenses.FromTrial || !f.Has(tiered[1]) {
		t.Fatalf("export from %q", from)
	}
}

// A license naming only a tier is the app's own and opens the features of that tier and below, as the app's list gives their tiers (ADR-L2, L8).
func TestALicenseNamingATierOpensItsFeatures(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	tiers := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	put(t, appFile(t, "acme-app", "acme-tier"), sign(t, k, tiered(features.Pro)))
	c := checkerOf(t, "acme-app", release, "2026-12-02", 1)
	if got := on(t, features.New(tiers, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, c.Closer(tiers))); !slices.Equal(got, []string{"edit", "export", features.StreamingLogs.ID}) {
		t.Fatalf("on with tier pro = %v", got)
	}
	f, err := c.Read()
	if err != nil {
		t.Fatal(err)
	}
	if from, _ := f.From(tiers[1]); from != licenses.FromLicense || len(f.Refused) != 0 {
		t.Fatalf("export from %q, refused %+v", from, f.Refused)
	}
}

// A license that names lines opens only in a build of one of them (ADR-L10), and stays the active one in another.
func TestALicenseThatNamesLinesOpensThoseLinesOnly(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, appFile(t, "designer", "acme-perpetual"), sign(t, k, perpetual))
	if got := on(t, list(checkerOf(t, "designer", release, "2030-01-01", 1))); !slices.Equal(got, []string{"edit", "publishing-events", "sync", features.StreamingLogs.ID}) {
		t.Fatalf("on in Designer 1 = %v", got)
	}
	c := checkerOf(t, "designer", release, "2030-01-01", 2)
	if got := on(t, list(c)); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
		t.Fatalf("on in Designer 2 = %v", got)
	}
	if f, _ := c.Read(); active(f) != "acme-perpetual" || f.Taken[0].Running() {
		t.Fatalf("found in Designer 2 = %+v", f)
	}
}

// An org license that does not name the app is not one of its licenses; an app's own that does not name it is refused (ADR-L8).
func TestALicenseOfAnotherAppIsNoneOfThisApps(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	other := license
	other.ID, other.Products = "acme-kanban", map[string][]string{"kanban": {"sync"}}
	put(t, orgFile(t, "acme-kanban"), sign(t, k, other))
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 0 || len(f.Refused) != 0 {
		t.Fatalf("found = %+v", f)
	}
	put(t, appFile(t, "designer", "acme-kanban"), sign(t, k, other))
	f = found(t, release, "2026-11-19")
	if len(f.Taken) != 0 || len(f.Refused) != 1 || f.Refused[0].Reason != licenses.ReasonWrongPlace || f.Refused[0].ID != "acme-kanban" {
		t.Fatalf("found = %+v", f)
	}
}

// A file it cannot take is refused with its file and the id it names, never taken for no license, and is never the active one.
func TestAFileItCannotTakeIsRefusedWithItsFile(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	bad := edit(t, sign(t, k, license), func(f map[string]any) { f["spec"].(map[string]any)["signature"] = "AAAA" })
	put(t, orgFile(t, "acme-2026"), bad)
	put(t, appFile(t, "designer", "garbage"), []byte("not json"))
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 0 || len(f.Refused) != 2 || active(f) != "" {
		t.Fatalf("found = %+v", f)
	}
	want := map[string]licenses.Refused{
		"garbage":   {File: appFile(t, "designer", "garbage"), ID: "garbage", Reason: licenses.ReasonUnreadable},
		"acme-2026": {File: orgFile(t, "acme-2026"), ID: "acme-2026", Reason: licenses.ReasonUnreadable},
	}
	for _, r := range f.Refused {
		w := want[r.ID]
		if r.File != w.File || r.Detail == "" {
			t.Fatalf("refused = %+v, want %+v", r, w)
		}
	}
}

// With no choice made, the newest license by issued that names the app is active, wherever it sits (ADR-L8).
func TestWithNoChoiceTheNewestIsActive(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, orgFile(t, "newest"), sign(t, k, named("newest", "2026-11-10", "publishing-events")))
	put(t, appFile(t, "designer", "older"), sign(t, k, named("older", "2026-11-01", "sync")))
	f := found(t, release, "2026-11-19")
	if active(f) != "newest" || f.Chosen != "" || len(f.Taken) != 2 || f.Taken[0].ID != "older" || f.Taken[0].Place != licenses.PlaceApp {
		t.Fatalf("found = %+v", f)
	}
	if got := on(t, list(checker(t, release, "2026-11-19"))); !slices.Equal(got, []string{"edit", "publishing-events", features.StreamingLogs.ID}) {
		t.Fatalf("on = %v, want only what the active license opens", got)
	}
}

// The chosen license stays active once it has ended or when its file is refused or gone: the app runs on its trial or free and never switches by itself (ADR-L8).
func TestTheChosenLicenseNeverSwitchesByItself(t *testing.T) {
	for name, c := range map[string]struct {
		put  func(t *testing.T, k keys)
		want string
	}{
		"ended": {func(t *testing.T, k keys) {
			l := named("chosen", "2026-01-01", "publishing-events")
			l.Until = day("2026-11-01")
			put(t, appFile(t, "designer", "chosen"), sign(t, k, l))
		}, "chosen"},
		"refused": {func(t *testing.T, k keys) {
			put(t, appFile(t, "designer", "chosen"), edit(t, sign(t, k, named("chosen", "2026-01-01", "publishing-events")), func(f map[string]any) {
				f["spec"].(map[string]any)["signature"] = "AAAA"
			}))
		}, ""},
		"gone": {func(*testing.T, keys) {}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			org(t)
			k, release, _ := signer(t)
			put(t, orgFile(t, "other"), sign(t, k, named("other", "2026-11-10", "publishing-events", "sync")))
			c.put(t, k)
			put(t, appPath(t, "designer", "license-active"), []byte("chosen\n"))
			put(t, appPath(t, "designer", "trial"), noteOn("designer", "2026-11-15"))
			f := found(t, release, "2026-11-19")
			if f.Chosen != "chosen" || active(f) != c.want {
				t.Fatalf("found = %+v", f)
			}
			if got := on(t, list(checker(t, release, "2026-11-19"))); !slices.Equal(got, []string{"edit", "publishing-events", "sync", "mcp", features.StreamingLogs.ID}) {
				t.Fatalf("on = %v, want the trial's", got)
			}
			for _, ft := range all[1:] {
				if from, until := f.From(ft); from != licenses.FromTrial || !until.Equal(day("2026-11-28")) {
					t.Fatalf("%s from %s until %s", ft.ID, from, until)
				}
			}
		})
	}
}

// The old single files of mankit v4 move into their place's licenses folder once, by themselves, through the store, and the move is said; then they are read as licenses there.
func TestTheOldSingleFilesMoveIntoTheLicensesFolderOnce(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, oldOrgFile(t), sign(t, k, license))
	put(t, oldAppFile(t), sign(t, k, named("acme-designer", "2026-11-01", "sync")))
	var said bytes.Buffer
	c, err := licenses.New(licenses.Config{ID: "designer", Line: 1, Trust: release, Said: &said, Now: func() time.Time { return day("2026-11-19").Add(15 * time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.Read()
	if err != nil || len(f.Taken) != 2 || len(f.Refused) != 0 || f.Taken[0].File != appFile(t, "designer", "acme-designer") || f.Taken[1].File != orgFile(t, "acme-2026") {
		t.Fatalf("found = %+v, %v", f, err)
	}
	for _, old := range []string{oldOrgFile(t), oldAppFile(t)} {
		if _, err := os.Stat(old); !os.IsNotExist(err) {
			t.Fatalf("%s is still there", old)
		}
		if !strings.Contains(said.String(), "moved the old license file "+old+" to ") {
			t.Fatalf("the move of %s is not said: %q", old, said.String())
		}
	}
	said.Reset()
	if _, err := c.Read(); err != nil || said.Len() != 0 {
		t.Fatalf("a second read: %v, said %q", err, said.String())
	}
}

// An old single file that cannot move stays where it is and is refused: one with no id, its detail naming license add, and one whose id another license holds, its detail saying to compare the two.
func TestAnOldSingleFileThatCannotMoveIsRefused(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, oldOrgFile(t), []byte("not a license"))
	put(t, appFile(t, "designer", "acme-2026"), sign(t, k, license))
	put(t, oldAppFile(t), sign(t, k, named("acme-2026", "2026-11-01", "sync")))
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 1 || len(f.Refused) != 2 {
		t.Fatalf("found = %+v", f)
	}
	for i, want := range []string{"licenses/acme-2026.license already holds another license; compare the two and remove one", "license add " + oldOrgFile(t)} {
		old := []string{oldAppFile(t), oldOrgFile(t)}[i]
		if r := f.Refused[i]; r.File != old || r.Reason != licenses.ReasonUnreadable || !strings.Contains(r.Detail, want) {
			t.Fatalf("refused = %+v, want a detail with %q", r, want)
		}
		if _, err := os.Stat(old); err != nil {
			t.Fatalf("%s moved: %v", old, err)
		}
	}
}

// An old single file whose license is already in the folder, byte for byte, is only taken away, and the move is said.
func TestAnOldSingleFileAlreadyInTheFolderIsTakenAway(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	raw := sign(t, k, license)
	put(t, appFile(t, "designer", "acme-2026"), raw)
	put(t, oldAppFile(t), raw)
	var said bytes.Buffer
	c, err := licenses.New(licenses.Config{ID: "designer", Line: 1, Trust: release, Said: &said, Now: func() time.Time { return day("2026-11-19").Add(15 * time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.Read()
	if err != nil || len(f.Taken) != 1 || f.Taken[0].ID != "acme-2026" {
		t.Fatalf("found = %+v, %v", f, err)
	}
	if _, err := os.Stat(oldAppFile(t)); !os.IsNotExist(err) || !strings.Contains(said.String(), "moved the old license file "+oldAppFile(t)+" to "+appFile(t, "designer", "acme-2026")) {
		t.Fatalf("the old file stays or is not said: %v, %q", err, said.String())
	}
}

// license add keeps the license in the org's licenses folder with --org, else in the app's own, and makes it the active one of this app only (ADR-L8).
func TestAddKeepsTheLicenseInItsPlaceAndChoosesItHere(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	ctx := context.Background()
	both := named("both", "2026-11-01", "publishing-events")
	both.Products["kanban"] = []string{"sync"}
	put(t, appPath(t, "kanban", "license-active"), []byte("kanban-own\n"))
	for _, c := range []struct {
		l    licenses.License
		org  bool
		file string
	}{
		{both, true, orgFile(t, "both")},
		{named("own", "2026-10-01", "sync"), false, appFile(t, "designer", "own")},
	} {
		raw := sign(t, k, c.l)
		got, err := checker(t, release, "2026-11-19").Add(ctx, raw, c.org)
		if err != nil {
			t.Fatal(err)
		}
		if kept, err := os.ReadFile(c.file); err != nil || !bytes.Equal(kept, raw) || got.File != c.file || !got.Active {
			t.Fatalf("%s: kept %q, %v; taken = %+v", c.l.ID, kept, err, got)
		}
		if f := found(t, release, "2026-11-19"); active(f) != c.l.ID || f.Chosen != c.l.ID {
			t.Fatalf("%s: found = %+v", c.l.ID, f)
		}
	}
	if raw, _ := os.ReadFile(appPath(t, "kanban", "license-active")); string(raw) != "kanban-own\n" {
		t.Fatalf("another app's choice changed: %q", raw)
	}
	if f, _ := checkerOf(t, "kanban", release, "2026-11-19", 1).Read(); len(f.Taken) != 1 || f.Taken[0].ID != "both" || active(f) != "" {
		t.Fatalf("kanban found = %+v", f)
	}
}

// Add keeps nothing it cannot take: an old file, a license that does not name the app, an id that cannot name a file, or garbage.
func TestAddWritesNothingItCannotTake(t *testing.T) {
	dir := org(t)
	k, release, _ := signer(t)
	other := named("acme-kanban", "2026-11-01")
	other.Products = map[string][]string{"kanban": {"sync"}}
	slash := named("acme/2026", "2026-11-01", "publishing-events")
	for raw, want := range map[string]string{
		string(signAs(t, k, oldAPIVersion, oldOrg)):             licenses.ReasonUnreadable,
		string(sign(t, k, other)):                               licenses.ReasonWrongPlace,
		string(sign(t, k, slash)):                               licenses.ReasonUnreadable,
		"garbage":                                               licenses.ReasonUnreadable,
		string(signAs(t, k, licenses.FileAPIVersion, oldTrial)): licenses.ReasonUnreadable,
	} {
		for _, inOrg := range []bool{true, false} {
			if _, err := checker(t, release, "2026-11-19").Add(context.Background(), []byte(raw), inOrg); reason(err) != want {
				t.Fatalf("err = %v, want %s", err, want)
			}
		}
	}
	for _, d := range []string{dir, filepath.Dir(appPath(t, "designer", "x"))} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("%s was made for a refused license", d)
		}
	}
}

// The license lands in a folder private to the user, made by the store when it is missing.
func TestAddKeepsTheLicenseInAFolderPrivateToTheUser(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	k, release, _ := signer(t)
	if _, err := checker(t, release, "2026-11-19").Add(context.Background(), sign(t, k, license), true); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(os.Getenv("HOME"), ".config", home.Org+"-dev")
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, "licenses", "acme-2026.license"): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s is %v, want %v", path, got, want)
		}
	}
}

// A linked org folder is refused on write, and the refusal names the org folder's path.
func TestAddRefusesALinkedOrgFolderNamingItsPath(t *testing.T) {
	dir := org(t)
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	k, release, _ := signer(t)
	_, err := checker(t, release, "2026-11-19").Add(context.Background(), sign(t, k, license), true)
	var p *problem.Problem
	if !errors.As(err, &p) || !strings.Contains(p.Detail, "the folder "+dir) {
		t.Fatalf("err = %v", err)
	}
}

// license use makes a license of this app's the active one; a license refused or not there is refused or not found, and the choice stays.
func TestUseChoosesOneOfTheAppsLicenses(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	ctx := context.Background()
	put(t, orgFile(t, "newest"), sign(t, k, named("newest", "2026-11-10", "publishing-events")))
	put(t, appFile(t, "designer", "older"), sign(t, k, named("older", "2026-11-01", "sync")))
	put(t, appFile(t, "designer", "broken"), []byte("not json"))
	c := checker(t, release, "2026-11-19")
	if got, err := c.Use(ctx, "older"); err != nil || !got.Active || got.ID != "older" {
		t.Fatalf("use = %+v, %v", got, err)
	}
	if f := found(t, release, "2026-11-19"); active(f) != "older" {
		t.Fatalf("found = %+v", f)
	}
	var p *problem.Problem
	if _, err := c.Use(ctx, "broken"); reason(err) != licenses.ReasonUnreadable {
		t.Fatalf("use broken: %v", err)
	}
	if _, err := c.Use(ctx, "nobody"); !errors.As(err, &p) || p.Type != problem.TypeNotFound {
		t.Fatalf("use nobody: %v", err)
	}
	if f := found(t, release, "2026-11-19"); active(f) != "older" {
		t.Fatalf("the choice changed: %+v", f)
	}
}

// remove takes away the files of one license and clears the choice when it named it, so the newest is active again; other licenses, the trial and other apps' choices stay.
func TestRemoveTakesOneLicenseAndClearsItsChoice(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	ctx := context.Background()
	put(t, orgFile(t, "newest"), sign(t, k, named("newest", "2026-11-10", "publishing-events")))
	put(t, appFile(t, "designer", "older"), sign(t, k, named("older", "2026-11-01", "sync")))
	put(t, appPath(t, "designer", "trial"), noteOn("designer", "2026-11-15"))
	put(t, appPath(t, "kanban", "license-active"), []byte("older\n"))
	c := checker(t, release, "2026-11-19")
	if _, err := c.Use(ctx, "older"); err != nil {
		t.Fatal(err)
	}
	shown, err := c.Removing("older")
	if err != nil || len(shown) != 1 || shown[0].File != appFile(t, "designer", "older") || shown[0].ID != "older" {
		t.Fatalf("removing = %+v, %v", shown, err)
	}
	if err := c.Remove(ctx, shown); err != nil {
		t.Fatal(err)
	}
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 1 || active(f) != "newest" || f.Chosen != "" || f.Trial == nil {
		t.Fatalf("found = %+v", f)
	}
	if raw, _ := os.ReadFile(appPath(t, "kanban", "license-active")); string(raw) != "older\n" {
		t.Fatalf("another app's choice changed: %q", raw)
	}
	// removing one that is not chosen leaves the choice
	put(t, appFile(t, "designer", "older"), sign(t, k, named("older", "2026-11-01", "sync")))
	if _, err := c.Use(ctx, "older"); err != nil {
		t.Fatal(err)
	}
	shown, _ = c.Removing("newest")
	if err := c.Remove(ctx, shown); err != nil {
		t.Fatal(err)
	}
	if f := found(t, release, "2026-11-19"); f.Chosen != "older" || active(f) != "older" {
		t.Fatalf("found = %+v", f)
	}
}

// remove takes away a refused file by the id it names, an old trial key among them, and every copy of one id.
func TestRemoveTakesRefusedFilesAndEveryCopy(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	ctx := context.Background()
	put(t, appFile(t, "designer", "designer-1-trial"), signAs(t, k, licenses.FileAPIVersion, oldTrial))
	put(t, orgFile(t, "acme-2026"), sign(t, k, license))
	put(t, appFile(t, "designer", "acme-2026"), sign(t, k, license))
	c := checker(t, release, "2026-11-19")
	for id, n := range map[string]int{"designer-1-trial": 1, "acme-2026": 2} {
		shown, err := c.Removing(id)
		if err != nil || len(shown) != n {
			t.Fatalf("%s: removing = %+v, %v", id, shown, err)
		}
		if err := c.Remove(ctx, shown); err != nil {
			t.Fatal(err)
		}
	}
	if f := found(t, release, "2026-11-19"); len(f.Taken) != 0 || len(f.Refused) != 0 {
		t.Fatalf("found = %+v", f)
	}
}

func TestRemoveWithNoSuchLicenseIsNotFound(t *testing.T) {
	org(t)
	_, release, _ := signer(t)
	var p *problem.Problem
	if _, err := checker(t, release, "2026-11-19").Removing("acme-2026"); !errors.As(err, &p) || p.Type != problem.TypeNotFound {
		t.Fatalf("err = %v", err)
	}
}

// Remove takes away only what was shown: a file changed since is refused, and no file is removed.
func TestRemoveTakesOnlyWhatWasShown(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, orgFile(t, "acme-2026"), sign(t, k, license))
	put(t, appFile(t, "designer", "acme-2026"), sign(t, k, license))
	c := checker(t, release, "2026-11-19")
	shown, err := c.Removing("acme-2026")
	if err != nil {
		t.Fatal(err)
	}
	changed := named("acme-2026", "2026-11-02", "publishing-events")
	put(t, orgFile(t, "acme-2026"), sign(t, k, changed))
	var p *problem.Problem
	if err := c.Remove(context.Background(), shown); !errors.As(err, &p) || p.Reason != store.ReasonChanged {
		t.Fatalf("err = %v", err)
	}
	for _, file := range []string{orgFile(t, "acme-2026"), appFile(t, "designer", "acme-2026")} {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("%s was removed: %v", file, err)
		}
	}
	if err := c.Remove(context.Background(), []licenses.Removal{{ID: "x", File: filepath.Join(t.TempDir(), "x.license")}}); err == nil {
		t.Fatal("removed a file that is no license file of the app")
	}
}

// A license before its first day opens nothing yet.
func TestALicenseBeforeItsFirstDayOpensNothing(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, orgFile(t, "acme-2026"), sign(t, k, license))
	if got := on(t, list(checker(t, release, "2026-11-05"))); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
		t.Fatalf("on before its first day = %v", got)
	}
}

// Fleet puts license files in from its secret store as links (ADR-L8): a link to a file is read, a link to anything else refused.
func TestALinkToALicenseIsReadAndToAFolderRefused(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	secrets := t.TempDir()
	put(t, filepath.Join(secrets, "org"), sign(t, k, license))
	for _, f := range []string{orgFile(t, "x"), appFile(t, "designer", "x")} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(secrets, "org"), orgFile(t, "acme-2026")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secrets, appFile(t, "designer", "folder")); err != nil {
		t.Fatal(err)
	}
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 1 || f.Taken[0].ID != "acme-2026" || len(f.Refused) != 1 || f.Refused[0].Reason != licenses.ReasonUnreadable {
		t.Fatalf("found = %+v", f)
	}
}

// A dev build keeps its licenses in <Org>-dev and <app>-dev (ADR-L5): it never reads the release's, and license add never writes over them.
func TestADevBuildNeverTouchesTheReleasesLicenses(t *testing.T) {
	dir := org(t)
	releases := filepath.Join(filepath.Dir(dir), "naywee", "licenses", "acme-2026.license")
	k, _, dev := signer(t)
	prodRaw := sign(t, k, license)
	put(t, releases, prodRaw)
	f, err := checker(t, dev, "2026-11-19").Read()
	if err != nil || len(f.Taken) != 0 || len(f.Refused) != 0 {
		t.Fatalf("a dev build read the release's license: %+v, %v", f, err)
	}
	devLicense := license
	devLicense.KeyID = "dev-2026"
	if _, err := checker(t, dev, "2026-11-19").Add(context.Background(), sign(t, k, devLicense), true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(releases); !bytes.Equal(got, prodRaw) {
		t.Fatal("a dev build wrote over the release's license")
	}
	if _, err := os.Stat(orgFile(t, "acme-2026")); err != nil || !strings.HasSuffix(filepath.Dir(filepath.Dir(orgFile(t, "acme-2026"))), "-dev") {
		t.Fatalf("the dev license is not in the dev folder: %v", err)
	}
}

// A choice that is a folder names nothing: Read does not fail, no license is active, and use, add and remove write over it through the store.
func TestAChoiceThatIsAFolderNamesNothing(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	ctx := context.Background()
	put(t, orgFile(t, "acme-2026"), sign(t, k, license))
	path := appPath(t, "designer", "license-active")
	if err := os.MkdirAll(filepath.Join(path, "inside"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := checker(t, release, "2026-11-19")
	f, err := c.Read()
	if err != nil || active(f) != "" || f.Chosen != "" || len(f.Taken) != 1 {
		t.Fatalf("found = %+v, %v", f, err)
	}
	if got := on(t, list(c)); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
		t.Fatalf("on = %v, want no license active", got)
	}
	shown, err := c.Removing("acme-2026")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Remove(ctx, shown); err != nil {
		t.Fatalf("remove beside the choice: %v", err)
	}
	if _, err := c.Add(ctx, sign(t, k, license), true); err != nil {
		t.Fatalf("add over the choice: %v", err)
	}
	if f := found(t, release, "2026-11-19"); active(f) != "acme-2026" || f.Chosen != "acme-2026" {
		t.Fatalf("found after add = %+v", f)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Use(ctx, "acme-2026"); err != nil {
		t.Fatalf("use over the choice: %v", err)
	}
	if f := found(t, release, "2026-11-19"); active(f) != "acme-2026" {
		t.Fatalf("found after use = %+v", f)
	}
}

// A choice the store cannot read, a pipe or a file it may not read, names nothing, and only a hand change makes it: use and add refuse, naming the path and saying to remove or fix it by hand, and write nothing.
func TestAChoiceTheStoreCannotReadRefusesUseAndAdd(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, path string){
		"a pipe": func(t *testing.T, path string) {
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"no permission": func(t *testing.T, path string) {
			put(t, path, []byte("acme-2026\n"))
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			org(t)
			k, release, _ := signer(t)
			put(t, orgFile(t, "acme-2026"), sign(t, k, license))
			path := appPath(t, "designer", "license-active")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			spoil(t, path)
			c := checker(t, release, "2026-11-19")
			f, err := c.Read()
			if err != nil || active(f) != "" || f.Chosen != "" || len(f.Taken) != 1 {
				t.Fatalf("found = %+v, %v", f, err)
			}
			if got := on(t, list(c)); !slices.Equal(got, []string{"edit", features.StreamingLogs.ID}) {
				t.Fatalf("on = %v, want no license active", got)
			}
			refusesByHand(t, c, path, sign(t, k, license))
		})
	}
}

// refusesByHand checks that use and add refuse the choice at path with a Problem refused that names it and says to fix it by hand, and that nothing was written.
func refusesByHand(t *testing.T, c *licenses.Checker, path string, raw []byte) {
	t.Helper()
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	entries := func() []string {
		var names []string
		_ = filepath.WalkDir(filepath.Dir(path), func(p string, _ fs.DirEntry, _ error) error { names = append(names, p); return nil })
		return names
	}
	was := entries()
	for what, run := range map[string]func() error{
		"use": func() error { _, err := c.Use(context.Background(), "acme-2026"); return err },
		"add": func() error { _, err := c.Add(context.Background(), raw, false); return err },
	} {
		err := run()
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || !strings.Contains(p.Detail, path) || !strings.Contains(p.Detail, "remove or fix it by hand, then try again") {
			t.Fatalf("%s: err = %v, want refused naming %s and saying to fix it by hand", what, err, path)
		}
	}
	if after, err := os.Lstat(path); err != nil || after.Mode() != before.Mode() {
		t.Fatalf("the choice changed: %v, %v", after, err)
	}
	if now := entries(); !slices.Equal(now, was) {
		t.Fatalf("files written: %v, was %v", now, was)
	}
}

// A file in a licenses folder is named by its id: one named otherwise is refused as id_mismatch under its file's name, in the app's folder and the org's.
func TestAFileNotNamedByItsIDIsRefused(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, appFile(t, "designer", "other"), sign(t, k, license))
	put(t, orgFile(t, "elsewhere"), sign(t, k, named("ada-2026", "2026-11-01", "sync")))
	f := found(t, release, "2026-11-19")
	if len(f.Taken) != 0 || len(f.Refused) != 2 {
		t.Fatalf("found = %+v", f)
	}
	for _, r := range f.Refused {
		if r.Reason != licenses.ReasonIDMismatch || (r.ID != "other" && r.ID != "elsewhere") {
			t.Fatalf("refused = %+v", r)
		}
	}
}

// A refused file is known by its file's name, never by the metadata.id nothing signed.
func TestARefusedFileIsKnownByItsName(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	bad := edit(t, sign(t, k, license), func(f map[string]any) { f["spec"].(map[string]any)["signature"] = "AAAA" })
	put(t, appFile(t, "designer", "mine"), bad)
	put(t, orgFile(t, "theirs"), bad)
	f := found(t, release, "2026-11-19")
	if len(f.Refused) != 2 || f.Refused[0].ID != "mine" || f.Refused[1].ID != "theirs" {
		t.Fatalf("refused = %+v", f.Refused)
	}
}

// A choice that is a link leading nowhere or to a file it may not read names nothing, and the store never writes through a link: use and add refuse as for a pipe, and the link and what it led to stay.
func TestAChoiceThatIsAnUnreadableLinkNamesNothing(t *testing.T) {
	for name, target := range map[string]func(t *testing.T, path string){
		"a link to nothing": func(*testing.T, string) {},
		"a link to a file it may not read": func(t *testing.T, path string) {
			put(t, path, []byte("acme-2026\n"))
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			org(t)
			k, release, _ := signer(t)
			put(t, orgFile(t, "acme-2026"), sign(t, k, license))
			path := appPath(t, "designer", "license-active")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			to := filepath.Join(t.TempDir(), "elsewhere")
			target(t, to)
			if err := os.Symlink(to, path); err != nil {
				t.Fatal(err)
			}
			c := checker(t, release, "2026-11-19")
			if f, err := c.Read(); err != nil || active(f) != "" || f.Chosen != "" {
				t.Fatalf("found = %+v, %v", f, err)
			}
			refusesByHand(t, c, path, sign(t, k, license))
			if link, err := os.Readlink(path); err != nil || link != to {
				t.Fatalf("the link changed: %q, %v", link, err)
			}
		})
	}
}

// The move of the old folders copies the old single license file of mankit v4 back with the licenses, its choice and trial note, byte for byte, so a rollback to an app on mankit v4 still finds its license.
func TestTheMoveCopiesTheOldLicenseFileBack(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(xdg, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(xdg, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(xdg, "state"))
	moves, err := home.Moves("rollback-app")
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{"license": "first form\n", filepath.Join("licenses", "acme.license"): "{}\n", "license-active": "acme\n", "trial": "note\n"}
	for name, body := range kept {
		path := filepath.Join(moves[0].From, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.MoveOld(&bytes.Buffer{}, "rollback-app"); err != nil {
		t.Fatal(err)
	}
	for name, body := range kept {
		for _, dir := range []string{moves[0].From, moves[0].To} {
			if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != body {
				t.Fatalf("%s in %s: %q, %v; want %q", name, dir, got, err, body)
			}
		}
	}
}
