package prefs

import (
	"errors"
	"io/fs"
	"path/filepath"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/serve"
)

// LocationKind is the kind of the `location list` answer; contracts mankit/v5 location-list says what each field of Location means.
const LocationKind = "LocationList"

// Location is one place the app keeps things.
// UsedBytes and CapBytes are only a kept stream's, its events history or its log: the bytes its files use now, absent when its folder cannot be read, and its retention size-mb in bytes.
type Location struct {
	Key       string `json:"key" yaml:"key"`
	Label     string `json:"label" yaml:"label"`
	Path      string `json:"path" yaml:"path"`
	Note      string `json:"note,omitempty" yaml:"note,omitempty"`
	UsedBytes *int64 `json:"usedBytes,omitempty" yaml:"usedBytes,omitempty"`
	CapBytes  *int64 `json:"capBytes,omitempty" yaml:"capBytes,omitempty"`
}

// Locations is where the app whose folders are named folder keeps things: its config file, its data folder, then extra.
func Locations(folder, config string, extra ...Location) ([]Location, error) {
	data, err := home.ProductData(folder)
	if err != nil {
		return nil, err
	}
	out := []Location{
		{Key: "config", Label: "This app's config", Path: config},
		{Key: "data", Label: "This app's data", Path: data},
	}
	return append(out, extra...), nil
}

// streams are the rows of the streams app keeps on disk, its events history in its data folder data and its log, each with the bytes it uses and its cap as serve reads it;
// a cap the app's config cannot give, as a value its key refuses, is left out, as a size whose folder cannot be read is, so the list is still answered.
func streams(app serve.App, data string) ([]Location, error) {
	logs, err := app.LogsFolder()
	if err != nil {
		return nil, err
	}
	rows := []Location{
		{Key: "events", Label: "This app's events history", Path: filepath.Join(data, filepath.FromSlash(string(events.HistoryFolder)))},
		{Key: "logs", Label: "This app's logs", Path: logs},
	}
	limits := []func() (retention.Limits, error){app.EventLimits, app.LogLimits}
	for i := range rows {
		if n, ok := used(rows[i].Path); ok {
			rows[i].UsedBytes = &n
		}
		if lim, err := limits[i](); err == nil {
			rows[i].CapBytes = &lim.Size
		}
	}
	return rows, nil
}

// used is how many bytes the files under dir use, false when dir cannot be read whole, as a folder not made yet; a file removed while it is counted, as a clean removes one, counts nothing.
func used(dir string) (int64, bool) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		n += info.Size()
		return nil
	})
	return n, err == nil
}

// locationList is the `location list` answer, its sizes only in mankit/v5, the first set with them (contracts mankit/v5 location-list); the sets before it answer each row without them (serve's inMankit).
type locationList []Location

// ForMankit is l as the mankit set (serve's Contract.Mankit) answers it.
func (l locationList) ForMankit(set string) any {
	if set == "v5" {
		return l
	}
	out := make(locationList, len(l))
	for i, r := range l {
		r.UsedBytes, r.CapBytes = nil, nil
		out[i] = r
	}
	return out
}
