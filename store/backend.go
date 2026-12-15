package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
)

// Opener is the module an app attaches to an enterprise feature (ADR-E9) whose adapter lives in a package of its own, such as store/sqlite: the first one on in the app's list opens each scope as a Backend, and with none on a scope is kept in files.
// While its feature is closed (switched off, off on this machine, or locked by the license), a scope it Keeps is still opened through it and read there, every write refused naming the feature: it never falls back to files, which would hide what it keeps.
type Opener interface {
	Open(at Place) (Backend, error)
	// Keeps reports whether the scope at is kept here already; it must not make anything.
	Keeps(at Place) (bool, error)
}

// Place is the scope a Backend keeps: the app it writes for, its folder, which names it, and whether it is one of the app's own private folders.
type Place struct {
	App     App
	Root    string
	Private bool
}

// Backend keeps a scope's things somewhere that makes a change all or nothing by itself, such as a database's transaction, so nothing is ever left cut short:
// the port still takes every change's turn, checks its keys and Wants and stages its writes; the Backend checks the Wants again inside its commit and refuses one no longer met as ReasonChanged.
type Backend interface {
	Get(key Key) (Item, bool, error)
	// Look is what is at key now: a file's body, or a folder, a key with things inside it.
	Look(key Key) (body []byte, there, folder bool, err error)
	// List is every thing at or inside prefix, in any order; the port puts it in the walk's order.
	List(prefix Key) ([]Key, error)
	Revision() (string, error)
	// Commit makes writes, in order, all or nothing, and reads them back before they count.
	Commit(ctx context.Context, writes []Write) error
	Close() error
}

// WriteKind is what one Write does.
type WriteKind byte

// The kinds of Write.
const (
	WritePut WriteKind = iota
	WriteRemove
	WriteMove
)

// Write is one write of a change as a Backend makes it: Key is what is put or removed, or moved to; From what is moved; Exec a put of a file that may be run.
type Write struct {
	Kind WriteKind
	Key  Key
	From Key
	Body []byte
	Want Want
	Exec bool
}

// Check refuses as changed a thing at at that is not what w wants, in the words every adapter refuses it with.
func (w Want) Check(at Key, there, folder bool, body []byte) error {
	return unmet(at, w, there, folder, body)
}

// kinds is each op's kind as a Write names it.
var kinds = [...]WriteKind{opPut: WritePut, opRemove: WriteRemove, opMove: WriteMove}

// backendOpener is an Opener as pick takes it; closed, when set, refuses every write of the scopes it opens.
type backendOpener struct {
	o      Opener
	closed error
}

func (b backendOpener) open(s *Scope) (adapter, error) {
	be, err := b.o.Open(s.place())
	if err != nil {
		return nil, err
	}
	return backend{be, b.closed}, nil
}

// place is the scope as a Backend names it.
func (s *Scope) place() Place { return Place{App: s.app, Root: s.root, Private: s.private} }

// closedBy is the refusal of every write to a scope that the closed feature id keeps, by what closes it (G-STACK-15).
func closedBy(list *features.List, id string) (*problem.Problem, error) {
	reason, by := features.ReasonOff, "the owner's switch"
	locked, err := list.LockedBy(id)
	if err != nil {
		return nil, err
	}
	env, err := list.OffByEnv(id)
	if err != nil {
		return nil, err
	}
	switch {
	case locked != "":
		reason, by = features.ReasonLocked, "the "+locked
	case env:
		reason, by = features.ReasonEnvOff, "this machine's variable"
	}
	return problem.Fail(problem.TypeRefused, reason, fmt.Sprintf("the feature %s keeps this scope and is closed by %s, so the scope is only read: nothing is written, and nothing goes to files instead", id, by)), nil
}

// backend is a Backend as the port drives it: no journal, no marks, so nothing is ever cut short or settled, and blocked only while its feature is closed.
type backend struct {
	b      Backend
	closed error
}

func (a backend) get(key Key) (Item, bool, error) { return a.b.Get(key) }

func (a backend) look(key Key) ([]byte, bool, bool, error) { return a.b.Look(key) }

func (a backend) there(thing Key) bool {
	_, there, _, err := a.b.Look(thing)
	return err == nil && there
}

func (a backend) list(prefix Key) ([]Key, error) {
	keys, err := a.b.List(prefix)
	if err != nil {
		return nil, err
	}
	if keys == nil {
		keys = []Key{}
	}
	slices.SortFunc(keys, walkOrder)
	return keys, nil
}

func (a backend) revision() (string, error) { return a.b.Revision() }

func (a backend) settle(context.Context, Key) error { return nil }

func (a backend) blocked(*turns, Key) error { return a.closed }

func (a backend) commit(t *turns, ops []op) error {
	if t.over() {
		return errors.New("the turn's limit passed, so the change stopped before its first write")
	}
	writes := make([]Write, len(ops))
	for i, o := range ops {
		writes[i] = Write{Kind: kinds[o.kind], Key: o.key, From: o.from, Body: o.body, Want: o.want, Exec: o.exec}
	}
	return a.b.Commit(t.ctx, writes)
}

func (a backend) unfinished(Key) ([]Unfinished, error) { return []Unfinished{}, nil }

func (a backend) clear(context.Context, Key, []string) ([]Unfinished, error) {
	return []Unfinished{}, nil
}

func (a backend) close() error { return a.b.Close() }
