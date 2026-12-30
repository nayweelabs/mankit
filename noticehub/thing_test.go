package noticehub_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/noticehub"
)

// thingList is the shop's feature list with live events on, its thing main, and ThingFor reading the request's project header.
func thingList(t *testing.T) *features.List {
	t.Helper()
	list := features.New([]features.Feature{events.Feature}, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }, On: func() ([]string, error) { return nil, nil }})
	if err := events.Attach(list, events.Config{Product: "shop", Thing: "main", ThingFor: func(r *http.Request) string { return r.Header.Get("X-Project") },
		Catalog: []string{"shop." + noticehub.ShownType, "shop." + noticehub.AskedType}}); err != nil {
		t.Fatal(err)
	}
	return list
}

func TestAShowUnderAThingNamesItsSource(t *testing.T) {
	note := noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success}
	for _, list := range []*features.List{nil, thingList(t)} {
		n := noticehub.Notices{Product: "shop", Events: list}
		e, err := n.Show(events.WithThing(context.Background(), "garden"), sender, note)
		if err != nil || e.Source != "/shop/garden" {
			t.Fatalf("list %v: %q %v", list != nil, e.Source, err)
		}
		e, err = n.ShowUndo(events.WithThing(context.Background(), "garden"), sender, "Arranged 3 boxes")
		if err != nil || e.Source != "/shop/garden" {
			t.Fatalf("undo, list %v: %q %v", list != nil, e.Source, err)
		}
	}
}

func TestAShowWithNoThingKeepsTheProduct(t *testing.T) {
	n := noticehub.Notices{Product: "shop"}
	e, err := n.Show(context.Background(), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
	if err != nil || e.Source != "/shop/shop" {
		t.Fatalf("%q %v", e.Source, err)
	}
}

func TestAShowUnderABadThingIsRefused(t *testing.T) {
	for _, list := range []*features.List{nil, thingList(t)} {
		n := noticehub.Notices{Product: "shop", Events: list}
		_, err := n.Show(events.WithThing(context.Background(), "../garden"), sender, noticehub.Note{Text: "Card 12 moved", Meaning: noticehub.Success})
		if !errors.Is(err, events.ErrNotAThing) {
			t.Fatalf("list %v: %v", list != nil, err)
		}
	}
}

func TestSendNamesTheThingThingForReads(t *testing.T) {
	n := noticehub.Notices{Product: "shop", Events: thingList(t)}
	route := n.Send(nil)
	for _, c := range []struct{ body, kind string }{
		{`{"text": "Card 12 moved", "meaning": "success"}`, noticehub.ShownKind},
		{`{"text": "Leave with unsaved changes?", "meaning": "question", "choices": [{"value": "save", "label": "Save"}]}`, noticehub.AskedKind},
	} {
		for project, want := range map[string]string{"garden": "/shop/garden", "": "/shop/main"} {
			r := httptest.NewRequest(http.MethodPost, noticehub.Path, strings.NewReader(c.body))
			r.Header.Set("Content-Type", "application/json")
			if project != "" {
				r.Header.Set("X-Project", project)
			}
			w := httptest.NewRecorder()
			route.Handler(w, r)
			var a answer
			if err := json.NewDecoder(w.Body).Decode(&a); err != nil {
				t.Fatal(err)
			}
			var e events.Event
			if err := json.Unmarshal(a.Data, &e); err != nil {
				t.Fatal(err)
			}
			if w.Code != http.StatusOK || a.Kind != c.kind || e.Source != want {
				t.Fatalf("%s, project %q: %d %s %q, want %q", c.kind, project, w.Code, a.Kind, e.Source, want)
			}
		}
	}
}
