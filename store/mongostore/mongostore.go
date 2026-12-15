// Package mongostore is the store-mongodb feature: an adapter of mankit's storage port (ADR-S22) that keeps every scope in a MongoDB replica set instead of files, each change made all or nothing in one MongoDB transaction.
// It is an enterprise feature (ADR-E9): not attached, or off before a scope is kept there, the scope stays in files; on, a scope it cannot open is refused;
// closed, a scope the replica set holds is still read there and every write refused, naming the feature (store.Opener). It never falls back to files.
// An app that does not import it links none of the driver. The app attaches it with mongostore.Attach(list, mongostore.Config{URL: ...}).
//
// The URL names a replica set, such as mongodb://127.0.0.1:27017/naywee?replicaSet=rs0, with the database in its path (DefaultDatabase when none).
// A transaction needs a replica set; a single node is enough (mongod --replSet rs0, then rs.initiate()), and a lone server is refused as ReasonNoReplicaSet.
// The URL and its password never reach a message or a log: they show as [REDACTED].
//
// A scope is named by its folder's path. Its turns are still taken in that folder's .queue on each machine; across machines the transaction keeps a change whole.
// A process killed half way leaves nothing, as its transaction never commits; the server holds it open until transactionLifetimeLimitSeconds (60 by default),
// so the next change to the same things waits that long, trying again. A file is at most MongoDB's 16 MB document.
package mongostore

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

// Config says where the connection string is found.
type Config struct {
	URL func() string // the app reads Key in G-STACK-19's order: its flag, its variable, its config file
}

// Attach puts the MongoDB adapter on the app's feature list, which must hold Feature; the store then keeps every scope it opens in MongoDB while the feature is on.
func Attach(list *features.List, cfg Config) error {
	if list == nil {
		return errors.New("mongostore: needs the app's feature list")
	}
	if cfg.URL == nil {
		return errors.New("mongostore: needs Config.URL, which reads " + Key)
	}
	if err := list.Attach(Feature.ID, &opener{url: cfg.URL}); err != nil {
		return fmt.Errorf("mongostore: %w", err)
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
		return false, fail(s.hide, "", "MongoDB cannot be reached", err)
	}
	return true, nil
}

// connect is the scope at on the replica set raw names, its database the one in raw's path; it asks the server nothing yet.
func connect(raw string, at store.Place) (*scope, error) {
	hide := secrets(raw)
	cs, err := connstring.ParseAndValidate(raw)
	if err != nil {
		return nil, fail(hide, "", Key+" is no MongoDB connection string", err)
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
		return nil, fail(hide, "", "MongoDB cannot be reached", err)
	}
	return &scope{client: client, db: client.Database(db), name: at.Root, hide: hide}, nil
}

// ready refuses a server that is not the primary of a replica set and, with index, makes the index every scope's reads and writes go through.
func (s *scope) ready(index bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), openWait)
	defer cancel()
	var hello struct {
		SetName string `bson:"setName"`
	}
	if err := s.db.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
		return fail(s.hide, "", "MongoDB cannot be reached", err)
	}
	if hello.SetName == "" {
		return problem.FailAt(problem.TypeFailed, ReasonNoReplicaSet, "", "the MongoDB server is no replica set, so a change cannot be made all or nothing; start it with --replSet, a single node is enough")
	}
	if !index {
		return nil
	}
	_, err := s.things().Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "scope", Value: 1}, {Key: "key", Value: 1}}, Options: options.Index().SetUnique(true)})
	if err != nil {
		return fail(s.hide, "", "the index of the things cannot be made", err)
	}
	return nil
}

// ReasonNoReplicaSet is the reason a server that has no transactions is refused, with the type failed.
const ReasonNoReplicaSet = "no_replica_set"

// secrets are the parts of the connection string that never reach a message or a log: the string itself and its password.
func secrets(raw string) []string {
	out := []string{raw}
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			out = append(out, pw, url.QueryEscape(pw), url.PathEscape(pw))
		}
	}
	return out
}

// fail is the failure what, with err's words and none of the secrets in them.
func fail(hide []string, key store.Key, what string, err error) error {
	var p *problem.Problem
	if errors.As(err, &p) {
		return err
	}
	msg := err.Error()
	for _, h := range hide {
		if h != "" {
			msg = strings.ReplaceAll(msg, h, "[REDACTED]")
		}
	}
	return problem.FailAt(problem.TypeFailed, "", string(key), what+": "+msg)
}
