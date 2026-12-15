package store

import (
	"context"
	"errors"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
)

// adapter is how a scope keeps its things; files is the one every build has, always on.
type adapter interface {
	get(key Key) (Item, bool, error)
	// look is what is at key now: a file's body, or a folder.
	look(key Key) (body []byte, there, folder bool, err error)
	there(thing Key) bool
	list(prefix Key) ([]Key, error)
	revision() (string, error)
	// settle puts back what this user's change cut short left in the lines a change to thing meets, before the change waits for its turn.
	settle(ctx context.Context, thing Key) error
	// blocked refuses a key a change cut short still holds, or with an empty key, the folder itself.
	blocked(t *turns, key Key) error
	// commit makes ops all or nothing inside the turns held, and reads them back.
	commit(t *turns, ops []op) error
	unfinished(thing Key) ([]Unfinished, error)
	// clear removes the marks of ids in thing's turn still there once their turns are taken.
	clear(ctx context.Context, thing Key, ids []string) ([]Unfinished, error)
	close() error
}

// opener is the module an app attaches to an enterprise feature (ADR-E9), such as a database, to keep scopes in something other than files.
type opener interface {
	open(s *Scope) (adapter, error)
}

// pick is the one place a scope's adapter is chosen (G-CODE-7): the module of the first feature in the app's list that is an opener or an Opener and is on, else files.
// A feature that is on but cannot run refuses the scope, and a closed Opener that Keeps it only reads it; neither ever falls back to files (ADR-S22).
func pick(list *features.List, s *Scope) (adapter, error) {
	if list != nil {
		for _, p := range list.Parts() {
			o, ok := p.Part.(opener)
			b, isBackend := p.Part.(Opener)
			if isBackend && !ok {
				o, ok = backendOpener{o: b}, true
			}
			if !ok {
				continue
			}
			on, err := list.On(p.ID)
			if err != nil {
				return nil, err
			}
			if on {
				return o.open(s)
			}
			if !isBackend {
				continue
			}
			keeps, err := b.Keeps(s.place())
			if err != nil {
				return nil, err
			}
			if keeps {
				closed := list.Closed(p.ID, "the scope is only read: nothing is written, and nothing goes to files instead")
				var refused *problem.Problem
				if closed != nil && !errors.As(closed, &refused) {
					return nil, closed
				}
				return backendOpener{o: b, closed: closed}.open(s)
			}
		}
	}
	return openFiles(s)
}
