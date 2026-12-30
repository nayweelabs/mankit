package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/forms"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store/internal/disk"
)

// ChangesKind is the kind of the file that names who made the last changes in a turn (contracts mankit/v5 store-changes).
const ChangesKind = "StoreChanges"

// changesName is the file in a turn's .queue: a dot-file, so the change queue's rules leave it alone, and the queue's .gitignore keeps it out of git.
const changesName = ".changes.json"

// keptChanges is how many changes the file keeps, the oldest dropped first (contracts mankit/v5 store-changes); a var only so a test can shorten it.
var keptChanges = 32

// changesFile is the file's shape (contracts mankit/v5 store-changes).
type changesFile struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Changes []changeEntry `json:"changes"`
	} `json:"spec"`
}

// changeEntry is one change: who made it, when, and the sum of what it left at each key, empty where it left nothing.
type changeEntry struct {
	ID          string      `json:"id"`
	At          time.Time   `json:"at"`
	Actor       string      `json:"actor"`
	ActorSource string      `json:"actorSource"`
	App         string      `json:"app"`
	Keys        []changeKey `json:"keys"`
}

type changeKey struct {
	Key    Key    `json:"key"`
	Digest string `json:"digest"`
}

// WhoLeft is who made the newest change in thing's turn (the folder's own when thing is empty) that left exactly sum at key, an Item's Sum as a reader finds it, empty for a key that is gone;
// false when no change the store keeps did, such as one by a writer outside the store, or one older than the last kept. So two writers close together, even to one key, are never taken for each other.
// A server's events Source reads it to name who made a change it did not make itself, such as a file a CLI wrote (events.Found.Actor).
func (s *Scope) WhoLeft(thing, key Key, sum string) (actor.Actor, bool, error) {
	for _, k := range []Key{thing, key} {
		if k != "" {
			if err := k.check(); err != nil {
				return actor.Actor{}, false, err
			}
		}
	}
	f, err := readChanges(filepath.Join(s.queueFor(s.line(thing)).Dir(), changesName))
	if err != nil {
		return actor.Actor{}, false, err
	}
	for i := len(f.Spec.Changes) - 1; i >= 0; i-- {
		c := f.Spec.Changes[i]
		if slices.Contains(c.Keys, changeKey{Key: key, Digest: sum}) {
			return actor.Actor{Name: c.Actor, Source: c.ActorSource}, true, nil
		}
	}
	return actor.Actor{}, false, nil
}

// changesSchema is the changes file's schema, read through the shared reader (G-CODE-9).
const changesSchema = "mankit/v7/store-changes.schema.json"

// readChanges is the file at path, empty when there is none.
func readChanges(path string) (changesFile, error) {
	var f changesFile
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(configdoc.Fill(changesSchema, data), &f)
	}
	if err != nil || f.APIVersion != forms.Changes || f.Kind != ChangesKind {
		return changesFile{}, problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("%s is not a readable %s %s (%s)", disk.Named(path), forms.Changes, ChangesKind, disk.Says(err)))
	}
	return f, nil
}

// entryFor is the change ops will make, as who makes it and what it will leave at each key, worked out from the ops' own bytes before anything is written:
// a put leaves its body, a removal nothing, a move what was at its source (a folder's sum is empty).
func (s *Scope) entryFor(t *turns, ops []op) changeEntry {
	who := actor.Of(t.ctx)
	e := changeEntry{ID: newID(), At: time.Now().UTC(), Actor: who.Name, ActorSource: who.Source, App: s.app.ID}
	// What each key holds as the change stands, op by op; a key not here is what the disk holds.
	staged := map[Key]*[]byte{}
	bodyOf := func(k Key) *[]byte {
		if b, ok := staged[k]; ok {
			return b
		}
		if item, there, err := s.a.get(k); err == nil && there {
			return &item.Body
		}
		return nil
	}
	for _, o := range ops {
		switch o.kind {
		case opPut:
			body := o.body
			staged[o.key] = &body
		case opRemove:
			staged[o.key] = nil
		case opMove:
			staged[o.key], staged[o.from] = bodyOf(o.from), nil
		}
		for _, k := range o.keys() {
			if !slices.ContainsFunc(e.Keys, func(c changeKey) bool { return c.Key == k }) {
				e.Keys = append(e.Keys, changeKey{Key: k})
			}
		}
	}
	for i, c := range e.Keys {
		if b := staged[c.Key]; b != nil {
			e.Keys[i].Digest = SumOf(*b)
		}
	}
	return e
}

// addChange adds e to the file of every turn the change holds, while it holds them, so no two writers write a file at once; the oldest past keptChanges go.
// A file that cannot be written is said, never a failure of the change; one that cannot be read starts again.
func (s *Scope) addChange(t *turns, e changeEntry) {
	s.rewriteChanges(t, func(c []changeEntry) []changeEntry {
		c = append(c, e)
		if n := len(c); n > keptChanges {
			c = slices.Clone(c[n-keptChanges:])
		}
		return c
	})
}

// dropChange takes the change id out of the file of every turn it holds, as the change was not made.
func (s *Scope) dropChange(t *turns, id string) {
	s.rewriteChanges(t, func(c []changeEntry) []changeEntry {
		return slices.DeleteFunc(c, func(e changeEntry) bool { return e.ID == id })
	})
}

func (s *Scope) rewriteChanges(t *turns, edit func([]changeEntry) []changeEntry) {
	for _, dir := range t.dirs() {
		path := filepath.Join(dir, changesName)
		f, err := readChanges(path)
		if err != nil {
			fmt.Fprintf(logOf(s.app), "store: %v; it starts again\n", err)
		}
		f.APIVersion, f.Kind = forms.Changes, ChangesKind
		f.Spec.Changes = edit(f.Spec.Changes)
		if f.Spec.Changes == nil {
			f.Spec.Changes = []changeEntry{}
		}
		data, err := json.MarshalIndent(f, "", "  ")
		if err == nil {
			var r *os.Root
			if r, err = os.OpenRoot(dir); err == nil {
				err = disk.Write(r, changesName, append(data, '\n'), 0o600)
				r.Close()
			}
		}
		if err != nil {
			fmt.Fprintf(logOf(s.app), "store: who makes the change cannot be written in %s: %v\n", dir, err)
		}
	}
}
