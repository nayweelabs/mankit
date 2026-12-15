package mongostore

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"

	"go.naywee.com/mankit/v5/store"
)

// scope is one scope in the replica set as a store.Keeper: a document per file in things, named by the scope's folder and the key.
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

func (s *scope) Body(key store.Key) ([]byte, bool, error) {
	body, there, err := reader{s, context.Background()}.Body(key)
	return body, there, s.fail(key, err)
}

func (s *scope) Keys(prefix store.Key) ([]store.Key, error) {
	keys, err := reader{s, context.Background()}.Keys(prefix)
	return keys, s.fail(prefix, err)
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

// Commit runs fn in one transaction, a snapshot that sees its own writes, committed with the majority's word.
// A write conflict, such as another machine's commit to the scope, is tried again from the start, so the store checks every Want against what is there.
func (s *scope) Commit(ctx context.Context, fn func(store.KeeperTx) error) error {
	sess, err := s.client.StartSession()
	if err != nil {
		return s.fail("", wrap("a session cannot be started", err))
	}
	defer sess.EndSession(context.Background())
	txn := options.Transaction().SetReadConcern(readconcern.Snapshot()).SetWriteConcern(writeconcern.Majority())
	_, err = sess.WithTransaction(ctx, func(ctx context.Context) (any, error) {
		// Counted first, so a second commit to the scope meets this one at once and waits to try again.
		_, err := s.revisions().UpdateOne(ctx, bson.D{{Key: "_id", Value: s.name}}, bson.D{{Key: "$inc", Value: bson.D{{Key: "n", Value: int64(1)}}}}, options.UpdateOne().SetUpsert(true))
		if err != nil {
			return nil, wrap("the scope's revision cannot be counted up", err)
		}
		return nil, fn(tx{reader{s, ctx}})
	}, txn)
	if err != nil {
		return fail(s.hide, "", "MongoDB did not make the change", err)
	}
	return nil
}

// reader reads the scope as ctx sees it, inside a transaction or not.
type reader struct {
	s   *scope
	ctx context.Context
}

// at is the filter of the file at key.
func (r reader) at(key store.Key) bson.D {
	return bson.D{{Key: "scope", Value: r.s.name}, {Key: "key", Value: string(key)}}
}

// within is the filter of every file at or inside key.
func (r reader) within(key store.Key) bson.D {
	return bson.D{{Key: "scope", Value: r.s.name}, {Key: "$or", Value: bson.A{
		bson.D{{Key: "key", Value: string(key)}},
		bson.D{{Key: "key", Value: bson.Regex{Pattern: "^" + regexp.QuoteMeta(string(key)+"/")}}},
	}}}
}

func (r reader) Body(key store.Key) ([]byte, bool, error) {
	var t thing
	err := r.s.things().FindOne(r.ctx, r.at(key)).Decode(&t)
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

func (r reader) Keys(prefix store.Key) ([]store.Key, error) {
	filter := bson.D{{Key: "scope", Value: r.s.name}}
	if prefix != "" {
		filter = r.within(prefix)
	}
	cur, err := r.s.things().Find(r.ctx, filter, options.Find().SetProjection(bson.D{{Key: "key", Value: 1}}))
	if err != nil {
		return nil, wrap("the scope cannot be listed", err)
	}
	var found []thing
	if err := cur.All(r.ctx, &found); err != nil {
		return nil, wrap("the scope cannot be listed", err)
	}
	out := make([]store.Key, len(found))
	for i, t := range found {
		out[i] = store.Key(t.Key)
	}
	return out, nil
}

// tx is a change's transaction.
type tx struct{ reader }

func (t tx) Put(key store.Key, body []byte, exec bool) error {
	if body == nil {
		body = []byte{}
	}
	doc := thing{Scope: t.s.name, Key: string(key), Body: body, Exec: exec}
	if _, err := t.s.things().ReplaceOne(t.ctx, t.at(key), doc, options.Replace().SetUpsert(true)); err != nil {
		return wrap(string(key)+" cannot be written", err)
	}
	return nil
}

func (t tx) Delete(key store.Key) error {
	if _, err := t.s.things().DeleteMany(t.ctx, t.within(key)); err != nil {
		return wrap(string(key)+" cannot be removed", err)
	}
	return nil
}

// Move reads the files at or inside from, removes them, and writes them anew under to, since a document's key cannot be rewritten in place by a pattern.
func (t tx) Move(from, to store.Key) error {
	cur, err := t.s.things().Find(t.ctx, t.within(from))
	if err != nil {
		return wrap(string(from)+" cannot be read", err)
	}
	var moved []thing
	if err := cur.All(t.ctx, &moved); err != nil {
		return wrap(string(from)+" cannot be read", err)
	}
	if err := t.Delete(from); err != nil || len(moved) == 0 {
		return err
	}
	docs := make([]any, len(moved))
	for i, m := range moved {
		m.Key = string(to) + m.Key[len(from):]
		if m.Body == nil {
			m.Body = []byte{}
		}
		docs[i] = m
	}
	if _, err := t.s.things().InsertMany(t.ctx, docs); err != nil {
		return wrap(fmt.Sprintf("%s cannot be moved to %s", from, to), err)
	}
	return nil
}
