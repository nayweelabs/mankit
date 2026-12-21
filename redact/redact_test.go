package redact_test

import (
	"testing"

	"go.naywee.com/mankit/v5/redact"
)

// A name marks its value secret when it holds a secret word, key anywhere among them, camelCase and joined alike; only the known harmless words that hold key, such as hotkey, do not.
func TestNameMatchesKeyOnlyAsAWord(t *testing.T) {
	for name, want := range map[string]bool{
		"key": true, "api-key": true, "apikey": true, "apiKey": true, "API_KEY": true, "NW_LICENSE_KEY": true, "ssh_keys": true, "private-key": true,
		"signingKey": true, "encryptionKey": true, "masterKey": true, "sshKey": true, "hmacKey": true, "clientKey": true, "sessionKey": true, "sshkey": true, "encryptionkey": true,
		"sync-token": true, "client-secret": true, "password": true, "auth": true, "hotkey-token": true, "keymap_key": true,
		"keywordSecret": true, "hotkeySecret": true, "keymapsecret": true, "monkeySecret": true, "keyboardSecret": true, "keywordsToken": true,
		"hotkey": false, "hotkeys": false, "keymap": false, "keymaps": false, "keyboard": false, "keyboards": false, "keystroke": false, "keystrokes": false,
		"keybinding": false, "keybindings": false, "monkey": false, "monkeys": false, "turkey": false, "donkey": false, "keyword": false, "keywords": false,
		"theme": false, "listen.addr": false,
	} {
		if got := redact.Name(name); got != want {
			t.Errorf("Name(%q) = %v, want %v", name, got, want)
		}
	}
}

// The new secret words mark a name secret too, harmless names as before.
func TestNameHoldsEverySecretWord(t *testing.T) {
	for name, want := range map[string]bool{"db_pwd": true, "privateKeyFile": true, "session_id": true, "Cookie": true, "DATABASE_DSN": true, "client-cert": true, "theme": false, "hotkey": false} {
		if got := redact.Name(name); got != want {
			t.Errorf("Name(%q) = %v, want %v", name, got, want)
		}
	}
}

// A name=value pair whose name is secret, in a query or a DSN, loses its value; any other pair stays.
func TestStringTakesOutASecretPair(t *testing.T) {
	for in, want := range map[string]string{
		"GET /items?token=tok-invented-0050&page=2":                         "GET /items?token=[redacted]&page=2",
		"host=db.example user=ann password=pw-invented-0051 sslmode=verify": "host=db.example user=ann password=[redacted] sslmode=verify",
		"dial failed: api_key=k-invented-0052, sessionId=s-invented-0053":   "dial failed: api_key=[redacted], sessionId=[redacted]",
		"hotkey=ctrl+k theme=dark page=2":                                   "hotkey=ctrl+k theme=dark page=2",
	} {
		if got := redact.String(in); got != want {
			t.Errorf("String(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}
