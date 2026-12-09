package mongostore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"sync/atomic"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/internal/queue"
)

// scope is one scope in the replica set: a document per file in things, named by the scope's folder and the key; a folder is there while a file is inside it.
// Every commit also counts up the scope's document in revisions, so two commits to one scope from anywhere meet as a write conflict and one is tried again.
type scope struct {
	client *mongo.Client
	db     *mongo.Database
	name   string
	hide   []string
}

// thing is one file as kept.
type thing struct {
	Scope string `bson:"scope"`
	Key   string `bson:"key"`
	Body  []byte `bson:"body"`
	Exec  bool   `bson:"exec,omitempty"`
}

func (s *scope) things() *mongo.Collection    { return s.db.Collection("things") }
func (s *scope) revisions() *mongo.Collection { return s.db.Collection("revisions") }

func (s *scope) Close() error { return s.client.Disconnect(context.Background()) }

// crashAfter, above zero, stops the next commit dead after that many writes, before it commits; crashed says it did, and onCrash, when set, ends the process there. Tests only.
var (
	crashAfter atomic.Int64
	crashed    atomic.Bool
	onCrash    func()
	errCrashed = errors.New("mongostore: stopped dead after a write, as a test asked")
)

func (s *scope) Get(key store.Key) (store.Item, bool, error) {
	body, there, err := s.file(context.Background(), key)
	if err != nil || !there {
		return store.Item{}, false, s.fail(key, err)
	}
	return store.Item{Body: body, Sum: store.SumOf(body)}, true, nil
}

func (s *scope) Look(key store.Key) ([]byte, bool, bool, error) {
	body, there, folder, err := s.look(context.Background(), key)
	return body, there, folder, s.fail(key, err)
}

// fail is err, a driver's error wrapped inside this package, as the port says it: a Problem, with no secret in it; nil stays nil.
func (s *scope) fail(key store.Key, err error) error {
	if err == nil {
		return nil
	}
	return fail(s.hide, key, "MongoDB", err)
}

// wrap names what failed and keeps err inside, so a transaction still sees the driver's labels and tries a write conflict again.
func wrap(what string, err error) error { return fmt.Errorf("%s: %w", what, err) }

// look is what is at key as ctx sees it, inside a transaction or not: a file's body, or a folder.
func (s *scope) look(ctx context.Context, key store.Key) ([]byte, bool, bool, error) {
	body, there, err := s.file(ctx, key)
	if err != nil || there {
		return body, there, false, err
	}
	folder, err := s.folder(ctx, key)
	return nil, folder, folder, err
}

// file is the body of the file at key, and whether one is there.
func (s *scope) file(ctx context.Context, key store.Key) ([]byte, bool, error) {
	var t thing
	err := s.things().FindOne(ctx, bson.D{{Key: "scope", Value: s.name}, {Key: "key", Value: string(key)}}).Decode(&t)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, wrap(string(key)+" cannot be read", err)
	}
	if t.Body == nil {
		t.Body = []byte{}
	}
	return t.Body, true, nil
}

// inside is the filter of every file inside the folder key.
func (s *scope) inside(key store.Key) bson.D {
	return bson.D{{Key: "scope", Value: s.name}, {Key: "key", Value: bson.Regex{Pattern: "^" + regexp.QuoteMeta(string(key)+"/")}}}
}

// folder says whether a file is inside key.
func (s *scope) folder(ctx context.Context, key store.Key) (bool, error) {
	err := s.things().FindOne(ctx, s.inside(key), options.FindOne().SetProjection(bson.D{{Key: "_id", Value: 1}})).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, wrap(string(key)+" cannot be read", err)
	}
	return true, nil
}

// under is every file inside the folder key, with its body.
func (s *scope) under(ctx context.Context, key store.Key) ([]thing, error) {
	cur, err := s.things().Find(ctx, s.inside(key))
	if err != nil {
		return nil, wrap(string(key)+" cannot be read", err)
	}
	var out []thing
	if err := cur.All(ctx, &out); err != nil {
		return nil, wrap(string(key)+" cannot be read", err)
	}
	return out, nil
}

func (s *scope) List(prefix store.Key) ([]store.Key, error) {
	keys, err := s.list(prefix)
	return keys, s.fail(prefix, err)
}

func (s *scope) list(prefix store.Key) ([]store.Key, error) {
	ctx := context.Background()
	filter := bson.D{{Key: "scope", Value: s.name}}
	if prefix != "" {
		if _, there, err := s.file(ctx, prefix); err != nil || there {
			if there {
				return []store.Key{prefix}, nil
			}
			return nil, err
		}
		filter = s.inside(prefix)
	}
	cur, err := s.things().Find(ctx, filter, options.Find().SetProjection(bson.D{{Key: "key", Value: 1}}))
	if err != nil {
		return nil, wrap("the scope cannot be listed", err)
	}
	var found []thing
	if err := cur.All(ctx, &found); err != nil {
		return nil, wrap("the scope cannot be listed", err)
	}
	out := make([]store.Key, len(found))
	for i, t := range found {
		out[i] = store.Key(t.Key)
	}
	return out, nil
}

// Revision is the count of the scope's commits, which moves with every change and never with a read.
func (s *scope) Revision() (string, error) {
	var r struct {
		N int64 `bson:"n"`
	}
	err := s.revisions().FindOne(context.Background(), bson.D{{Key: "_id", Value: s.name}}).Decode(&r)
	if err != nil && !errors.Is(err, mongo.ErrNoDocuments) {
		return "", s.fail("", wrap("the scope's revision cannot be read", err))
	}
	return "mongodb:" + strconv.FormatInt(r.N, 10), nil
}

// Commit makes writes in one transaction, a snapshot that sees its own writes: each Want checked again as the transaction finds the thing, the scope's revision counted up, all read back, then committed with the majority's word.
// A write conflict, such as another machine's commit to the scope, is tried again from the start, so a Want is always checked against what is there.
func (s *scope) Commit(ctx context.Context, writes []store.Write) error {
	sess, err := s.client.StartSession()
	if err != nil {
		return s.fail("", wrap("a session cannot be started", err))
	}
	defer sess.EndSession(context.Background())
	txn := options.Transaction().SetReadConcern(readconcern.Snapshot()).SetWriteConcern(writeconcern.Majority())
	_, err = sess.WithTransaction(ctx, func(ctx context.Context) (any, error) {
		c := &commit{s: s, ctx: ctx, ends: map[store.Key]*[]byte{}}
		for _, w := range writes {
			if err := c.write(w); err != nil {
				return nil, err
			}
		}
		_, err := s.revisions().UpdateOne(ctx, bson.D{{Key: "_id", Value: s.name}}, bson.D{{Key: "$inc", Value: bson.D{{Key: "n", Value: int64(1)}}}}, options.UpdateOne().SetUpsert(true))
		if err != nil {
			return nil, wrap("the scope's revision cannot be counted up", err)
		}
		if err := c.step(); err != nil {
			return nil, err
		}
		return nil, c.readBack()
	}, txn)
	if err != nil {
		return fail(s.hide, "", "MongoDB did not make the change", err)
	}
	return nil
}

// commit is one try of a transaction: the writes made so far and where each key ends.
type commit struct {
	s     *scope
	ctx   context.Context
	n     int
	ends  map[store.Key]*[]byte // nil is no file
	order []store.Key
}

// step counts one write, and stops the commit dead there when a test asked.
func (c *commit) step() error {
	c.n++
	if n := crashAfter.Load(); n > 0 && int64(c.n) == n {
		crashAfter.Store(0)
		crashed.Store(true)
		if onCrash != nil {
			onCrash()
		}
		return errCrashed
	}
	return nil
}

// end says where key ends, as the read-back checks it.
func (c *commit) end(key store.Key, body []byte) {
	if _, seen := c.ends[key]; !seen {
		c.order = append(c.order, key)
	}
	if body == nil {
		c.ends[key] = nil
		return
	}
	b := body
	c.ends[key] = &b
}

func (c *commit) write(w store.Write) error {
	switch w.Kind {
	case store.WritePut:
		return c.put(w)
	case store.WriteRemove:
		return c.remove(w)
	case store.WriteMove:
		return c.move(w)
	}
	return fmt.Errorf("mongostore: a write of kind %d is not known", w.Kind)
}

func (c *commit) put(w store.Write) error {
	body, there, folder, err := c.s.look(c.ctx, w.Key)
	if err != nil {
		return err
	}
	if folder {
		return problem.FailAt(problem.TypeRefused, store.ReasonChanged, string(w.Key), fmt.Sprintf("%s is a folder, so no file is written there", w.Key))
	}
	if err := w.Want.Check(w.Key, there, false, body); err != nil {
		return err
	}
	if err := c.noFileAbove(w.Key); err != nil {
		return err
	}
	return c.keep(w.Key, w.Body, w.Exec)
}

// keep writes the file at key whole.
func (c *commit) keep(key store.Key, body []byte, exec bool) error {
	if body == nil {
		body = []byte{}
	}
	t := thing{Scope: c.s.name, Key: string(key), Body: body, Exec: exec}
	_, err := c.s.things().ReplaceOne(c.ctx, bson.D{{Key: "scope", Value: c.s.name}, {Key: "key", Value: string(key)}}, t, options.Replace().SetUpsert(true))
	if err != nil {
		return wrap(string(key)+" cannot be written", err)
	}
	c.end(key, body)
	return c.step()
}

func (c *commit) remove(w store.Write) error {
	body, there, folder, err := c.s.look(c.ctx, w.Key)
	if err != nil {
		return err
	}
	if err := w.Want.Check(w.Key, there, folder, body); err != nil || !there {
		return err
	}
	if !folder {
		return c.drop(w.Key)
	}
	inside, err := c.s.under(c.ctx, w.Key)
	if err != nil {
		return err
	}
	if _, err := c.s.things().DeleteMany(c.ctx, c.s.inside(w.Key)); err != nil {
		return wrap(string(w.Key)+" cannot be removed", err)
	}
	for _, t := range inside {
		c.end(store.Key(t.Key), nil)
	}
	return c.step()
}

// drop removes the file at key.
func (c *commit) drop(key store.Key) error {
	if _, err := c.s.things().DeleteOne(c.ctx, bson.D{{Key: "scope", Value: c.s.name}, {Key: "key", Value: string(key)}}); err != nil {
		return wrap(string(key)+" cannot be removed", err)
	}
	c.end(key, nil)
	return c.step()
}

func (c *commit) move(w store.Write) error {
	if within(w.Key, w.From) {
		return problem.FailAt(problem.TypeRefused, "", string(w.Key), fmt.Sprintf("%s is inside %s, so %s cannot move there", w.Key, w.From, w.From))
	}
	body, there, folder, err := c.s.look(c.ctx, w.From)
	if err != nil {
		return err
	}
	if !there {
		return problem.FailAt(problem.TypeRefused, store.ReasonChanged, string(w.From), fmt.Sprintf("%s is not there, so it is not moved", w.From))
	}
	if _, taken, _, err := c.s.look(c.ctx, w.Key); err != nil || taken {
		if taken {
			return problem.FailAt(problem.TypeRefused, store.ReasonChanged, string(w.Key), fmt.Sprintf("%s is there already, so %s is not moved onto it", w.Key, w.From))
		}
		return err
	}
	if err := w.Want.Check(w.From, there, folder, body); err != nil {
		return err
	}
	if err := c.noFileAbove(w.Key); err != nil {
		return err
	}
	if !folder {
		var t thing
		if err := c.s.things().FindOne(c.ctx, bson.D{{Key: "scope", Value: c.s.name}, {Key: "key", Value: string(w.From)}}).Decode(&t); err != nil {
			return wrap(string(w.From)+" cannot be read", err)
		}
		if err := c.keep(w.Key, body, t.Exec); err != nil {
			return err
		}
		return c.drop(w.From)
	}
	inside, err := c.s.under(c.ctx, w.From)
	if err != nil {
		return err
	}
	for _, t := range inside {
		if err := c.keep(w.Key+store.Key(t.Key[len(w.From):]), t.Body, t.Exec); err != nil {
			return err
		}
	}
	if _, err := c.s.things().DeleteMany(c.ctx, c.s.inside(w.From)); err != nil {
		return wrap(string(w.From)+" cannot be removed", err)
	}
	for _, t := range inside {
		c.end(store.Key(t.Key), nil)
	}
	return c.step()
}

// noFileAbove refuses as changed a key whose folder is a file.
func (c *commit) noFileAbove(k store.Key) error {
	for p := path.Dir(string(k)); p != "."; p = path.Dir(p) {
		if _, there, err := c.s.file(c.ctx, store.Key(p)); err != nil || there {
			if there {
				return problem.FailAt(problem.TypeRefused, store.ReasonChanged, p, fmt.Sprintf("%s is a file, so nothing is written inside it", p))
			}
			return err
		}
	}
	return nil
}

// readBack checks the transaction holds each key as its last write left it, before it is committed.
func (c *commit) readBack() error {
	for _, k := range c.order {
		want := c.ends[k]
		body, there, err := c.s.file(c.ctx, k)
		if err != nil {
			return err
		}
		if there != (want != nil) || there && !bytes.Equal(body, *want) {
			return problem.FailAt(problem.TypeFailed, queue.ReasonNotReadBack, string(k), fmt.Sprintf("%s was written but could not be read back as written", k))
		}
	}
	return nil
}

// within says whether k is at or inside at.
func within(k, at store.Key) bool {
	return k == at || len(k) > len(at) && k[:len(at)] == at && k[len(at)] == '/'
}
