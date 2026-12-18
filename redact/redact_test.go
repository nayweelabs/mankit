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
