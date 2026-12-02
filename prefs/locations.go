package prefs

import (
	"go.naywee.com/mankit/v5/home"
)

// LocationKind is the kind of the `location list` answer; contracts mankit/v3 location-list says what each field of Location means.
const LocationKind = "LocationList"

// Location is one place the app keeps things.
type Location struct {
	Key   string `json:"key" yaml:"key"`
	Label string `json:"label" yaml:"label"`
	Path  string `json:"path" yaml:"path"`
	Note  string `json:"note,omitempty" yaml:"note,omitempty"`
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
