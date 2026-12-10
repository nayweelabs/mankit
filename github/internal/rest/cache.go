package rest

import (
	"go.naywee.com/mankit/v5/github/internal/fault"

	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"go.naywee.com/mankit/v5/store"
)

// kept is one API answer kept by its ETag.
type kept struct {
	ETag string          `json:"etag"`
	Body json.RawMessage `json:"body"`
}

// keyOf is where path's answer is kept: its sum, since a path's query holds characters no key step should.
func (c *Client) keyOf(path string) store.Key {
	sum := sha256.Sum256([]byte(path))
	return c.prefix + "/" + store.Key(hex.EncodeToString(sum[:]))
}

// recall is path's kept answer; one that cannot be read is said, never taken as missing.
func (c *Client) recall(path string) (kept, bool, error) {
	key := c.keyOf(path)
	item, ok, err := c.cache.Get(key)
	if err != nil || !ok {
		return kept{}, false, keptErr(err)
	}
	var k kept
	if err := json.Unmarshal(item.Body, &k); err != nil {
		return kept{}, false, &Error{Kind: fault.Kept, Said: fmt.Sprintf("the kept GitHub answer %s cannot be read: %v; %s", key, err, removeIt(key))}
	}
	if k.ETag == "" {
		return kept{}, false, &Error{Kind: fault.Kept, Said: fmt.Sprintf("the kept GitHub answer %s has no ETag; %s", key, removeIt(key))}
	}
	return k, true, nil
}

// removeIt is how a person removes a bad kept answer: it is only a copy, read again from GitHub once gone.
func removeIt(key store.Key) string {
	return fmt.Sprintf("remove the file %s in the app's data folder, and GitHub is asked again", key)
}

func (c *Client) keep(ctx context.Context, path, etag string, body []byte) error {
	b, err := json.Marshal(kept{ETag: etag, Body: body})
	if err != nil {
		return &Error{Kind: fault.Kept, Said: err.Error()}
	}
	key := c.keyOf(path)
	thing, _, _ := strings.Cut(string(key), "/")
	return keptErr(c.cache.Change(ctx, store.Key(thing), "keep a GitHub answer", func(tx store.Tx) error {
		return tx.Put(key, b, store.Anything())
	}))
}

func keptErr(err error) error {
	if err == nil {
		return nil
	}
	return &Error{Kind: fault.Kept, Said: err.Error(), Cause: err}
}
