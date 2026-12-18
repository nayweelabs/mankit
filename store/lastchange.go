package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/internal/forms"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store/internal/disk"
)

// LastChangeKind is the kind of the file that names who made the last change in a turn (contracts mankit/v5 store-last-change).
const LastChangeKind = "StoreLastChange"

// lastChangeName is the file in a turn's .queue: a dot-file, so the change queue's rules leave it alone.
const lastChangeName = ".last-change.json"

// LastChange is who made the last change in a turn, when, and what it wrote: the one home a server reads to name the actor of a change it did not make itself, such as a file a CLI wrote.
type LastChange struct {
	ID    string
	Actor actor.Actor
	App   string
	At    time.Time
	Keys  []Key
}

// Covers says whether this change is the one that left key as a reader found it changed at changed, such as a file's modification time:
// key is one it wrote, or inside one, and it was made no earlier than that. A reader names its actor only then; another writer close by,
// or one outside the store that left no record, is not taken for it, and the reader names who runs it instead.
func (l LastChange) Covers(key Key, changed time.Time) bool {
	if l.At.Before(changed) {
		return false
	}
	return slices.ContainsFunc(l.Keys, func(k Key) bool { return k == key || strings.HasPrefix(string(k), string(key)+"/") })
}

// lastChangeFile is LastChange as the file holds it (contracts mankit/v5 store-last-change).
type lastChangeFile struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		ID string `json:"id"`
	} `json:"metadata"`
	Spec struct {
		Actor       string    `json:"actor"`
		ActorSource string    `json:"actorSource"`
		App         string    `json:"app"`
		At          time.Time `json:"at"`
		Keys        []Key     `json:"keys"`
	} `json:"spec"`
}

// LastChange is who made the last change in thing's turn, the folder's own when thing is empty; false when no change was made there since this file came in.
func (s *Scope) LastChange(thing Key) (LastChange, bool, error) {
	if thing != "" {
		if err := thing.check(); err != nil {
			return LastChange{}, false, err
		}
	}
	path := filepath.Join(s.queueFor(s.line(thing)).Dir(), lastChangeName)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return LastChange{}, false, nil
	}
	if err != nil {
		return LastChange{}, false, problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("who made the last change cannot be read from %s: %v", path, err))
	}
	var f lastChangeFile
	if err := json.Unmarshal(data, &f); err != nil || f.APIVersion != forms.LastChange || f.Kind != LastChangeKind || f.Spec.Actor == "" {
		return LastChange{}, false, problem.FailAt(problem.TypeFailed, "", "", fmt.Sprintf("%s is not a %s %s naming its actor", path, forms.LastChange, LastChangeKind))
	}
	return LastChange{ID: f.Metadata.ID, Actor: actor.Actor{Name: f.Spec.Actor, Source: f.Spec.ActorSource}, App: f.Spec.App, At: f.Spec.At, Keys: f.Spec.Keys}, true, nil
}

// recordLastChange leaves who made the change of ops in every turn it holds, before the turns are given up; the change is made already,
// so a file that cannot be written is said, never a failure of the change.
func (s *Scope) recordLastChange(t *turns, ops []op) {
	var f lastChangeFile
	f.APIVersion, f.Kind = forms.LastChange, LastChangeKind
	f.Metadata.ID = newID()
	who := actor.Of(t.ctx)
	f.Spec.Actor, f.Spec.ActorSource, f.Spec.App, f.Spec.At = who.Name, who.Source, s.app.ID, time.Now().UTC()
	for _, o := range ops {
		for _, k := range o.keys() {
			if !slices.Contains(f.Spec.Keys, k) {
				f.Spec.Keys = append(f.Spec.Keys, k)
			}
		}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return
	}
	data = append(data, '\n')
	for _, dir := range t.dirs() {
		r, err := os.OpenRoot(dir)
		if err == nil {
			err = disk.Write(r, lastChangeName, data, 0o600)
			r.Close()
		}
		if err != nil {
			fmt.Fprintf(logOf(s.app), "store: the change was made, but who made it cannot be written in %s: %v\n", dir, err)
		}
	}
}
