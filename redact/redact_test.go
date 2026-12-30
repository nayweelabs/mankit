package redact_test

import (
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/redact"
)

// A name marks its value secret by a strong word anywhere in it, as dbpassword, or a weak one as a whole word, camelCase and joined by _ - . or a space alike: these are hidden.
func TestNameHidesTheSecretWords(t *testing.T) {
	for _, name := range []string{
		"password", "db_passwd", "DB_PWD", "pass", "ssh-passphrase", "client_secret", "client-secret", "keywordSecret",
		"token", "githubToken", "sync-token", "api.token", "hotkey-token", "auth", "basicAuth", "Authorization", "authorisation",
		"credential", "credentials", "Cookie", "Set-Cookie", "sessionCookie", "DATABASE_DSN", "apikey", "apiKey", "APIKey",
		"api-key", "API_KEY", "x-api-key", "X-Api-Key", "NW_LICENSE_KEY", "signingKey", "privateKey", "private_key", "sessionKey",
		"keymap_key", "sessionId", "session_id", "sessionID", "sessionid", "sessionToken",
		"dbpassword", "PGPASSWORD", "Password1", "apitoken", "accesstoken", "authtoken", "GITHUB_TOKEN", "bypass_token", "clientsecret",
		"secretkey", "privatekey", "sshkey", "encryptionkey", "mysqlpwd", "X-Auth-Token", "secretary",
	} {
		if !redact.Name(name) {
			t.Errorf("Name(%q) = false, want hidden", name)
		}
	}
}

// Words that only hold a weak secret word, a token count, a bare key and a public key are shown.
func TestNameShowsWhatIsNoSecret(t *testing.T) {
	for _, name := range []string{
		"author", "passed", "bypass", "tokens", "key", "keys", "Key", "keyId", "key_id", "publicKey", "public-key", "store.key",
		"license", "certExpiry", "cert", "isPrivate", "private", "session", "sessions", "hotkey", "keymap", "keyboard", "monkey",
		"keyword", "theme", "listen.addr", "input_tokens", "tokenizer", "tokenCount", "passthrough",
	} {
		if redact.Name(name) {
			t.Errorf("Name(%q) = true, want shown", name)
		}
	}
}

// Key is the same rule for an attribute or a data key, under its parent, a group or an object's key: a bare key under a parent that is no harmless one is secret.
func TestKeyIsNameUnderItsParent(t *testing.T) {
	for _, c := range []struct {
		parent, name string
		want         bool
	}{
		{"", "Cookie", true}, {"request", "X-Api-Key", true}, {"", "author", false}, {"", "keys", false}, {"", "key", false},
		{"api", "key", true}, {"stripe", "key", true}, {"store", "key", false}, {"settings", "key", false}, {"cache", "key", false},
		{"api", "keyId", false}, {"auth", "user", true},
	} {
		if got := redact.Key(c.parent, c.name); got != c.want {
			t.Errorf("Key(%q, %q) = %v, want %v", c.parent, c.name, got, c.want)
		}
	}
}

// A dotted name's bare key is secret under a parent that is no harmless one.
func TestNameHidesADottedKeyUnderAnyParentButAHarmlessOne(t *testing.T) {
	for name, want := range map[string]bool{"api.key": true, "stripe.key": true, "a.b.key": true, "store.key": false, "settings.key": false, "sort.key": false, "map.key": false, "keys.key": false} {
		if got := redact.Name(name); got != want {
			t.Errorf("Name(%q) = %v, want %v", name, got, want)
		}
	}
}

// JSON hides a bare key under an object whose key is no harmless one; a store change's keys list, which the events page shows, stays.
func TestJSONHidesAKeyUnderItsParent(t *testing.T) {
	in := `{"api":{"key":"k-invented-0060"},"store":{"key":"lamps"},"keys":[{"key":"card-1"}],"key":"b"}`
	if got := string(redact.JSON([]byte(in), true)); got != `{"api":{"key":"[redacted]"},"key":"b","keys":[{"key":"card-1"}],"store":{"key":"lamps"}}` {
		t.Errorf("JSON = %s", got)
	}
}

// secretPairs are texts holding name=value pairs and what String writes of each.
var secretPairs = map[string]string{
	"GET /items?token=tok-invented-0050&page=2":                                   "GET /items?token=[redacted]&page=2",
	"host=db.example user=ann password=pw-invented-0051 sslmode=verify":           "host=db.example user=ann password=[redacted] sslmode=verify",
	"host=db.example password = pw-invented-0054 port=5432":                       "host=db.example password = [redacted] port=5432",
	`host=db.example password="pw invented 0055" port=5432`:                       `host=db.example password="[redacted]" port=5432`,
	"host=db.example password='pw invented 0056' port=5432":                       "host=db.example password='[redacted]' port=5432",
	"dial failed: api_key=k-invented-0052, sessionId=s-invented-0053":             "dial failed: api_key=[redacted], sessionId=[redacted]",
	`password="a\"b c" port=5432`:                                                 `password="[redacted]" port=5432`,
	`password='a\'b c' port=5432`:                                                 `password='[redacted]' port=5432`,
	"GET /maps?key=k-invented-0061&zoom=3":                                        "GET /maps?key=[redacted]&zoom=3",
	"GET /maps?zoom=3&key=k-invented-0062":                                        "GET /maps?zoom=3&key=[redacted]",
	"PGPASSWORD=pw-invented-0057 psql":                                            "PGPASSWORD=[redacted] psql",
	"accesstoken=t-invented-0058":                                                 "accesstoken=[redacted]",
	"hotkey=ctrl+k theme=dark page=2 author=ann tokens=3 key=b publicKey=ssh-pub": "hotkey=ctrl+k theme=dark page=2 author=ann tokens=3 key=b publicKey=ssh-pub",
}

// A name=value pair whose name is secret, in a query or a DSN, loses its value, quoted or not and with spaces around the =; any other pair stays.
func TestStringTakesOutASecretPair(t *testing.T) {
	for in, want := range secretPairs {
		if got := redact.String(in); got != want {
			t.Errorf("String(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

// String gives its own result back unchanged, so a text redacted twice, as an event's data is when it is logged, is no longer than once;
// "bearer x =token=a;" is the text whose bearer step once left token=a a pair a second pass hid.
func TestStringTwiceChangesNothing(t *testing.T) {
	ins := []string{"bearer x =token=a;", strings.Repeat("bearer x =token=a;", 3)}
	for in := range secretPairs {
		ins = append(ins, in)
	}
	for _, in := range ins {
		once := redact.String(in)
		if twice := redact.String(once); twice != once {
			t.Errorf("String(%q)\n once  %q\n twice %q", in, once, twice)
		}
	}
	if got := redact.String("bearer x =token=a;"); got != "bearer [redacted] =token=[redacted];" {
		t.Errorf("String = %q, want the bearer token and the token pair hidden", got)
	}
}

// JSON and JSONIn each give their own result back unchanged too, as they apply String.
func TestJSONTwiceChangesNothing(t *testing.T) {
	in := []byte(`{"text":"bearer x =token=a;","api":{"key":"k-invented-0063"},"key":"b","list":["a=1","password=pw-invented-0064"]}`)
	once := redact.JSON(in, true)
	if twice := redact.JSON(once, true); string(twice) != string(once) {
		t.Errorf("JSON\n once  %s\n twice %s", once, twice)
	}
	onceIn := redact.JSONIn("data", in)
	if twice := redact.JSONIn("data", onceIn); string(twice) != string(onceIn) {
		t.Errorf("JSONIn\n once  %s\n twice %s", onceIn, twice)
	}
	if want := `{"api":{"key":"[redacted]"},"key":"b","list":["a=1","password=[redacted]"],"text":"bearer [redacted] =token=[redacted];"}`; string(once) != want {
		t.Errorf("JSON = %s\nwant %s", once, want)
	}
}

// Rule says in words what Name hides: every word it names, and the parents a bare key is no secret under.
func TestRuleNamesWhatNameHides(t *testing.T) {
	rule := redact.Rule()
	for _, word := range []string{"password", "encryptionkey", "token", "authorization", "authorisation", "cookie", "dsn", "sessionid", "session-id", "api-key", "api.key, not store.key", "settings"} {
		if !strings.Contains(rule, word) {
			t.Errorf("the rule %q leaves out %q", rule, word)
		}
	}
	for _, name := range []string{"authorization", "api.key", "apiKey", "session-id"} {
		if !redact.Name(name) {
			t.Errorf("the rule says %q is hidden, Name shows it", name)
		}
	}
}

// A URL's userinfo runs to the last @ before its host (RFC 3986), so a password with many @ in it is taken out in one pass, and the host and what follows are kept.
func TestStringTakesOutAUserinfoWithManyAts(t *testing.T) {
	in := "dial postgres://u-invented:" + strings.Repeat("p@", 10) + "w@db.invented:5432/shop?sslmode=off now"
	if got, want := redact.String(in), "dial postgres://db.invented:5432/shop?sslmode=off now"; got != want {
		t.Errorf("String(%q)\n got %q\nwant %q", in, got, want)
	}
	// A URL followed by an @ further on loses its host and the text up to that @: String errs towards hiding too much, and nothing before the @ is left.
	for in, want := range map[string]string{
		`<https://h.invented>,a@b.invented`:                  `<https://b.invented`,
		`{"url":"https://h.invented","mail":"a@b.invented"}`: `{"url":"https://b.invented"}`,
	} {
		got := redact.String(in)
		if got != want || strings.Contains(got, "a@b") || strings.Contains(got, "pass") {
			t.Errorf("String(%q)\n got %q\nwant %q", in, got, want)
		}
	}
	// A password holding a character no URL holds unescaped is taken out with its user all the same.
	for _, c := range []string{`"`, `{`, `}`, `|`, `\`, `<`, `>`, `^`, "`"} {
		in := "postgres://u-invented:p" + c + "w-invented@db.invented/shop"
		got := redact.String(in)
		if got != "postgres://db.invented/shop" || strings.Contains(got, "u-invented") || strings.Contains(got, "w-invented") {
			t.Errorf("String(%q)\n got %q\nwant postgres://db.invented/shop", in, got)
		}
	}
}

// A known value that is part of Redacted is hidden where the text holds it, and not inside the Redacted String wrote, so the rest of the text is kept and a second pass changes nothing.
func TestStringKeepsAValueInsideRedactedApart(t *testing.T) {
	redact.Keep("edact")
	in := "password=pw-invented-0065 then edact"
	once := redact.String(in)
	if want := "password=[redacted] then [redacted]"; once != want {
		t.Errorf("String(%q)\n got %q\nwant %q", in, once, want)
	}
	if twice := redact.String(once); twice != once {
		t.Errorf("String twice\n once  %q\n twice %q", once, twice)
	}
}
