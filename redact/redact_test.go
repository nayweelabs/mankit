package redact_test

import (
	"testing"

	"go.naywee.com/mankit/v5/redact"
)

// A name marks its value secret when it holds a secret word, or key as a word of its own; a word that only ends in key, such as hotkey, does not.
func TestNameMatchesKeyOnlyAsAWord(t *testing.T) {
	for name, want := range map[string]bool{
		"key": true, "api-key": true, "apikey": true, "apiKey": true, "API_KEY": true, "NW_LICENSE_KEY": true, "ssh_keys": true, "private-key": true,
		"sync-token": true, "client-secret": true, "password": true, "auth": true,
		"hotkey": false, "keymap": false, "monkey": false, "theme": false, "listen.addr": false,
	} {
		if got := redact.Name(name); got != want {
			t.Errorf("Name(%q) = %v, want %v", name, got, want)
		}
	}
}
