package logs_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// No record holds a secret, in its body, its attributes or what the telemetry handler gets: a known value, a secret attribute, a credential header, a bearer token or a URL's password.
func TestNoRecordHoldsASecret(t *testing.T) {
	token := "tok-invented-logs-0040"
	redact.Keep(token)
	secrets := []string{token, "pw-invented-0041", "tok-invented-0042", "ses-invented-0043", "pw-invented-0044", "tok-invented-0045", "tok-invented-0046", "LIC-INVENTED-LOGS-0047"}
	t.Setenv("NW_LICENSE_KEY", "LIC-INVENTED-LOGS-0047")
	var b, sent bytes.Buffer
	l := logs.New(&b, "shop", "1.0.0", slog.NewJSONHandler(&sent, nil))
	l.With("password", "pw-invented-0041").Warn("token "+token+" refused for LIC-INVENTED-LOGS-0047",
		"api.token", "tok-invented-0042",
		"Cookie", "ses-invented-0043",
		"url", "https://ann:pw-invented-0044@shop.example/items",
		"err", errors.New("Bearer tok-invented-0045 refused"),
		"problem", problem.Fail(problem.TypeRefused, "", "the token "+token+" is not this server's"),
		"request", http.Header{"Authorization": {"Bearer tok-invented-0046"}, "Accept": {"text/html"}})
	for _, out := range []string{b.String(), sent.String()} {
		for _, s := range secrets {
			if strings.Contains(out, s) {
				t.Errorf("%s is in the record:\n%s", s, out)
			}
		}
	}
	r := records(t, &b)[0]
	attrs := r["attributes"].(map[string]any)
	if r["body"] != "token [redacted] refused for [redacted]" || attrs["url"] != "https://shop.example/items" || attrs["password"] != redact.Redacted {
		t.Errorf("record %v", r)
	}
	p, _ := json.Marshal(attrs["problem"])
	var shaped problem.Problem
	if json.Unmarshal(p, &shaped) != nil || shaped.Type != problem.TypeRefused || shaped.Detail != "the token [redacted] is not this server's" {
		t.Errorf("the Problem keeps its shape without the token: %s", p)
	}
	if h, _ := attrs["request"].(map[string]any); h["Accept"].([]any)[0] != "text/html" {
		t.Errorf("a header that is no credential stays: %v", attrs["request"])
	}
}

// A group under a secret's key is hidden whole, whatever its own keys are named.
func TestAGroupUnderASecretKeyIsHiddenWhole(t *testing.T) {
	var b bytes.Buffer
	logs.New(&b, "shop", "1.0.0").Info("signed in", slog.Group("auth", "value", "tok-invented-0048", "user", "ann"))
	if strings.Contains(b.String(), "invented") {
		t.Fatalf("the group's value is in the record:\n%s", &b)
	}
	if attrs := records(t, &b)[0]["attributes"].(map[string]any); attrs["auth"] != redact.Redacted {
		t.Errorf("attributes %v", attrs)
	}
}

// A logger given a group under a secret key (WithGroup) hides everything under it whole, the record's attributes and what it was given after.
func TestALoggersGroupUnderASecretKeyIsHiddenWhole(t *testing.T) {
	var b bytes.Buffer
	logs.New(&b, "shop", "1.0.0").With("shop", "lamps").WithGroup("auth").With("user", "ann").Info("signed in", "value", "tok-invented-0049")
	if strings.Contains(b.String(), "invented") || strings.Contains(b.String(), "ann") {
		t.Fatalf("the group's values are in the record:\n%s", &b)
	}
	if attrs := records(t, &b)[0]["attributes"].(map[string]any); attrs["auth"] != redact.Redacted || attrs["shop"] != "lamps" {
		t.Errorf("attributes %v", attrs)
	}
}

// A bare key under a group or an object that is no harmless one is hidden: slog.Group("api", "key", …), WithGroup("api") and a map under api; under store it stays.
func TestABareKeyUnderASecretsParentIsHidden(t *testing.T) {
	var b bytes.Buffer
	l := logs.New(&b, "shop", "1.0.0")
	l.Info("call", slog.Group("api", "key", "k-invented-0063"), slog.Group("store", "key", "lamps"))
	l.WithGroup("stripe").Info("call", "key", "k-invented-0064")
	l.Info("call", "api", map[string]any{"key": "k-invented-0065"})
	l.Info("call", slog.Group("api", slog.Group("", "key", "k-invented-0066")))
	if strings.Contains(b.String(), "invented") {
		t.Fatalf("a key under api is in the record:\n%s", &b)
	}
	if !strings.Contains(b.String(), "lamps") {
		t.Errorf("the key under store is hidden:\n%s", &b)
	}
}

// A record with no secret is written as it was.
func TestARecordWithNoSecretIsAsItWas(t *testing.T) {
	var b bytes.Buffer
	logs.New(&b, "shop", "1.0.0").Info("serving on 127.0.0.1:7480", "addr", "127.0.0.1:7480", "items", map[string]int{"a": 1})
	attrs := records(t, &b)[0]["attributes"].(map[string]any)
	if attrs["addr"] != "127.0.0.1:7480" || attrs["items"].(map[string]any)["a"] != float64(1) {
		t.Errorf("attributes %v", attrs)
	}
}

// login is an invented app's value an app might log whole: JSON leaves its password out, but a handler that prints it its own way would not.
type login struct {
	User     string `json:"user"`
	Password string `json:"-"`
	session  string
}

// What a handler gets of a value is its scrubbed JSON, never the value: a field JSON leaves out, an unexported one and raw bytes holding a secret reach no handler.
func TestAValueReachesNoHandlerAsItself(t *testing.T) {
	token := "tok-invented-bytes-0080"
	redact.Keep(token)
	var b, sent bytes.Buffer
	logs.New(&b, "shop", "1.0.0", slog.NewTextHandler(&sent, nil)).Info("signed in",
		"login", login{User: "ann", Password: "pw-invented-0081", session: "ses-invented-0082"},
		"raw", []byte("Authorization: Bearer "+token))
	for _, out := range []string{b.String(), sent.String()} {
		for _, s := range []string{token, "pw-invented-0081", "ses-invented-0082"} {
			if strings.Contains(out, s) {
				t.Errorf("%s is in the record:\n%s", s, out)
			}
		}
	}
	if !strings.Contains(sent.String(), "ann") {
		t.Errorf("what is no secret stays:\n%s", sent.String())
	}
}

// A secret known only after a logger was given it (With) is still taken out of what it was given.
func TestASecretKnownLaterIsTakenOutOfWhatALoggerWasGiven(t *testing.T) {
	late := "tok-invented-late-0083"
	var b, sent bytes.Buffer
	l := logs.New(&b, "shop", "1.0.0", slog.NewJSONHandler(&sent, nil)).With("note", "opened with "+late).WithGroup("http")
	redact.Keep(late)
	l.Info("served", "status", 200)
	for _, out := range []string{b.String(), sent.String()} {
		if strings.Contains(out, late) || !strings.Contains(out, "opened with [redacted]") {
			t.Errorf("want the note without the late secret:\n%s", out)
		}
	}
	if attrs := records(t, &b)[0]["attributes"].(map[string]any); attrs["http.status"] != float64(200) {
		t.Errorf("the group still holds what comes after it: %v", attrs)
	}
}

// A credential header in the middle of a text loses its value, and the text after it stays.
func TestAHeaderInTheMiddleOfATextLosesItsValue(t *testing.T) {
	var b bytes.Buffer
	logs.New(&b, "shop", "1.0.0").Warn("the request had Authorization: Basic YW5uOnB3LWludmVudGVk and X-Api-Key: key-invented-0084 and Cookie: sid=ses-invented-0085; theme=dark then failed")
	body := records(t, &b)[0]["body"].(string)
	for _, s := range []string{"YW5uOnB3LWludmVudGVk", "key-invented-0084", "ses-invented-0085"} {
		if strings.Contains(body, s) {
			t.Errorf("%s is in %q", s, body)
		}
	}
	if !strings.HasSuffix(body, " then failed") || !strings.Contains(body, "X-Api-Key: [redacted]") {
		t.Errorf("body %q", body)
	}
}
