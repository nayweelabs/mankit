// Package mongostore is the store-mongodb feature: an adapter of mankit's storage port (ADR-S22) that keeps every scope in a MongoDB replica set instead of files, each change made all or nothing in one MongoDB transaction.
// It is an enterprise feature (ADR-E9): off, or not attached, every scope stays in files; on, a scope it cannot open is refused and never falls back to files.
package mongostore

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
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
	"go.naywee.com/mankit/v5/store"
)

// Variable is where the connection string is found unless Config says otherwise: a MongoDB URL naming a replica set, and the database in its path.
const Variable = "NW_STORE_MONGODB_URL"

// Feature is the store-mongodb feature for the app's list.
var Feature = features.Feature{ID: "store-mongodb", Title: "MongoDB storage", Covers: "every scope kept in a MongoDB replica set instead of files",
	Needs: []features.Value{{Name: Variable, Purpose: "the MongoDB connection string of a replica set, with the database in its path"}}, Tier: features.Enterprise}

// DefaultDatabase is the database a connection string naming none is given.
const DefaultDatabase = "naywee"

// openWait is how long opening a scope waits for the replica set's primary.
const openWait = 10 * time.Second

// Config says where the connection string is found.
type Config struct {
	URL func() string // nil reads Variable
}

// Attach puts the MongoDB adapter on the app's feature list, which must hold Feature; the store then keeps every scope it opens in MongoDB while the feature is on.
func Attach(list *features.List, cfg Config) error {
	if list == nil {
		return errors.New("mongostore: needs the app's feature list")
	}
	if cfg.URL == nil {
		cfg.URL = func() string { return os.Getenv(Variable) }
	}
	if err := list.Attach(Feature.ID, &opener{url: cfg.URL}); err != nil {
		return fmt.Errorf("mongostore: %w", err)
	}
	return nil
}

type opener struct{ url func() string }

// Open connects one scope to the replica set: refused with a reason of its own when the URL is missing or wrong, the server cannot be reached, or it is no replica set and so has no transactions.
func (o *opener) Open(at store.Place) (store.Backend, error) {
	raw := o.url()
	if raw == "" {
		return nil, &features.NeedsValues{ID: Feature.ID, Missing: Feature.Needs}
	}
	hide := secrets(raw)
	cs, err := connstring.ParseAndValidate(raw)
	if err != nil {
		return nil, fail(hide, "", Variable+" is no MongoDB connection string", err)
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
	s := &scope{client: client, db: client.Database(db), name: at.Root, hide: hide}
	if err := s.ready(); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	return s, nil
}

// ready refuses a server that is not the primary of a replica set, and makes the index every scope's reads and writes go through.
func (s *scope) ready() error {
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
