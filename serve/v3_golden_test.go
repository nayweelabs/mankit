package serve_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// A contract on envelope/v3 keeps the bytes it wrote before envelope/v4 came (CT-RULE-1): testdata/v3-golden holds what main (e9a967a) wrote for each answer, a Problem in every one.
func TestAContractOnEnvelopeV3KeepsItsBytes(t *testing.T) {
	app := serve.App{ID: "designer", Version: "12.0.0", Contracts: []serve.Contract{{Version: "v7", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	failed := problem.Fail(problem.TypeFailed, "", "one row could not be read")
	withProblem := func(e serve.Envelope) serve.Envelope { e.Errors = []problem.Problem{*failed}; return e }
	for golden, e := range map[string]serve.Envelope{
		"not_found":          app.Failure("shop", "v7", problem.Fail(problem.TypeNotFound, "", "designer has no GET /api/nothing")),
		"an-answer-failed":   withProblem(app.Answer("shop", "v7", "Greeting", map[string]any{"text": "hello <you> & me"})),
		"config-list-failed": withProblem(app.Answer("shop", "v7", "ConfigList", map[string]any{"file": "config.yaml", "rows": []any{}})),
	} {
		want, err := os.ReadFile(filepath.Join("testdata", "v3-golden", golden+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		if err := serve.Encode(&got, e); err != nil {
			t.Fatal(err)
		}
		if got.String() != string(want) {
			t.Errorf("%s: v3 bytes changed\ngot  %s\nwant %s", golden, got.String(), want)
		}
	}
}
