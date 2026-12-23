package serve_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// carried is a library answering in its own form inside the product store, as rule-kit does.
var carried = serve.App{ID: "shop", Version: "1.0.0", Carrier: "store", Contracts: []serve.Contract{{Version: "v1", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}

// printed is what p's command writes with the flags given, read back as a map whether it is JSON or YAML.
func printed(t *testing.T, app serve.App, flags map[string]string, do func(serve.Printer, io.Writer) error) (map[string]any, error) {
	t.Helper()
	c := &cobra.Command{Use: "rule"}
	p := app.Printer(c)
	for k, v := range flags {
		if err := c.Flags().Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	err := do(p, &out)
	if out.Len() == 0 {
		return nil, err
	}
	var doc map[string]any
	if uerr := yaml.Unmarshal(out.Bytes(), &doc); uerr != nil {
		t.Fatalf("not JSON or YAML: %v\n%s", uerr, out.String())
	}
	return doc, err
}

func source(doc map[string]any) map[string]any { s, _ := doc["source"].(map[string]any); return s }

// A carried app answers with its carrier as source.app, in JSON and YAML, its own form in apiVersion; an app with no carrier keeps its own ID.
func TestACarriedAppAnswersWithItsCarrierAsSource(t *testing.T) {
	for _, o := range []string{"json", "yaml"} {
		doc, err := printed(t, carried, map[string]string{"output": o}, func(p serve.Printer, w io.Writer) error {
			return p.Print(w, "store", "RuleList", []string{}, func(io.Writer) {})
		})
		if err != nil {
			t.Fatalf("-o %s: %v", o, err)
		}
		if s := source(doc); s["app"] != "store" || s["name"] != "store" || s["version"] != "1.0.0" || s["contract"] != "v1" {
			t.Errorf("-o %s: source %v, want app and name store, version 1.0.0, contract v1", o, s)
		}
		if doc["apiVersion"] != "naywee/shop/app/v1" {
			t.Errorf("-o %s: apiVersion %v, want the carried app's own naywee/shop/app/v1", o, doc["apiVersion"])
		}
	}
	own := carried
	own.Carrier = ""
	raw, err := json.Marshal(own.Answer("", "v1", "RuleList", nil))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if s := source(doc); s["app"] != "shop" {
		t.Errorf("no carrier: source.app %v, want shop", s["app"])
	}
}

// Fail writes kind Error with every problem of a problem.Problems, in the contract asked; a contract the app does not answer is refused before anything is written, and a table gives err back.
func TestPrinterFailWritesTheErrorEnvelope(t *testing.T) {
	many := problem.Problems{problem.Fail(problem.TypeRefused, "a", "first"), problem.Fail(problem.TypeRefused, "b", "second")}
	for _, o := range []string{"json", "yaml"} {
		doc, err := printed(t, carried, map[string]string{"output": o, "contract": "v1"}, func(p serve.Printer, w io.Writer) error {
			return p.Fail(w, "store", many)
		})
		if err != nil {
			t.Fatalf("-o %s: %v", o, err)
		}
		if errs, _ := doc["errors"].([]any); doc["kind"] != "Error" || len(errs) != 2 || source(doc)["app"] != "store" {
			t.Errorf("-o %s: kind %v, %d errors, source %v; want Error, 2, store", o, doc["kind"], len(errs), source(doc))
		}
	}
	doc, err := printed(t, carried, map[string]string{"output": "json", "contract": "v9"}, func(p serve.Printer, w io.Writer) error {
		return p.Fail(w, "store", many)
	})
	if err == nil || doc != nil || !strings.Contains(err.Error(), "v9") {
		t.Errorf("--contract v9: %v, wrote %v; want the contract refused and nothing written", err, doc)
	}
	_, err = printed(t, carried, nil, func(p serve.Printer, w io.Writer) error { return p.Fail(w, "store", many) })
	if !errors.As(err, new(problem.Problems)) {
		t.Errorf("table: %v, want err given back", err)
	}
}
