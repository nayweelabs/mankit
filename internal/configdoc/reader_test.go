package configdoc

import (
	"encoding/json"
	"reflect"
	"testing"

	"go.naywee.com/contracts/v2"
)

// The shortest file of each kind mankit reads besides its config, as contracts mankit/v7 says: none has a default yet, so each reads through the shared reader as it is written, the same as before.
var shortest = map[string]string{
	"mankit/v7/server.schema.json":        `{"apiVersion":"naywee/mankit/server/v2","kind":"Server","metadata":{"app":"acme","addr":"127.0.0.1:4000","pid":42},"spec":{"startedAt":"2026-12-29T10:00:00Z","version":"1.0.0","detached":false}}`,
	"mankit/v7/store-changes.schema.json": `{"apiVersion":"naywee/mankit/changes/v1","kind":"StoreChanges","spec":{"changes":[]}}`,
	"mankit/v7/license-file.schema.json":  `{"apiVersion":"naywee/mankit/license/v4","kind":"License","metadata":{"id":"lic-1"},"spec":{"payload":"eyJ9","signature":"` + sig + `"}}`,
	"mankit/v7/log-record.schema.json":    `{"timestamp":"2026-12-29T10:00:00Z","severityText":"INFO","severityNumber":9,"body":"started","resource":{"service.name":"acme","service.version":"1.0.0"}}`,
}

// sig is a signature of the form a license file holds, 86 base64 characters and ==.
const sig = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="

func TestTheShortestFileOfEachKindReadsAsWritten(t *testing.T) {
	for schema, file := range shortest {
		if err := contracts.Validate(schema, []byte(file)); err != nil {
			t.Fatalf("%s: the shortest file does not meet it: %v", schema, err)
		}
		var got, want any
		if err := json.Unmarshal(Fill(schema, []byte(file)), &got); err != nil {
			t.Fatalf("%s: %v", schema, err)
		}
		_ = json.Unmarshal([]byte(file), &want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: reads as %v, want %v", schema, got, want)
		}
	}
}

func TestAFileTheReaderCannotReadIsGivenAsItIs(t *testing.T) {
	for _, data := range []string{"not json", `{"a":1} {"b":2}`, ""} {
		if got := string(Fill("mankit/v7/server.schema.json", []byte(data))); got != data {
			t.Errorf("%q: given as %q", data, got)
		}
	}
}

// A log record reads as written, byte for byte: its schema gives no default, so Fill gives it as it is, without the reader.
func TestALogRecordReadsAsWritten(t *testing.T) {
	const record = `{"timestamp":"2026-12-29T10:00:00Z", "severityText":"INFO","severityNumber":9,"body":"started","resource":{"service.name":"acme","service.version":"1.0.0"},"attributes":{"note":null}}`
	if got := string(Fill("mankit/v7/log-record.schema.json", []byte(record))); got != record {
		t.Fatalf("reads as %s", got)
	}
}
