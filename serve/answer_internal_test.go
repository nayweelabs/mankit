package serve

import (
	"encoding/json"
	"testing"

	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/problem"
)

// Every envelope serve says it writes has its branch in MarshalJSON and meets its contracts schema, so envelopes and the writer cannot drift apart.
func TestEveryEnvelopeHasItsWriter(t *testing.T) {
	for _, form := range envelopes {
		a := App{ID: "designer", Version: "5.0.0", Contracts: []Contract{{Version: "v1", Org: "elderlygate", Envelope: form}}}
		for _, e := range []Envelope{a.Answer("shop", "v1", "Greeting", map[string]string{"text": "hello"}), a.Failure("shop", "v1", problem.Fail(problem.TypeNotFound, "", "nothing here"))} {
			body, err := json.Marshal(e)
			if err != nil {
				t.Fatalf("envelope %s: %v", form, err)
			}
			if err := contracts.Validate("envelope/"+form+"/envelope.schema.json", body); err != nil {
				t.Fatalf("envelope %s: not envelope/%s: %v\n%s", form, form, err, body)
			}
		}
	}
	if _, err := json.Marshal(Envelope{form: "v9"}); err == nil {
		t.Fatal("an envelope with no writer was written")
	}
}

// On a contract on envelope/v4, each of mankit's own answers is written on envelope/v3, CommandList too, and the app's own answer on envelope/v4:
// the chosen envelope is checked, as an answer with no Problem has the same bytes on both.
func TestEnvelopeV4ChoosesEnvelopeV3ForMankitsOwnAnswers(t *testing.T) {
	a := App{ID: "designer", Version: "12.0.0", Contracts: []Contract{{Version: "v8", Org: "naywee", Envelope: "v4"}}}
	for kind, want := range map[string]string{
		"ConfigList": "v3", "FeatureList": "v3", "LicenseShow": "v3", "LocationList": "v3", "Help": "v3", ServerListKind: "v3", CommandsKind: "v3",
		VersionKind: "v3", QuestionKind: "v3", "Greeting": "v4",
	} {
		if got := a.Answer("shop", "v8", kind, map[string]string{}).form; got != want {
			t.Errorf("%s on contract v8: written on envelope/%s, want envelope/%s", kind, got, want)
		}
	}
}

// On a contract in mankit/v7, mankit's own answers are v7's, on envelope/v4, CommandList too: a newer set wins over mankitFiles' mankit/v4 file.
func TestMankitV7AnswersOnEnvelopeV4(t *testing.T) {
	a := App{ID: "designer", Version: "12.0.0", Contracts: []Contract{{Version: "v8", Org: "naywee", Envelope: "v4", Mankit: "v7"}}}
	if err := a.check(); err != nil {
		t.Fatalf("a contract in mankit/v7 on envelope/v4 is refused: %v", err)
	}
	for kind, want := range map[string]string{
		"ConfigList": "v4", "FeatureList": "v4", "LicenseShow": "v4", "LocationList": "v4", "Help": "v4", ServerListKind: "v4", CommandsKind: "v4",
		VersionKind: "v3", QuestionKind: "v3", "Greeting": "v4",
	} {
		if got := a.Answer("shop", "v8", kind, map[string]string{}).form; got != want {
			t.Errorf("%s on mankit/v7: written on envelope/%s, want envelope/%s", kind, got, want)
		}
	}
}
