package serve_test

import (
	"encoding/json"
	"testing"

	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// onV4 is designer answering v7 on envelope/v3 with mankit/v5, and v8 on envelope/v4, as Designer moves with designer/app/v8.
var onV4 = serve.App{ID: "designer", Command: "nw-designer", Version: "12.0.0", Contracts: []serve.Contract{{Version: "v7", Org: "naywee", Envelope: "v3", Mankit: "v5"}, {Version: "v8", Org: "naywee", Envelope: "v4"}}, Addr: "127.0.0.1:0"}

// A contract on envelope/v4 answers the app's own answers there, each Problem as problem/v3, from HTTP and the CLI alike; the v3 contract before it keeps envelope/v3 and problem/v2.
func TestEnvelopeV4AnswersEachProblemAsProblemV3(t *testing.T) {
	h, err := serveHandler(t, onV4, site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	for contract, want := range map[string]struct{ envelope, problem string }{
		"v7": {"envelope/v3/envelope.schema.json", "problem/v2/problem.schema.json"},
		"v8": {"envelope/v4/envelope.schema.json", "problem/v3/problem.schema.json"},
	} {
		cli, err := json.Marshal(onV4.Failure("shop", contract, problem.Fail(problem.TypeNotFound, "", "nothing here")))
		if err != nil {
			t.Fatal(err)
		}
		bodies := map[string][]byte{"CLI failure": cli}
		for _, c := range []struct{ method, target string }{{"GET", "/api/greeting"}, {"DELETE", "/api/greeting?confirm=yes"}, {"GET", "/api/nothing"}} {
			bodies[c.method+" "+c.target] = call(t, h, c.method, c.target, "", map[string]string{serve.ContractHeader: contract}).Body.Bytes()
		}
		for door, body := range bodies {
			if err := contracts.Validate(want.envelope, body); err != nil {
				t.Errorf("contract %s, %s: not %s: %v\n%s", contract, door, want.envelope, err, body)
			}
			var e struct {
				Errors []json.RawMessage `json:"errors"`
			}
			if err := json.Unmarshal(body, &e); err != nil {
				t.Fatal(err)
			}
			for _, p := range e.Errors {
				if err := contracts.Validate(want.problem, p); err != nil {
					t.Errorf("contract %s, %s: a Problem is not %s: %v\n%s", contract, door, want.problem, err, p)
				}
			}
		}
	}
}

// On a contract on envelope/v4, mankit's own answers stay as contracts gives them, on envelope/v3 with each Problem problem/v2: ConfigList in mankit/v6, the rest in mankit/v5;
// and so do the version answer (version/v2) and a change waiting for a yes (question/v2).
func TestEnvelopeV4LeavesMankitsOwnAnswersOnEnvelopeV3(t *testing.T) {
	for _, kind := range []string{"ConfigList", "FeatureList", "LicenseShow", "LocationList"} {
		e := onV4.Answer("shop", "v8", kind, []string{})
		e.Errors = []problem.Problem{{APIVersion: problem.APIVersion, Kind: problem.Kind, Type: problem.TypeFailed, Detail: "one row could not be read"}}
		body, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if err := contracts.Validate("envelope/v3/envelope.schema.json", body); err != nil {
			t.Errorf("%s on contract v8: not envelope/v3: %v\n%s", kind, err, body)
		}
	}
	h, err := serveHandler(t, onV4, site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	asked := map[string]string{serve.ContractHeader: "v8"}
	if body := call(t, h, "GET", "/api/version", "", asked).Body.Bytes(); contracts.Validate("version/v2/version.schema.json", body) != nil {
		t.Errorf("the version answer on contract v8 is not version/v2:\n%s", body)
	}
	if body := call(t, h, "DELETE", "/api/greeting", "", asked).Body.Bytes(); contracts.Validate("question/v2/question.schema.json", body) != nil {
		t.Errorf("the question on contract v8 is not question/v2:\n%s", body)
	}
}
