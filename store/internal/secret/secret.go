// Package secret keeps a password out of a message: the one home of how a store adapter shows a database URL and the driver's words about it.
package secret

import (
	"net/url"
	"strings"
)

// Redacted is the URL as it may be shown or logged: its password, in the user part or in a password= option, replaced; a URL that cannot be read shows as its scheme only.
func Redacted(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "(a URL that cannot be read)"
	}
	if q := u.Query(); q.Has("password") {
		q.Set("password", "xxxxx")
		u.RawQuery = q.Encode()
	}
	return u.Redacted()
}

// Hide is text with every form of raw's password replaced, so a driver that repeats it says nothing secret.
func Hide(text, raw string) string {
	for _, p := range passwords(raw) {
		if p != "" {
			text = strings.ReplaceAll(text, p, "xxxxx")
		}
	}
	return text
}

// passwords are raw's password as written and as decoded, from the user part and a password= option; none when raw cannot be read, so the whole of raw is hidden instead.
func passwords(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return []string{raw}
	}
	var out []string
	if p, ok := u.User.Password(); ok {
		out = append(out, p, url.UserPassword("", p).String()[1:])
	}
	if p := u.Query().Get("password"); p != "" {
		out = append(out, p, url.QueryEscape(p))
	}
	return out
}
