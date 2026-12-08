package serve

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/internal/forms"
)

// A server list shows its records in the forms its envelope's mankit schemas name: naywee/mankit/server/v2 on envelope/v3 (mankit/v4), the released form before it (mankit/v1), whichever form each record was read in.
func TestAServerListShowsItsRecordsInItsEnvelopesForm(t *testing.T) {
	a := App{ID: "designer", Version: "11.0.0", Contracts: []Contract{{Version: "v1", Org: "elderlygate"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}}
	at := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	list := statuses{}
	for _, form := range []string{forms.ReleasedServer, forms.Server} {
		list = append(list, status{Record: record{APIVersion: form, Kind: recordKind, Metadata: recordMetadata{App: "designer", Addr: "127.0.0.1:7480", PID: 42}, Spec: recordSpec{Version: "11.0.0", StartedAt: at}}})
	}
	for contract, want := range map[string]struct{ form, schema string }{
		"v1": {forms.ReleasedServer, "mankit/v1/server-list.schema.json"},
		"v2": {forms.Server, "mankit/v4/server-list.schema.json"},
	} {
		body, err := json.Marshal(a.Answer("", contract, ServerListKind, list))
		if err != nil {
			t.Fatal(err)
		}
		if err := contracts.Validate(want.schema, body); err != nil {
			t.Errorf("contract %s: not %s: %v\n%s", contract, want.schema, err, body)
		}
		var got struct{ Data []status }
		if err := json.Unmarshal(body, &got); err != nil || len(got.Data) != 2 || got.Data[0].Record.APIVersion != want.form || got.Data[1].Record.APIVersion != want.form {
			t.Errorf("contract %s: records %+v, want each in %s", contract, got.Data, want.form)
		}
	}
	if list[0].Record.APIVersion != forms.ReleasedServer {
		t.Error("the answer changed the records it was given")
	}
}

// On envelope/v3 the version and question answers are version/v2 and question/v2, and a Problem is problem/v2; a contract before it keeps the released forms.
func TestEnvelopeV3AnswersTheNayweeShapes(t *testing.T) {
	a := App{ID: "designer", Version: "11.0.0", Contracts: []Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}}
	for contract, want := range map[string]string{"v1": "problem/v1/problem.schema.json", "v2": "problem/v2/problem.schema.json"} {
		body, err := json.Marshal(a.Failure("", contract, errors.New("it broke")))
		if err != nil {
			t.Fatal(err)
		}
		var e struct{ Errors []json.RawMessage }
		if err := json.Unmarshal(body, &e); err != nil || len(e.Errors) != 1 {
			t.Fatalf("%v\n%s", err, body)
		}
		if err := contracts.Validate(want, e.Errors[0]); err != nil {
			t.Errorf("contract %s: the Problem is not %s: %v\n%s", contract, want, err, e.Errors[0])
		}
	}
}
