// Package mongodb is the store-mongodb feature: an adapter of mankit's storage port (ADR-S22) that keeps every scope in a MongoDB replica set instead of files, each change made all or nothing in one MongoDB transaction.
// It is an enterprise feature (ADR-E9): not attached, or off before a scope is kept there, the scope stays in files; on, a scope it cannot open is refused;
// closed, a scope the replica set holds is still read there and every write refused, naming the feature (store.Opener). It never falls back to files.
// An app that does not import it links none of the driver. The app attaches it with mongodb.Attach(list, url), url reading Key.
//
// The URL names a replica set, such as mongodb://127.0.0.1:27017/naywee?replicaSet=rs0, with the database in its path (DefaultDatabase when none).
// A transaction needs a replica set; a single node is enough (mongod --replSet rs0, then rs.initiate()), and a lone server is refused as ReasonNoReplicaSet.
// Its password never reaches a message or a log: a message names the URL with the password as xxxxx (Redacted).
//
// A scope is named by its folder's path. Its turns are still taken in that folder's .queue on each machine; across machines the transaction keeps a change whole.
// A process killed half way leaves nothing, as its transaction never commits; the server holds it open until transactionLifetimeLimitSeconds (60 by default),
// so the next change to the same things waits that long, trying again. A file is at most MongoDB's 16 MB document.
package mongodb

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/mongo/readconcern"
	"go.mongodb.org/mongo-driver/v2/mongo/writeconcern"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/connstring"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/store"
)

// Key is the setting of the connection string, a MongoDB URL naming a replica set and the database in its path; its variable is NW_{PRODUCT}_STORE_MONGODB_URL (G-STACK-20).
const Key = "store.mongodb.url"

// Feature is the store-mongodb feature for the app's list.
var Feature = features.Feature{ID: "store-mongodb", Title: "MongoDB storage", Covers: "every scope kept in a MongoDB replica set instead of files",
	Needs: []features.Value{{Name: Key, Purpose: "the MongoDB connection string of a replica set, with the database in its path, as NW_{PRODUCT}_STORE_MONGODB_URL"}}, Tier: features.Enterprise}

// Setting is Key as the app lists it in its config keys (settings.Keys): secret, since the URL may hold the password, so no listing or answer shows it.
var Setting = settings.Key{Name: Key, Secret: true, Help: "the MongoDB connection string of the replica set the feature store-mongodb keeps the app's scopes in"}

// DefaultDatabase is the database a connection string naming none is given.
const DefaultDatabase = "naywee"

// openWait is how long opening a scope waits for the replica set's primary.
const openWait = 10 * time.Second

// Attach puts the MongoDB adapter on the app's feature list, which must hold Feature; url reads Key as the app finds it. While it is on, the store keeps every scope it opens in MongoDB and never falls back to files.
func Attach(list *features.List, url func() string) error {
	if list == nil || url == nil {
		return errors.New("mongodb: needs the app's feature list and how it reads " + Key)
	}
	if err := list.Attach(Feature.ID, &opener{url: url}); err != nil {
		return fmt.Errorf("mongodb: %w", err)
	}
	return nil
}

type opener struct{ url func() string }

// Open connects one scope to the replica set: refused with a reason of its own when the URL is missing or wrong, the server cannot be reached, or it is no replica set and so has no transactions.
// A closed scope makes nothing, not even the index: Keeps found it there, so its index is there too.
func (o *opener) Open(at store.Place) (store.Backend, error) {
	raw := o.url()
	if raw == "" {
		return nil, &features.NeedsValues{ID: Feature.ID, Missing: Feature.Needs}
	}
	s, err := connect(raw, at)
	if err != nil {
		return nil, err
	}
	if err := s.ready(!at.Closed); err != nil {
		_ = s.Close()
		return nil, err
	}
	return store.KeeperBackend(s), nil
}

// Keeps reports whether the replica set holds at already, as a scope with a revision, so a closed feature still reads it there; without its URL nothing can be found there.
func (o *opener) Keeps(at store.Place) (bool, error) {
	raw := o.url()
	if raw == "" {
		return false, nil
	}
	s, err := connect(raw, at)
	if err != nil {
		return false, err
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	err = s.revisions().FindOne(ctx, bson.D{{Key: "_id", Value: s.name}}).Err()
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, fail(s.raw, "", "MongoDB cannot be reached", err)
	}
	return true, nil
}

// connect is the scope at on the replica set raw names, its database the one in raw's path; it asks the server nothing yet.
func connect(raw string, at store.Place) (*scope, error) {
	cs, err := connstring.ParseAndValidate(raw)
	if err != nil {
		return nil, fail(raw, "", Key+" is no MongoDB connection string", err)
	}
	db := cs.Database
	if db == "" {
		db = DefaultDatabase
	}
	client, err := mongo.Connect(options.Client().ApplyURI(raw).
		SetReadConcern(readconcern.Majority()).
		SetWriteConcern(writeconcern.Majority()).
		SetAppName(at.App.ID))
	if err != nil {
		return nil, fail(raw, "", "MongoDB cannot be reached", err)
	}
	return &scope{client: client, db: client.Database(db), name: at.Root, raw: raw}, nil
}

// ready refuses a server that is not the primary of a replica set and, with index, makes the index every scope's reads and writes go through.
func (s *scope) ready(index bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	var hello struct {
		SetName string `bson:"setName"`
	}
	if err := s.db.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return fail(s.raw, "", "MongoDB cannot be reached", err)
	}
	if hello.SetName == "" {
		return problem.FailAt(problem.TypeFailed, ReasonNoReplicaSet, "", "the MongoDB server is no replica set, so a change cannot be made all or nothing; start it with --replSet, a single node is enough")
	}
	if !index {
		return nil
	}
	_, err := s.things().Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "scope", Value: 1}, {Key: "key", Value: 1}}, Options: options.Index().SetUnique(true)})
	if err != nil {
		return fail(s.raw, "", "the index of the things cannot be made", err)
	}
	return nil
}

// ReasonNoReplicaSet is the reason a server that has no transactions is refused, with the type failed.
const ReasonNoReplicaSet = "no_replica_set"

// fail says what could not be done, naming the replica set without its password and leaving the password out of the driver's words too; a Problem stays as it is.
func fail(raw string, key store.Key, what string, err error) error {
	var p *problem.Problem
	if errors.As(err, &p) {
		return err
	}
	return problem.FailAt(problem.TypeFailed, "", string(key), fmt.Sprintf("%s %s: %s", what, Redacted(raw), hide(err.Error(), raw)))
}

// Redacted is the URL as it may be shown or logged: its password, in the user part or in a password= option, replaced; a URL that cannot be read shows as its scheme only.
func Redacted(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "(a URL that cannot be read)"
	}
	if q := u.Query(); q.Has("password") {
		q.Set("password", "xxxxx")
		u.RawQuery = q.Encode()
	}
	return u.Redacted()
}

// hide is text with every form of raw's password replaced, so a driver that repeats it says nothing secret.
func hide(text, raw string) string {
	for _, p := range passwords(raw) {
		if p != "" {
			text = strings.ReplaceAll(text, p, "xxxxx")
		}
	}
	return text
}

// passwords are raw's password as written and as decoded, from the user part and a password= option; none when raw cannot be read, so the whole of raw is hidden instead.
func passwords(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return []string{raw}
	}
	var out []string
	if p, ok := u.User.Password(); ok {
		out = append(out, p, url.UserPassword("", p).String()[1:])
	}
	if p := u.Query().Get("password"); p != "" {
		out = append(out, p, url.QueryEscape(p))
	}
	return out
}
