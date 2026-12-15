package store

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store/internal/crash"
	"go.naywee.com/mankit/v5/store/internal/queue"
)

// Keeper keeps a scope's things somewhere other than files, such as a SQL database (ADR-S22): each key's body, and a change's writes in one transaction.
// The store does the rest once for every keeper: keys, turns, Wants and the read-back.
type Keeper interface {
	Reader
	// Revision moves with every change committed and never with a read.
	Revision() (string, error)
	// Commit runs fn in one transaction: kept whole when fn returns nil, and not at all otherwise, as when the process is killed before it ends.
	Commit(ctx context.Context, fn func(KeeperTx) error) error
	Close() error
}

// Reader reads a keeper's things.
type Reader interface {
	// Body is what the thing at key holds, and whether one is there; an empty body is there.
	Body(key Key) ([]byte, bool, error)
	// Keys is every thing at or inside prefix, in any order; an empty prefix is every thing in the scope.
	Keys(prefix Key) ([]Key, error)
}

// KeeperTx is one transaction of a keeper; it reads its own writes.
type KeeperTx interface {
	Reader
	// Put writes the thing at key whole; exec marks a file that may be run, such as a script.
	Put(key Key, body []byte, exec bool) error
	// Delete removes every thing at or inside key.
	Delete(key Key) error
	// Move names every thing at or inside from under to instead, as Key.rebase does.
	Move(from, to Key) error
}

// KeeperBackend is k as a Backend, so a module's Opener hands the port a keeper: every Commit is one of k's transactions, in which the store checks each write again with the rules staging uses (meets), makes it, and reads all back before it is kept.
func KeeperBackend(k Keeper) Backend { return keeperBackend{k} }

type keeperBackend struct{ k Keeper }

func (b keeperBackend) Close() error { return b.k.Close() }

func (b keeperBackend) Get(key Key) (Item, bool, error) {
	body, there, err := b.k.Body(key)
	if err != nil || !there {
		return Item{}, false, err
	}
	return Item{Body: body, Sum: SumOf(body)}, true, nil
}

func (b keeperBackend) Look(key Key) ([]byte, bool, bool, error) { return lookIn(b.k, key) }

func (b keeperBackend) List(prefix Key) ([]Key, error) { return b.k.Keys(prefix) }

func (b keeperBackend) Revision() (string, error) { return b.k.Revision() }

func (b keeperBackend) Commit(ctx context.Context, writes []Write) error {
	return b.k.Commit(ctx, func(tx KeeperTx) error {
		// A test may stop the change dead after any write (crash); the transaction is then never kept, as when the process is killed there.
		step := crash.Counter()
		look := func(k Key) ([]byte, bool, bool, error) { return lookIn(tx, k) }
		var w ends
		for _, wr := range writes {
			o := op{kind: opOf[wr.Kind], key: wr.Key, from: wr.From, body: wr.Body, want: wr.Want, exec: wr.Exec}
			if err := meets(o, look); err != nil {
				return err
			}
			if err := write(tx, o); err != nil {
				return err
			}
			w.add(o)
			if err := step(); err != nil {
				return err
			}
		}
		return w.readBack(look)
	})
}

// opOf is each Write's kind as an op names it.
var opOf = [...]opKind{WritePut: opPut, WriteRemove: opRemove, WriteMove: opMove}

// write makes one op in tx.
func write(tx KeeperTx, o op) error {
	switch o.kind {
	case opPut:
		return tx.Put(o.key, o.body, o.exec)
	case opRemove:
		return tx.Delete(o.key)
	}
	return tx.Move(o.from, o.key)
}

// lookIn is what r has at key: a file's body, or a folder when a thing is inside it.
func lookIn(r Reader, key Key) ([]byte, bool, bool, error) {
	body, there, err := r.Body(key)
	if err != nil || there {
		return body, there, false, err
	}
	inside, err := r.Keys(key)
	if err != nil {
		return nil, false, false, err
	}
	return nil, len(inside) > 0, len(inside) > 0, nil
}

// end is where a change leaves one key: gone, there, or a file holding body.
type end struct {
	there, file bool
	body        []byte
}

// ends is where a change's ops leave each key they touch, the last op touching a key winning, so a commit reads back what it made.
type ends map[Key]end

func (e *ends) add(o op) {
	if *e == nil {
		*e = ends{}
	}
	m := *e
	// A keeper's folder is there only while a thing is inside it, so a folder an op takes things out of may go: it is no longer read back.
	for k, v := range m {
		if v.there && !v.file && slices.ContainsFunc(o.keys(), func(at Key) bool { return at != k && at.within(k) }) {
			delete(m, k)
		}
	}
	switch o.kind {
	case opPut:
		m[o.key] = end{there: true, file: true, body: o.body}
	case opRemove:
		m.drop(o.key)
		m[o.key] = end{}
	case opMove:
		moved := ends{}
		for k, v := range m {
			if k.within(o.from) {
				moved[k.rebase(o.from, o.key)] = v
			}
		}
		m.drop(o.from)
		m.drop(o.key)
		m[o.from] = end{}
		m[o.key] = end{there: true}
		for k, v := range moved {
			m[k] = v
		}
	}
}

// drop forgets every key at or inside at.
func (e ends) drop(at Key) {
	for k := range e {
		if k.within(at) {
			delete(e, k)
		}
	}
}

// readBack checks look finds every key where the change left it.
func (e ends) readBack(look func(Key) ([]byte, bool, bool, error)) error {
	for k, want := range e {
		body, there, folder, err := look(k)
		if err != nil {
			return err
		}
		if there != want.there || want.file && (folder || !bytes.Equal(body, want.body)) {
			return notReadBack(k)
		}
	}
	return nil
}

// notReadBack is a key a change wrote that does not hold what it wrote.
func notReadBack(k Key) error {
	return problem.FailAt(problem.TypeFailed, queue.ReasonNotReadBack, string(k), fmt.Sprintf("%s was written but could not be read back as written", k))
}
