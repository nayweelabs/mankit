// Package redact is the one list of rules that keeps secrets out of what mankit writes: the --diagnose report, every log record and every event.
// A name holding one of the secret words (token, key, secret, pass, pwd, auth, credential, license, private, session, cookie, dsn, cert) marks its value secret, in a name=value pair in a text too, unless key is only part of a known harmless word such as hotkey; a credential header or a bearer token is one whatever it is called;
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
)

// Redacted stands in for a value left out.
const Redacted = "[redacted]"

// secretWords are the words that mark a name secret, the one list: secretName and pairIn are made from it.
var secretWords = []string{"token", "key", "secret", "pass", "pwd", "auth", "credential", "license", "private", "session", "cookie", "dsn", "cert"}

// secretName is a flag, variable, setting or attribute name whose value is never written, the one home of the rule; settings hides its rows by it too.
var secretName = regexp.MustCompile(`(?i)` + strings.Join(secretWords, "|"))

// harmless is the words that hold key and name no secret; a secret word counts unless it lies wholly inside one, so any other key, such as signingKey or sshkey, still counts: hiding too much is safe, missing a secret is not.
var harmless = regexp.MustCompile(`(?i)hotkeys?|keymaps?|keyboards?|keystrokes?|keybindings?|monkeys?|turkeys?|donkeys?|keywords?`)

// Name says whether name marks its value secret: it holds one of the secret words, outside the harmless words.
// Both are matched on name as it is, so a harmless word never eats a letter of the secret word after it, as keywordSecret's S.
func Name(name string) bool {
	spans := harmless.FindAllStringIndex(name, -1)
	for _, m := range secretName.FindAllStringIndex(name, -1) {
		if !slices.ContainsFunc(spans, func(h []int) bool { return h[0] <= m[0] && m[1] <= h[1] }) {
			return true
		}
	}
	return false
}

// Key says whether a log attribute named name is never written: a secret Name, or a credential header's, such as Cookie, the last of its dotted parts.
func Key(name string) bool {
	last := name[strings.LastIndex(name, ".")+1:]
	return Name(name) || authValue.MatchString(last+":")
}

// SafeVariable says whether an NW_ variable's value is written as it is: only NW_ACTOR and the _DEBUG, _THEME and _BACKGROUND ones whose name is no secret.
func SafeVariable(name string) bool {
	if Name(name) {
		return false
	}
	return name == "NW_ACTOR" || strings.HasSuffix(name, "_DEBUG") || strings.HasSuffix(name, "_THEME") || strings.HasSuffix(name, "_BACKGROUND")
}

// urlUser is the user and password of a URL, after its scheme.
var urlUser = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/?#@\s]+)@`)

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
		s = strings.ReplaceAll(s, val, Redacted)
		if sv := short(val); sv != val && len(sv) >= minSecret {
			s = strings.ReplaceAll(s, sv, Redacted)
		}
	}
	return s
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

// pairIn is a name=value pair anywhere in a text whose name may be secret, as in a query (?token=x) or a DSN (password=x), the name in the first group; Name then decides.
var pairIn = regexp.MustCompile(`(?i)\b([a-z0-9_.-]*(?:` + strings.Join(secretWords, "|") + `)[a-z0-9_.-]*)=[^\s&"',;]+`)

// bearerIn is a bearer token anywhere in a text, up to a space, quote or separator.
var bearerIn = regexp.MustCompile(`(?i)\b(bearer)\s+[^\s"',;]+`)

// String is s with every known value (Keep), a URL's user and password, the value of every credential header, of every name=value pair whose name is secret and every bearer token written as Redacted: what a log record or an event may hold.
func String(s string) string {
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
	if strings.Contains(s, "=") && slices.ContainsFunc(secretWords, func(w string) bool { return strings.Contains(lower, w) }) {
		s = pairIn.ReplaceAllStringFunc(s, func(pair string) string {
			name, _, _ := strings.Cut(pair, "=")
			if !Name(name) {
				return pair
			}
			return name + "=" + Redacted
		})
	}
	if !strings.Contains(lower, "bearer") {
		return s
	}
	return bearerIn.ReplaceAllString(s, "$1 "+Redacted)
}

// JSON is raw with String applied to every string in it, the keys of objects left as they are; byKey also hides the whole value of a key that is secret (Key).
// raw comes back as it is when nothing in it is secret, and when it is no JSON.
func JSON(raw []byte, byKey bool) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if dec.Decode(&tree) != nil {
		return raw
	}
	changed := false
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			if s := String(v); s != v {
				changed = true
				return s
			}
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		case map[string]any:
			for k := range v {
				if byKey && Key(k) {
					v[k], changed = Redacted, true
					continue
				}
				v[k] = walk(v[k])
			}
		}
		return v
	}
	tree = walk(tree)
	if !changed {
		return raw
	}
	out, err := json.Marshal(tree)
	if err != nil {
		return raw
	}
	return out
}
