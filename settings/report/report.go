// Package report keeps what each config migrate did, the one record that `<app> config migrate` and the Settings page both show.
// Each report is a folder in the app's data folder, migrate/<time>-<from>-<to>/, holding report.json (the Report), report.txt (the same Report in plain words, Text)
// and config.yaml.before (the file exactly as it was before the migrate, secrets included). A migrate with nothing to say writes none.
// config.yaml.before stays in the app's data folder, this user's alone; Read, List and the web never serve it.
// contracts has no form for the report, so report.json is the Report's own small shape, with no apiVersion or kind.
package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

// Folder is the folder in the app's data folder that holds its migrate reports.
const Folder = "migrate"

// The files of one report's folder.
const (
	JSONFile   = "report.json"
	TextFile   = "report.txt"
	BeforeFile = "config.yaml.before"
)

// NoVersion is the <from> of a report's folder name when the file had no metadata.contracts, as every file written before migrate.
const NoVersion = "none"

// timeLayout is a report's time in its folder name: UTC, fixed width, so names sort oldest first, and safe in a file name on Linux and macOS.
const timeLayout = "20060102-150405.000000000"

// Report is what one migrate did to an app's config.yaml. A value is as config.yaml writes it. The caller, config migrate, gives a Secret key's value as settings.Hidden, never as itself; Write does not check it.
type Report struct {
	App  string    `json:"app"`            // the app's product ID
	From string    `json:"from,omitempty"` // the file's metadata.contracts before; empty when it had none
	To   string    `json:"to"`             // the contracts version migrate moved the file to
	At   time.Time `json:"at"`             // when it ran; Write sets it when it is zero

	Moved         []Moved   `json:"moved"`         // keys moved to their new name, each with its value
	Defaults      []Default `json:"defaults"`      // changed defaults the file still had the old one of: each kept or taken
	SetByYou      []Kept    `json:"setByYou"`      // keys left as they are because you set them
	ChangedForYou []Changed `json:"changedForYou"` // values migrate chose for you, such as the suggested option with --yes: check them
	Refused       []Refused `json:"refused"`       // what migrate would not do, and what to do next
}

// Moved is a key moved to its new name, its value kept.
type Moved struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Value string `json:"value"`
}

// Default is a changed default the file still had the old one of: Taken is true when the file now follows New, false when Old was kept and written in the file.
type Default struct {
	Key   string `json:"key"`
	Old   string `json:"old"`
	New   string `json:"new"`
	Taken bool   `json:"taken"`
}

// Kept is a key migrate never touches because you set it.
type Kept struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Changed is a value migrate changed without your answer, and why.
type Changed struct {
	Key  string `json:"key"`
	From string `json:"from"`
	To   string `json:"to"`
	Why  string `json:"why"`
}

// Refused is what migrate would not do and what to do next; Key is empty when the whole file was refused, such as a file moved by a newer app.
type Refused struct {
	Key  string `json:"key,omitempty"`
	Why  string `json:"why"`
	Next string `json:"next"`
}

// Empty says the migrate has nothing to report: nothing moved, taken, kept, changed or refused, and the file's version unchanged. Keys set by you alone change nothing; a file stamped with its first metadata.contracts is reported, from none.
func (r Report) Empty() bool {
	return len(r.Moved)+len(r.Defaults)+len(r.ChangedForYou)+len(r.Refused) == 0 && r.From == r.To
}

// Text is the Report in plain words, the report.txt of its folder and what the command prints.
func (r Report) Text() string {
	var b strings.Builder
	from := r.From
	if from == "" {
		from = "none (written before migrate)"
	}
	fmt.Fprintf(&b, "%s settings: contracts %s → %s\n", r.App, from, r.To)
	if !r.At.IsZero() {
		fmt.Fprintf(&b, "at %s\n", r.At.UTC().Format(time.RFC3339))
	}
	section := func(title string, n int, line func(i int)) {
		if n == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s\n", title)
		for i := range n {
			line(i)
		}
	}
	section("Keys moved", len(r.Moved), func(i int) {
		m := r.Moved[i]
		fmt.Fprintf(&b, "  %s → %s, value kept (%s)\n", m.From, m.To, m.Value)
	})
	section("Defaults", len(r.Defaults), func(i int) {
		d := r.Defaults[i]
		if d.Taken {
			fmt.Fprintf(&b, "  %s: new default taken, %s (was %s)\n", d.Key, d.New, d.Old)
		} else {
			fmt.Fprintf(&b, "  %s: old default kept, %s (new is %s)\n", d.Key, d.Old, d.New)
		}
	})
	section("Kept, you set them", len(r.SetByYou), func(i int) {
		k := r.SetByYou[i]
		fmt.Fprintf(&b, "  %s: %s\n", k.Key, k.Value)
	})
	section("Changed for you, check", len(r.ChangedForYou), func(i int) {
		c := r.ChangedForYou[i]
		fmt.Fprintf(&b, "  %s: %s → %s (%s)\n", c.Key, c.From, c.To, c.Why)
	})
	section("Refused", len(r.Refused), func(i int) {
		x := r.Refused[i]
		key := x.Key
		if key == "" {
			key = "the file"
		}
		fmt.Fprintf(&b, "  %s: %s\n    next: %s\n", key, x.Why, x.Next)
	})
	return b.String()
}

// Record is one saved report: its folder's name in Folder, and the Report its report.json holds.
type Record struct {
	Name   string
	Report Report
	// Problem is why List could not read this report's report.json, such as a broken file; Report is then empty. Empty when it was read.
	Problem string
}

// safeVersion is what a version in a folder name may hold.
var safeVersion = regexp.MustCompile(`^[0-9A-Za-z.+-]+$`)

// Write saves r in a new folder of app's data folder, migrate/<time>-<from>-<to>/, with report.json, report.txt and before as config.yaml.before, all in one change of the store, and gives the folder's path.
// An Empty r writes nothing and gives "". r.At is the time in the name, now when zero; when a report already has that name, as two in the same instant, the time moves on by a nanosecond until the name is free, so no report replaces another.
func Write(ctx context.Context, app store.App, r Report, before []byte) (string, error) {
	if r.Empty() {
		return "", nil
	}
	from := r.From
	if from == "" {
		from = NoVersion
	}
	for _, v := range []string{from, r.To} {
		if !safeVersion.MatchString(v) {
			return "", problem.FailAt(problem.TypeRefused, "", "", fmt.Sprintf("no migrate report was written: %q is no contracts version", v))
		}
	}
	if r.App == "" {
		r.App = app.ID
	}
	if r.At.IsZero() {
		r.At = time.Now()
	}
	r.At = r.At.UTC()
	scope, err := store.Data(app)
	if err != nil {
		return "", unkept(err)
	}
	defer scope.Close()
	var name string
	err = scope.Change(ctx, Folder, "config migrate report", func(tx store.Tx) error {
		for {
			name = r.At.Format(timeLayout) + "-" + from + "-" + r.To
			there, err := store.ListIn(tx, store.Key(Folder+"/"+name))
			if err != nil {
				return err
			}
			if len(there) == 0 {
				break
			}
			r.At = r.At.Add(time.Nanosecond)
		}
		body, err := json.MarshalIndent(r.filled(), "", "  ")
		if err != nil {
			return err
		}
		for _, f := range []struct {
			file string
			body []byte
		}{
			{BeforeFile, before},
			{JSONFile, append(body, '\n')},
			{TextFile, []byte(r.Text())},
		} {
			if err := tx.Put(store.Key(Folder+"/"+name+"/"+f.file), f.body, store.Absent()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", unkept(err)
	}
	dir, err := home.ProductData(app.ID)
	if err != nil {
		return "", unkept(err)
	}
	return filepath.Join(dir, Folder, name), nil
}

// unkept is err, why Write kept no report, with the data folder's path cut from what it says: a place under it is named relative to it, and the folder itself as "the data folder", so a failure never shows where this user's data is (R14). A Problem keeps its type and reason.
func unkept(err error) error {
	root, rerr := home.Data()
	if rerr != nil || root == "" {
		return err
	}
	relative := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, root+string(filepath.Separator), ""), root, "the data folder")
	}
	var p *problem.Problem
	if !errors.As(err, &p) {
		return errors.New(relative(err.Error()))
	}
	out := *p
	out.Title, out.Detail = relative(p.Title), relative(p.Detail)
	if err != error(p) {
		out.Detail = relative(err.Error()) // what wraps p may name the place too
	}
	out.At = slices.Clone(p.At)
	for i := range out.At {
		out.At[i].File = relative(out.At[i].File)
	}
	return &out
}

// filled is r with every group a list, never null, so a reader of report.json finds each one.
func (r Report) filled() Report {
	if r.Moved == nil {
		r.Moved = []Moved{}
	}
	if r.Defaults == nil {
		r.Defaults = []Default{}
	}
	if r.SetByYou == nil {
		r.SetByYou = []Kept{}
	}
	if r.ChangedForYou == nil {
		r.ChangedForYou = []Changed{}
	}
	if r.Refused == nil {
		r.Refused = []Refused{}
	}
	return r
}

// Read is the report saved in the folder name of app id's migrate reports, every group a list, as Write writes it, so a report.json that leaves one out is read the same.
func Read(id, name string) (Record, error) {
	scope, err := store.Data(store.App{ID: id})
	if err != nil {
		return Record{}, err
	}
	defer scope.Close()
	return read(scope, name)
}

func read(scope *store.Scope, name string) (Record, error) {
	if strings.ContainsRune(name, '/') {
		return Record{}, problem.FailAt(problem.TypeRefused, store.ReasonOutside, name, fmt.Sprintf("%q is no migrate report's name: a name is one folder", name))
	}
	key, err := store.ParseKey(Folder + "/" + name + "/" + JSONFile)
	if err != nil {
		return Record{}, err
	}
	if path.Dir(string(key)) != Folder+"/"+name {
		return Record{}, problem.FailAt(problem.TypeRefused, store.ReasonOutside, name, fmt.Sprintf("%q is no migrate report's name", name))
	}
	item, there, err := scope.Get(key)
	if err != nil {
		return Record{}, err
	}
	if !there {
		return Record{}, problem.FailAt(problem.TypeNotFound, "", name, fmt.Sprintf("there is no migrate report %s", name))
	}
	var r Report
	if err := json.Unmarshal(item.Body, &r); err != nil {
		return Record{}, problem.FailAt(problem.TypeFailed, "", name, fmt.Sprintf("the migrate report %s cannot be read: %v", name, err))
	}
	return Record{Name: name, Report: r.filled()}, nil
}

// List is every migrate report of app id, oldest first; none is an empty list. A report that cannot be read is listed with its Problem, and the others as usual.
func List(id string) ([]Record, error) {
	scope, err := store.Data(store.App{ID: id})
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	keys, err := scope.List(Folder)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, k := range keys {
		rest := strings.TrimPrefix(string(k), Folder+"/")
		if name, file, ok := strings.Cut(rest, "/"); ok && file == JSONFile {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	out := []Record{}
	for _, name := range names {
		rec, err := read(scope, name)
		if err != nil {
			rec = Record{Name: name, Problem: err.Error()}
		}
		out = append(out, rec)
	}
	return out, nil
}
