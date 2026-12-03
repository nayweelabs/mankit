package serve_test

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	contracts "go.naywee.com/contracts/v2"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/serve"
)

// Each contract an app answers names its own apiVersion, so a released v1 keeps the old word while v2 takes naywee (CT-RULE-1), from the CLI and from HTTP alike.
func TestEachContractAnswersWithItsOwnAPIVersion(t *testing.T) {
	forms := listedForms(t)
	h := movedHandler(t)
	for contract, want := range map[string]struct{ apiVersion, schema string }{
		"v1": {"elderlygate/designer/app/v1", "envelope/v1/envelope.schema.json"},
		"v2": {"naywee/designer/app/v2", "envelope/v2/envelope.schema.json"},
	} {
		if got := moved.APIVersion(contract); got != want.apiVersion {
			t.Errorf("APIVersion(%s) = %q, want %q", contract, got, want.apiVersion)
		}
		cli, err := json.Marshal(moved.Answer("shop", contract, "Greeting", map[string]string{"text": "hello"}))
		if err != nil {
			t.Fatal(err)
		}
		http := call(t, h, "GET", "/api/greeting", "", map[string]string{serve.ContractHeader: contract}).Body.Bytes()
		for door, body := range map[string][]byte{"CLI": cli, "HTTP": http} {
			var e struct {
				APIVersion string `json:"apiVersion"`
			}
			if err := json.Unmarshal(body, &e); err != nil || e.APIVersion != want.apiVersion {
				t.Errorf("%s answer in %s has apiVersion %q, want %q: %v\n%s", door, contract, e.APIVersion, want.apiVersion, err, body)
			}
			if err := contracts.Validate(want.schema, body); err != nil {
				t.Errorf("%s answer in %s: not %s: %v\n%s", door, contract, want.schema, err, body)
			}
		}
		if !forms[want.apiVersion] {
			t.Errorf("%s is not a form contracts apiversion/v2 lists", want.apiVersion)
		}
	}
}

// An answer in a contract the app lists none for, as one made outside Handler, starts with naywee, the word of every new form.
func TestAnUnlistedContractAnswersAsNaywee(t *testing.T) {
	if got := moved.APIVersion("v9"); got != "naywee/designer/app/v9" {
		t.Fatalf("APIVersion(v9) = %q, want naywee/designer/app/v9", got)
	}
}

// A refusal of a contract the app does not answer is in the default contract, with that contract's apiVersion.
func TestAnUnansweredContractIsRefusedInTheDefaultsAPIVersion(t *testing.T) {
	body := call(t, movedHandler(t), "GET", "/api/greeting", "", map[string]string{serve.ContractHeader: "v9"}).Body.Bytes()
	var e struct {
		APIVersion string `json:"apiVersion"`
	}
	if err := json.Unmarshal(body, &e); err != nil || e.APIVersion != "naywee/designer/app/v2" {
		t.Fatalf("apiVersion %q, want naywee/designer/app/v2: %v\n%s", e.APIVersion, err, body)
	}
}

// An app whose contract names no Org prints nothing: Printer refuses it before the command runs and when it prints, and Encode refuses its answer, so no /licenser/app/v2 is ever written.
func TestAContractWithNoOrgIsNeverPrinted(t *testing.T) {
	noOrg := serve.App{ID: "licenser", Version: "2.0.0", Contracts: []serve.Contract{{Version: "v2", Envelope: "v2"}}}
	c := &cobra.Command{Use: "key"}
	p := noOrg.Printer(c)
	if err := c.Flags().Set("output", "json"); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(); err == nil || !strings.Contains(err.Error(), `names the org word ""`) {
		t.Errorf("Check: %v, want the missing org word", err)
	}
	var out bytes.Buffer
	if err := p.Print(&out, "", "KeyList", []string{}, func(io.Writer) {}); err == nil || out.Len() > 0 {
		t.Errorf("Print: %v, wrote %q", err, out.String())
	}
	if err := serve.Encode(&out, noOrg.Answer("", "v2", "KeyList", []string{})); err == nil || out.Len() > 0 {
		t.Errorf("Encode: %v, wrote %q", err, out.String())
	}
	// With its Org, the same app prints its released name.
	noOrg.Contracts[0].Org = "elderlygate"
	if err := p.Check(); err != nil {
		t.Errorf("Check with the Org: %v", err)
	}
}

// An app whose newest contract is on envelope/v3 answers its version, asked in that contract, as version/v2 and a change waiting for a yes as question/v2, both on envelope/v3; asked for a contract before it, version/v1 and question/v1.
func TestEnvelopeV3AnswersVersionAndQuestionInTheirNayweeForms(t *testing.T) {
	v3 := moved
	v3.Contracts = []serve.Contract{{Version: "v1", Org: "elderlygate"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}
	h, err := serveHandler(t, v3, site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	// A probe that names no contract gets the released version/v1, so an outside check never breaks.
	if body := call(t, h, "GET", "/api/version", "", nil).Body.Bytes(); contracts.Validate("version/v1/version.schema.json", body) != nil {
		t.Errorf("the version answer to no contract is not version/v1:\n%s", body)
	}
	for contract, want := range map[string]struct{ version, question string }{
		"v1": {"version/v1/version.schema.json", "question/v1/question.schema.json"},
		"v2": {"version/v2/version.schema.json", "question/v2/question.schema.json"},
	} {
		asked := map[string]string{serve.ContractHeader: contract}
		if body := call(t, h, "GET", "/api/version", "", asked).Body.Bytes(); contracts.Validate(want.version, body) != nil {
			t.Errorf("contract %s: the version answer is not %s:\n%s", contract, want.version, body)
		}
		if body := call(t, h, "DELETE", "/api/greeting", "", asked).Body.Bytes(); contracts.Validate(want.question, body) != nil {
			t.Errorf("contract %s: the question is not %s:\n%s", contract, want.question, body)
		}
	}
}

// listedForms are the current forms contracts apiversion/v2 lists.
func listedForms(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := contracts.FS.ReadFile("apiversion/v2/forms.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Forms []struct {
			New string `yaml:"new"`
		} `yaml:"forms"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, f := range doc.Forms {
		out[f.New] = true
	}
	return out
}

// kanban's first envelope, naywee/kanban/app/v1, is a form contracts lists, so a kanban app on it starts.
func TestKanbansFirstContractStarts(t *testing.T) {
	kanban := serve.App{ID: "kanban", Command: "nw-kanban", Version: "2.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v2"}}, Addr: "127.0.0.1:0"}
	if _, err := serveHandler(t, kanban, site(nil), nil); err != nil {
		t.Fatal(err)
	}
}
