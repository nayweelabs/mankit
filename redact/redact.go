// Package redact is the one list of rules that keeps secrets out of what mankit writes: the --diagnose report, every log record and every event.
// A name holding a strong secret word anywhere (password, passwd, passphrase, secret, credential, pwd, apikey, privatekey, accesskey, secretkey, sshkey, signingkey, encryptionkey, token with no letter after it)
// or a weak one as a whole word (pass, auth, authorization, cookie, dsn; key last after another word, as apiKey; session before id) marks its value secret, in a name=value pair in a text too (Name);
// a credential header or a bearer token is one whatever it is called;
// so are a URL's user and password; and a value known to be secret (Keep), such as the server's token, a license key or a secret setting, is taken out of any text that holds it.
package redact

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// Redacted stands in for a value left out.
const Redacted = "[redacted]"

// The secret words, the one list of them that the name rule and the name=value rule read.
var (
	// strongWords mark a name secret anywhere in it, inside another word too, as dbpassword or clientsecret; so does token where no letter follows it, as accesstoken, but not tokens or tokenizer.
	strongWords = []string{"password", "passwd", "passphrase", "secret", "credential", "pwd", "apikey", "privatekey", "accesskey", "secretkey", "sshkey", "signingkey", "encryptionkey"}
	// weakWords mark a name secret only as a whole word of it, as basicAuth but not author; key and session count only as Name says.
	weakWords = []string{"pass", "auth", "authorization", "authorisation", "cookie", "dsn", "sessionid"}
)

// harmlessParents are the parents a bare key is no secret under, as store.key or a store change's keys list; under any other, as api.key or a group named stripe, it is one.
var harmlessParents = []string{"store", "settings", "config", "sort", "public", "primary", "map", "cache", "keys"}

// strong is a strong word in a lowercase name.
var strong = regexp.MustCompile(strings.Join(strongWords, "|") + `|token($|[^a-z])`)

// wordStart is where a camelCase name starts a word: a capital after a small letter or digit, or the last capital of a run before a small letter, as APIKey's K.
var wordStart = regexp.MustCompile(`([a-z0-9])([A-Z])|([A-Z])([A-Z][a-z])`)

// words is name in lowercase words, split at camelCase and at every character that is no letter or digit, such as _ - . and a space.
func words(name string) []string {
	name = wordStart.ReplaceAllString(name, "${1}${3} ${2}${4}")
	return strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Name says whether name marks its value secret: a strong word anywhere in it; or by its whole words, a weak word, key as the last word of a dotted part after another, as apiKey, but not publicKey,
// a bare key part under a parent part that is no harmless one, as api.key but not store.key, or session before id.
// So author, passed, tokens, tokenCount, a bare key or keys, store.key, keyId and publicKey are no secret, and dbpassword, githubToken, x-api-key, api.key, client_secret and Authorization are.
func Name(name string) bool {
	if strong.MatchString(strings.ToLower(name)) {
		return true
	}
	parts := strings.Split(name, ".")
	for j, part := range parts {
		w := words(part)
		for i, word := range w {
			switch {
			case slices.Contains(weakWords, word):
				return true
			case word == "key" && len(w) == 1 && j > 0 && !slices.Contains(harmlessParents, strings.ToLower(parts[j-1])):
				return true
			case word == "key" && i > 0 && i == len(w)-1 && w[i-1] != "public":
				return true
			case word == "session" && i+1 < len(w) && w[i+1] == "id":
				return true
			}
		}
	}
	return false
}

// Rule is Name's rule in words a person reads, built from the same lists, so what a report says it hides is what Name hides.
func Rule() string {
	return strings.Join(strongWords, ", ") + " or token anywhere (not tokens); " +
		strings.Join(weakWords, ", ") + " or session-id as a word; " +
		"key as the last word after another (api-key, not public-key) or under a parent other than " + strings.Join(harmlessParents, ", ") + " (api.key, not store.key)"
}

// Key says whether a log attribute or data key named name, under parent, the group or object it is in or "" at the top, is never written:
// a secret Name, such as a credential header's, Cookie or X-Api-Key, read as parent.name, so a bare key under api is one.
func Key(parent, name string) bool {
	if parent != "" {
		name = parent + "." + name
	}
	return Name(name)
}

// SafeVariable says whether an NW_ variable's value is written as it is: only NW_ACTOR and the _DEBUG, _THEME and _BACKGROUND ones whose name is no secret.
func SafeVariable(name string) bool {
	if Name(name) {
		return false
	}
	return name == "NW_ACTOR" || strings.HasSuffix(name, "_DEBUG") || strings.HasSuffix(name, "_THEME") || strings.HasSuffix(name, "_BACKGROUND")
}

// urlUser is the user and password of a URL, after its scheme: its userinfo (RFC 3986), up to the last @ before the host, as a password may hold an @ written as it is.
// It stops at a character no URL holds unescaped ("<>\^`{|} and space), so a URL in JSON or in angle brackets does not run into the text after it, as an e-mail address there.
var urlUser = regexp.MustCompile("([a-zA-Z][a-zA-Z0-9+.-]*://)([^/?#\\s\"<>\\\\^`{|}]+)@")

// WithoutUser is s with the user and password of every URL in it taken out, and what it took out.
func WithoutUser(s string) (string, []string) {
	var taken []string
	for _, m := range urlUser.FindAllStringSubmatch(s, -1) {
		taken = append(taken, m[2])
	}
	return urlUser.ReplaceAllString(s, "$1"), taken
}

// authValue is a value that carries a credential whatever it is named: an Authorization or Cookie header, a header named like X-Api-Token, apikey, Client-Secret or Set-Cookie, or a bearer token.
var authValue = regexp.MustCompile(`(?i)^\s*([a-z0-9-]*(authorization|token|key|secret|cookie)\s*:|bearer\s)`)

// bearer is a bearer token, the word in any case.
var bearer = regexp.MustCompile(`(?i)^\s*bearer\s+(\S+)`)

// Credential is v when it carries a credential, with its token part alone, the text after the colon or after Bearer, so an error that quotes only the token is scrubbed too; nil when it carries none.
func Credential(v string) []string {
	if !authValue.MatchString(v) {
		return nil
	}
	out := []string{v}
	rest := v
	if _, after, ok := strings.Cut(v, ":"); ok {
		rest = strings.TrimSpace(after)
		out = append(out, rest)
	}
	if m := bearer.FindStringSubmatch(rest); m != nil {
		out = append(out, m[1])
	}
	return out
}

// minSecret is the shortest value taken out of the middle of other text: a shorter one would match ordinary words, so it is taken out only where a text is it whole.
const minSecret = 4

// Values are values known to be secret, taken out of every text Text is given.
type Values struct {
	list []string // longest first, so a value inside another is not taken out of it first
	// Short is how a text is also written before values are looked for, such as the home folder as ~; each value is then looked for as Short writes it too. Nil leaves both as they are.
	Short func(string) string
}

// Add keeps each value not already kept; an empty one is no secret.
func (v *Values) Add(values ...string) {
	for _, s := range values {
		if s == "" || slices.Contains(v.list, s) {
			continue
		}
		i, _ := slices.BinarySearchFunc(v.list, s, func(a, b string) int { return len(b) - len(a) })
		v.list = slices.Insert(v.list, i, s)
	}
}

// List is every value kept.
func (v Values) List() []string { return slices.Clone(v.list) }

// Text is s with every value kept written as Redacted.
func (v Values) Text(s string) string {
	short := v.Short
	if short == nil {
		short = func(s string) string { return s }
	}
	// Short first, so a value that holds a path does not hide the paths around it.
	s = short(s)
	for _, val := range v.list {
		if len(val) < minSecret {
			if s == val || s == short(val) {
				return Redacted
			}
			continue
		}
		s = outsideRedacted(s, val)
		if sv := short(val); sv != val && len(sv) >= minSecret {
			s = outsideRedacted(s, sv)
		}
	}
	return s
}

// outsideRedacted is s with val written as Redacted, but not inside a Redacted already there when val is part of it, such as "dact":
// the text it stood for is gone, so nothing is hidden less, and a Redacted is never written into another, so Text, run again, changes nothing.
func outsideRedacted(s, val string) string {
	if !strings.Contains(Redacted, val) {
		return strings.ReplaceAll(s, val, Redacted)
	}
	parts := strings.Split(s, Redacted)
	for i := range parts {
		parts[i] = strings.ReplaceAll(parts[i], val, Redacted)
	}
	return strings.Join(parts, Redacted)
}

// known is every value this process knows to be secret, for the logs and the events.
var known struct {
	mu sync.RWMutex
	v  Values
}

// Keep makes each value known to be secret, so String takes it out of every log record and event from now on: the server's token as it is read, a secret setting's value, a secret argument.
func Keep(values ...string) {
	known.mu.Lock()
	defer known.mu.Unlock()
	known.v.Add(values...)
}

// LicenseVariable is the variable that may hold the license key.
const LicenseVariable = "NW_LICENSE_KEY"

// License keeps the license key LicenseVariable holds.
func License() { Keep(os.Getenv(LicenseVariable)) }

// headerIn is a credential header anywhere in a text, such as Authorization, Cookie or X-Api-Key, its name and colon in the first group and its value after: a scheme and its token, or a cookie's pairs.
var headerIn = regexp.MustCompile(`(?i)\b([a-z0-9-]*(?:authorization|token|key|secret|cookie)\s*:\s*)(?:(?:bearer|basic|digest|negotiate|token)\s+)?[^\s"',;]+(?:;\s*[^\s"',;=]+=[^\s"',;]+)*`)

// headerWords are what every credential header's name holds; a text without one of them is not read for headerIn.
var headerWords = []string{"authorization", "token", "key", "secret", "cookie"}

// pairIn is a name=value pair anywhere in a text, as in a query (?token=x) or a DSN (password = 'a b'): the ? or & of a query before it, the name, the = with the spaces around it, and the value, quoted, a quote after a backslash in it too, or up to a space or separator; Name then decides.
var pairIn = regexp.MustCompile(`([?&]?)([A-Za-z][A-Za-z0-9_.-]*)(\s*=\s*)("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s&"',;]+)`)

// bearerIn is a bearer token anywhere in a text, up to a space, quote or separator.
var bearerIn = regexp.MustCompile(`(?i)\b(bearer)\s+[^\s"',;]+`)

// maxPasses is the most passes String makes over a text before it hides it whole.
const maxPasses = 8

// String is s with every known value (Keep), the value of every credential header, of every name=value pair whose name is secret and every bearer token written as Redacted,
// and a URL's user and password taken out: what a log record or an event may hold.
// Its result, given to it again, comes back unchanged (String(String(s)) == String(s)), so a text redacted twice, as an event's data is when it is logged, is no longer than once:
// a pass can bring a secret to light that it did not hide, as "bearer x =token=a" whose bearer step leaves token=a a pair of its own, so String passes again until a pass changes nothing.
// A pass writes Redacted in place of what it hides, or takes a URL's user out, and never writes into a Redacted already there (a known value that is part of it, as "dact", is left there),
// so it never shows what an earlier one hid. A text that still changes after maxPasses, such as a long chain of pairs each hiding the next, is Redacted whole, which a pass leaves as it is.
func String(s string) string {
	for range maxPasses {
		next := once(s)
		if next == s {
			return s
		}
		s = next
	}
	return Redacted
}

// once is one pass of String's rules over s.
func once(s string) string {
	known.mu.RLock()
	s = known.v.Text(s)
	known.mu.RUnlock()
	// Go's regexps read a long text slowly, such as an event's large data, so each runs only where it may match.
	if strings.Contains(s, "://") {
		s, _ = WithoutUser(s)
	}
	lower := strings.ToLower(s)
	if strings.Contains(s, ":") && slices.ContainsFunc(headerWords, func(w string) bool { return strings.Contains(lower, w) }) {
		s = headerIn.ReplaceAllString(s, "${1}"+Redacted)
	}
	if strings.Contains(s, "=") && slices.ContainsFunc(slices.Concat(strongWords, weakWords, []string{"token", "key", "session"}), func(w string) bool { return strings.Contains(lower, w) }) {
		s = pairIn.ReplaceAllStringFunc(s, func(pair string) string {
			m := pairIn.FindStringSubmatch(pair)
			// A query's bare key, as ?key=, is an API key.
			if !Name(m[2]) && (m[1] == "" || !strings.EqualFold(m[2], "key")) {
				return pair
			}
			value := Redacted
			if q := m[4][0]; q == '"' || q == '\'' {
				value = string(q) + Redacted + string(q)
			}
			return m[1] + m[2] + m[3] + value
		})
	}
	if !strings.Contains(lower, "bearer") {
		return s
	}
	return bearerIn.ReplaceAllString(s, "$1 "+Redacted)
}

// JSON is raw with String applied to every string in it, the keys of objects left as they are; byKey also hides the whole value of a key that is secret (Key) under the object's own key.
// raw comes back as it is when nothing in it is secret, and when it is no JSON.
func JSON(raw []byte, byKey bool) []byte { return scrubJSON(raw, byKey, "") }

// JSONIn is JSON(raw, true) for raw that is the value of the key parent, so a bare key in it is read under parent, as a log attribute's value is.
func JSONIn(parent string, raw []byte) []byte { return scrubJSON(raw, true, parent) }

func scrubJSON(raw []byte, byKey bool, top string) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if dec.Decode(&tree) != nil {
		return raw
	}
	changed := false
	var walk func(parent string, v any) any
	walk = func(parent string, v any) any {
		switch v := v.(type) {
		case string:
			if s := String(v); s != v {
				changed = true
				return s
			}
		case []any:
			for i := range v {
				v[i] = walk(parent, v[i])
			}
		case map[string]any:
			for k := range v {
				if byKey && Key(parent, k) {
					v[k], changed = Redacted, true
					continue
				}
				v[k] = walk(k, v[k])
			}
		}
		return v
	}
	tree = walk(top, tree)
	if !changed {
		return raw
	}
	out, err := json.Marshal(tree)
	if err != nil {
		return raw
	}
	return out
}
