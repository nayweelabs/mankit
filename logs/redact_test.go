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

// A record with no secret is written as it was.
func TestARecordWithNoSecretIsAsItWas(t *testing.T) {
	var b bytes.Buffer
	logs.New(&b, "shop", "1.0.0").Info("serving on 127.0.0.1:7480", "addr", "127.0.0.1:7480", "items", map[string]int{"a": 1})
	attrs := records(t, &b)[0]["attributes"].(map[string]any)
	if attrs["addr"] != "127.0.0.1:7480" || attrs["items"].(map[string]any)["a"] != float64(1) {
		t.Errorf("attributes %v", attrs)
	}
}
