package report_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/testhome"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings/report"
	"go.naywee.com/mankit/v5/store"
)

// TestMain runs the tests in a home of their own (testhome.Run).
func TestMain(m *testing.M) { testhome.Run(m) }

// at is the invented time of the tests' reports.
var at = time.Date(2026, 12, 29, 15, 50, 2, 123456789, time.UTC)

// sample is a report with something in every group, of an invented app.
func sample(app string) report.Report {
	return report.Report{
		App: app, From: "2.43.1", To: "2.44.0", At: at,
		Moved:         []report.Moved{{From: "serve.open", To: "serve.browser", Value: "true"}},
		Defaults:      []report.Default{{Key: "serve.port", Old: "5173", New: "5174", Taken: true}, {Key: "queue.wait", Old: "30s", New: "1m"}},
		SetByYou:      []report.Kept{{Key: "theme", Value: "dark"}},
		ChangedForYou: []report.Changed{{Key: "notify.sound", From: "on", To: "off", Why: "--yes took the suggested option"}},
	}
}

func TestWriteSavesTheFolderAndItsThreeFiles(t *testing.T) {
	app := store.App{ID: "report-three"}
	before := []byte("apiVersion: naywee/report-three/config/v1\nkind: Config\nmetadata:\n  id: report-three\nspec:\n  theme: dark\n")
	dir, err := report.Write(context.Background(), app, sample(app.ID), before)
	if err != nil {
		t.Fatal(err)
	}
	data, err := home.ProductData(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(data, "migrate", "20261229-155002.123456789-2.43.1-2.44.0"); dir != want {
		t.Fatalf("folder %s, want %s", dir, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{"config.yaml.before", "report.json", "report.txt"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("files %v, want %v", names, want)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "config.yaml.before")); string(got) != string(before) {
		t.Fatalf("config.yaml.before is %q, want %q", got, before)
	}
	var j map[string]any
	body, _ := os.ReadFile(filepath.Join(dir, "report.json"))
	if err := json.Unmarshal(body, &j); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"app", "from", "to", "at", "moved", "defaults", "setByYou", "changedForYou", "refused"} {
		if _, ok := j[k]; !ok {
			t.Errorf("report.json has no %s: %s", k, body)
		}
	}
	if refused, ok := j["refused"].([]any); !ok || len(refused) != 0 {
		t.Errorf("report.json refused is %v, want an empty list", j["refused"])
	}
	text, _ := os.ReadFile(filepath.Join(dir, "report.txt"))
	for _, want := range []string{
		"report-three settings: contracts 2.43.1 → 2.44.0",
		"Keys moved\n  serve.open → serve.browser, value kept (true)",
		"serve.port: new default taken, 5174 (was 5173)",
		"queue.wait: old default kept, 30s (new is 1m)",
		"Kept, you set them\n  theme: dark",
		"Changed for you, check\n  notify.sound: on → off (--yes took the suggested option)",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("report.txt has no %q:\n%s", want, text)
		}
	}
	if got := sample(app.ID).Text(); string(text) != got {
		t.Errorf("report.txt is not the Report's Text:\n%s\nwant\n%s", text, got)
	}
}

func TestWriteWithNothingToSayWritesNone(t *testing.T) {
	app := store.App{ID: "report-none"}
	r := report.Report{App: app.ID, From: "2.44.0", To: "2.44.0", SetByYou: []report.Kept{{Key: "theme", Value: "dark"}}}
	dir, err := report.Write(context.Background(), app, r, []byte("spec: {}\n"))
	if err != nil || dir != "" {
		t.Fatalf("Write gave %q, %v; want no folder and no error", dir, err)
	}
	data, err := home.ProductData(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(data, "migrate")); !os.IsNotExist(err) {
		t.Fatalf("a migrate folder is there (%v), want none", err)
	}
	list, err := report.List(app.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("List gave %v, %v; want none", list, err)
	}
}

// A report whose file's version changed is not empty, though nothing else moved: a file stamped with its first metadata.contracts is reported, from none.
func TestAReportOfAChangedVersionIsNotEmpty(t *testing.T) {
	for name, r := range map[string]report.Report{
		"stamped, from none": {From: "", To: "2.44.0"},
		"to a new release":   {From: "2.43.1", To: "2.44.0", SetByYou: []report.Kept{{Key: "theme", Value: "dark"}}},
	} {
		if r.Empty() {
			t.Errorf("%s: %+v is empty", name, r)
		}
	}
	if r := (report.Report{From: "2.44.0", To: "2.44.0", SetByYou: []report.Kept{{Key: "theme", Value: "dark"}}}); !r.Empty() {
		t.Errorf("the same version, only keys set by you: %+v is not empty", r)
	}
}

func TestWriteRefusedKeySaysWhatNext(t *testing.T) {
	app := store.App{ID: "report-refused"}
	r := report.Report{App: app.ID, To: "2.44.0", At: at,
		Refused: []report.Refused{
			{Key: "projects", Why: "its value is no folder", Next: "set projects to a folder, then run config migrate again"},
			{Why: "the file was moved by a newer report-refused", Next: "update the app first"},
		}}
	dir, err := report.Write(context.Background(), app, r, []byte("spec: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(dir, "-none-2.44.0") {
		t.Errorf("folder %s, want <time>-none-2.44.0 for a file with no metadata.contracts", dir)
	}
	text, _ := os.ReadFile(filepath.Join(dir, "report.txt"))
	for _, want := range []string{
		"contracts none (written before migrate) → 2.44.0",
		"Refused\n  projects: its value is no folder\n    next: set projects to a folder, then run config migrate again",
		"  the file: the file was moved by a newer report-refused\n    next: update the app first",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("report.txt has no %q:\n%s", want, text)
		}
	}
	rec, err := report.Read(app.ID, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := rec.Report.Refused; len(got) != 2 || got[0].Next != r.Refused[0].Next || got[1].Key != "" {
		t.Errorf("Read refused %+v, want %+v", got, r.Refused)
	}
}

func TestReadGivesBackWhatWriteWrote(t *testing.T) {
	app := store.App{ID: "report-read"}
	want := sample(app.ID)
	dir, err := report.Write(context.Background(), app, want, []byte("spec: {}\n"))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := report.Read(app.ID, filepath.Base(dir))
	if err != nil {
		t.Fatal(err)
	}
	want.Refused = []report.Refused{}
	if rec.Name != filepath.Base(dir) || !reflect.DeepEqual(rec.Report, want) {
		t.Fatalf("Read gave %s %+v, want %s %+v", rec.Name, rec.Report, filepath.Base(dir), want)
	}
	list, err := report.List(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !reflect.DeepEqual(list[0], rec) {
		t.Fatalf("List gave %+v, want [%+v]", list, rec)
	}
	for _, name := range []string{"../elsewhere", filepath.Base(dir) + "/inside", "a/b"} {
		if _, err := report.Read(app.ID, name); err == nil {
			t.Errorf("Read of %s gave no error", name)
		}
	}
}

func TestListKeepsTheOthersWhenOneIsBroken(t *testing.T) {
	app := store.App{ID: "report-broken"}
	r := sample(app.ID)
	first, err := report.Write(context.Background(), app, r, []byte("first\n"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := report.Write(context.Background(), app, r, []byte("second\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "report.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := report.List(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("List gave %+v, want two records", list)
	}
	if list[0].Name != filepath.Base(first) || list[0].Problem == "" || !reflect.DeepEqual(list[0].Report, report.Report{}) {
		t.Errorf("the broken report is %+v, want its name, a Problem and no Report", list[0])
	}
	if list[1].Name != filepath.Base(second) || list[1].Problem != "" || list[1].Report.To != "2.44.0" {
		t.Errorf("the good report is %+v, want it read as usual", list[1])
	}
	if _, err := report.Read(app.ID, filepath.Base(first)); err == nil {
		t.Error("Read of the broken report gave no error")
	}
}

func TestWriteTwoInTheSameInstantDoNotCollide(t *testing.T) {
	app := store.App{ID: "report-twice"}
	r := sample(app.ID)
	first, err := report.Write(context.Background(), app, r, []byte("first\n"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := report.Write(context.Background(), app, r, []byte("second\n"))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("both reports are in %s", first)
	}
	if got, _ := os.ReadFile(filepath.Join(first, "config.yaml.before")); string(got) != "first\n" {
		t.Errorf("the first report's before is %q, want first", got)
	}
	list, err := report.List(app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Name != filepath.Base(first) || list[1].Name != filepath.Base(second) {
		t.Fatalf("List gave %+v, want the first then the second", list)
	}
}

// A report Write cannot keep says why without the data folder's path: here the app's data folder is a link, which the store refuses, and the failure names the folder relative to the data folder.
func TestAFailedWriteShowsNoDataPath(t *testing.T) {
	const id = "linked-invented"
	dir, err := home.ProductData(id)
	if err != nil {
		t.Fatal(err)
	}
	root, err := home.Data()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), dir); err != nil {
		t.Fatal(err)
	}
	_, err = report.Write(context.Background(), store.App{ID: id}, sample(id), []byte("size: small\n"))
	if err == nil {
		t.Fatal("a report was kept in a linked folder")
	}
	var p *problem.Problem
	if !errors.As(err, &p) || strings.Contains(err.Error(), root) || strings.Contains(p.Detail, root) || !strings.Contains(p.Detail, home.Folder(id)) {
		t.Fatalf("%T %v", err, err)
	}
	for _, at := range p.At {
		if strings.Contains(at.File, root) {
			t.Fatalf("place %+v", at)
		}
	}
}
