package mongodb_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/store"
	"go.naywee.com/mankit/v5/store/mongodb"
)

var ctx = context.Background()

// app is an app whose feature list holds store-mongodb, switched on or off and closed further by closers, with url as its connection string.
func app(t testing.TB, url string, off bool, closers ...features.Closer) store.App {
	t.Helper()
	list := features.New([]features.Feature{mongodb.Feature}, features.Store{
		Off:  func() ([]string, error) { return map[bool][]string{true: {mongodb.Feature.ID}}[off], nil },
		Keep: func(string, bool) error { return nil },
	}, closers...).WithLookup(func(name string) bool { return name == mongodb.Key && url != "" })
	if err := mongodb.Attach(list, func() string { return url }); err != nil {
		t.Fatal(err)
	}
	return store.App{ID: "mongotest", Version: "1.0.0", Features: list, Log: io.Discard}
}

// served opens root as a served scope whose turns are kept in queue, as one machine keeps them: two machines sharing a database each have their own.
func served(t testing.TB, a store.App, root, queue string) (*store.Scope, error) {
	t.Helper()
	s, err := store.Served(a, root, func(thing store.Key) string {
		if thing == "" {
			return filepath.Join(queue, "root")
		}
		return filepath.Join(queue, "thing", string(thing))
	})
	if err == nil {
		t.Cleanup(func() { s.Close() })
	}
	return s, err
}

func mustServe(t testing.TB, a store.App, root, queue string) *store.Scope {
	t.Helper()
	s, err := served(t, a, root, queue)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func key(t testing.TB, s string) store.Key {
	t.Helper()
	k, err := store.ParseKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func reason(err error) string {
	var p *problem.Problem
	if errors.As(err, &p) {
		return p.Reason
	}
	return ""
}

// put writes body at k in the turn of k's thing.
func put(s *store.Scope, k store.Key, body string, w store.Want) error {
	thing, _, _ := strings.Cut(string(k), "/")
	return s.Change(ctx, store.Key(thing), "put "+string(k), func(tx store.Tx) error { return tx.Put(k, []byte(body), w) })
}

func state(t testing.TB, s *store.Scope) map[string]string {
	t.Helper()
	keys, err := s.List("")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, k := range keys {
		item, there, err := s.Get(k)
		if err != nil || !there {
			t.Fatalf("Get(%s) = %v, %v", k, there, err)
		}
		out[string(k)] = string(item.Body)
	}
	return out
}

func TestOffWithAServerNotReachedNeverFallsBackToFiles(t *testing.T) {
	dir := t.TempDir()
	_, err := served(t, app(t, "mongodb://127.0.0.1:1/?replicaSet=rs0&serverSelectionTimeoutMS=300", true), dir, filepath.Join(dir, ".queue"))
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeFailed {
		t.Fatalf("off, a server not reached: %v, want failed", err)
	}
}

// On without its URL, the scope is refused, naming the value, and never falls back to files.
func TestOnWithoutItsURLIsRefused(t *testing.T) {
	dir := t.TempDir()
	_, err := served(t, app(t, "", false), dir, filepath.Join(dir, ".queue"))
	var nv *features.NeedsValues
	if !errors.As(err, &nv) || nv.ID != mongodb.Feature.ID {
		t.Fatalf("on without its URL: %v, want NeedsValues of %s", err, mongodb.Feature.ID)
	}
}

// A server that cannot be reached refuses the scope, and the password in the URL is in no word of it.
func TestAServerNotReachedIsRefusedWithoutTheSecret(t *testing.T) {
	const secret = "not-a-real-pw-81"
	dir := t.TempDir()
	url := "mongodb://someone:" + secret + "@127.0.0.1:1/shop?replicaSet=rs0&serverSelectionTimeoutMS=300&connectTimeoutMS=300"
	_, err := served(t, app(t, url, false), dir, filepath.Join(dir, ".queue"))
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeFailed {
		t.Fatalf("a server not reached: %v, want failed", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(p.Detail, secret) {
		t.Fatalf("the refusal holds the password: %v", err)
	}
	if !strings.Contains(p.Detail, "someone:xxxxx@127.0.0.1:1/shop") {
		t.Fatalf("the refusal does not name the replica set: %v", err)
	}
	_, err = served(t, app(t, "postgres://someone:"+secret+"@x/y", false), dir, filepath.Join(dir, ".queue"))
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("a URL that is not MongoDB's: %v, want refused without the password", err)
	}
}

func TestTheSettingIsSecret(t *testing.T) {
	const password = "not-a-real-pw-82"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(mongodb.Key+": mongodb://someone:"+password+"@db/shop?replicaSet=rs0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err := settings.Load(path, []settings.Key{mongodb.Setting})
	if err != nil || len(rows) != 1 || !rows[0].Set || strings.Contains(rows[0].Value, password) {
		t.Fatalf("config lists %+v, %v; want %s set and its value hidden", rows, err, mongodb.Key)
	}
}
