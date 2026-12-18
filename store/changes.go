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

// readChanges is the file at path, empty when there is none.
func readChanges(path string) (changesFile, error) {
	var f changesFile
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err != nil || f.APIVersion != forms.Changes || f.Kind != ChangesKind {
		return changesFile{}, problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("%s is not a readable %s %s (%v)", path, forms.Changes, ChangesKind, err))
	}
	return f, nil
}

// recordChange adds the change of ops, as it now stands, to the file of every turn it holds, while it still holds them, so no two writers write a file at once.
// The change is made already, so a file that cannot be written is said, never a failure of the change; one that cannot be read starts again.
func (s *Scope) recordChange(t *turns, ops []op) {
	who := actor.Of(t.ctx)
	e := changeEntry{ID: newID(), At: time.Now().UTC(), Actor: who.Name, ActorSource: who.Source, App: s.app.ID}
	for _, o := range ops {
		for _, k := range o.keys() {
			if slices.ContainsFunc(e.Keys, func(c changeKey) bool { return c.Key == k }) {
				continue
			}
			// What the change left, read back: a file's sum, or nothing where it took the key away or made a folder.
			digest := ""
			if item, there, err := s.a.get(k); err == nil && there {
				digest = item.Sum
			}
			e.Keys = append(e.Keys, changeKey{Key: k, Digest: digest})
		}
	}
	for _, dir := range t.dirs() {
		path := filepath.Join(dir, changesName)
		f, err := readChanges(path)
		if err != nil {
			fmt.Fprintf(logOf(s.app), "store: %v; it starts again\n", err)
		}
		f.APIVersion, f.Kind = forms.Changes, ChangesKind
		f.Spec.Changes = append(f.Spec.Changes, e)
		if n := len(f.Spec.Changes); n > keptChanges {
			f.Spec.Changes = slices.Clone(f.Spec.Changes[n-keptChanges:])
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
			fmt.Fprintf(logOf(s.app), "store: the change was made, but who made it cannot be written in %s: %v\n", dir, err)
		}
	}
}
