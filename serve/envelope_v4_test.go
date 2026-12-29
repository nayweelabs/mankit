package serve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	contracts "go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	featurescli "go.naywee.com/mankit/v5/features/cli"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/licenses"
	licensescli "go.naywee.com/mankit/v5/licenses/cli"
	"go.naywee.com/mankit/v5/prefs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	settingscli "go.naywee.com/mankit/v5/settings/cli"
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

// On a contract on envelope/v4, mankit's own answers stay as contracts gives them for designer/app/v8 (contracts.DesignerSchema), on envelope/v3:
// ConfigList, FeatureList, LicenseShow and LocationList from their real routes, CommandList from serve's, Help and ServerList from the CLI;
// and so do the version answer (version/v2) and a change waiting for a yes (question/v2).
func TestEnvelopeV4LeavesMankitsOwnAnswersOnEnvelopeV3(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	config := filepath.Join(t.TempDir(), "app", "config.yaml")
	door := settings.Door{Path: func() string { return config }, Keys: settings.Keys("app", settings.Key{Name: "token", Secret: true})}
	all := []features.Feature{{ID: "edit", Title: "Change a design", Covers: "apply and edit"}}
	none := func() ([]string, error) { return nil, nil }
	list := features.New(all, features.Store{Off: none, On: none, Keep: func(string, bool) error { return nil }})
	checker, err := licensescli.Checker(onV4, licenses.Trust{})
	if err != nil {
		t.Fatal(err)
	}
	routes := append(settingscli.Routes(door), featurescli.Routes(onV4, list)...)
	routes = append(routes, licensescli.Routes(checker, list)...)
	routes = append(routes, prefs.Routes(prefs.Options{App: onV4, Config: func() string { return config }, Types: []ask.Type{ask.Edit}, Asker: prefs.Asker{Config: func() string { return config }}})...)
	h, err := serveHandler(t, onV4, serve.Site{Name: "shop", Routes: routes}, nil)
	if err != nil {
		t.Fatal(err)
	}
	asked := map[string]string{serve.ContractHeader: "v8"}
	bodies := map[string][]byte{}
	for kind, path := range map[string]string{"ConfigList": settingscli.ValuesPath, "FeatureList": featurescli.Path, "LicenseShow": licensescli.Path, "LocationList": prefs.LocationPath, "CommandList": serve.CommandsPath} {
		w := call(t, h, "GET", path, "", asked)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s on contract v8: status %d\n%s", path, w.Code, w.Body)
		}
		bodies[kind] = w.Body.Bytes()
	}
	// server list --check <address> of a server that does not answer says so in a Problem, so one of mankit's own answers carries one.
	for kind, args := range map[string][]string{"Help": {"help"}, "ServerList": {"server", "list", "--check", "127.0.0.1:1"}} {
		r := &cobra.Command{Use: onV4.Command, SilenceUsage: true, SilenceErrors: true}
		cmds, err := onV4.Commands(func(*cobra.Command) (serve.Site, error) { return site(nil), nil }, func(*cobra.Command, ask.Action) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		r.AddCommand(cmds...)
		helpout.Apply(r, helpout.Info{What: "a test app", Answer: func(c *cobra.Command) helpout.Answerer { return onV4.Printer(c) }})
		var out bytes.Buffer
		r.SetOut(&out)
		r.SetErr(&out)
		r.SetArgs(append(args, "-o", "json", "--contract", "v8"))
		if code, err := helpout.Execute(context.Background(), r); (code != 0 || err != nil) && kind == "Help" {
			t.Fatalf("%v on contract v8: code %d, %v\n%s", args, code, err, out.String())
		}
		bodies[kind] = out.Bytes()
	}
	for kind, body := range bodies {
		schema := contracts.DesignerSchema("v8", kind)
		if kind == "CommandList" {
			// contracts names CommandList's file commands, not command-list, so DesignerSchema does not find it; v8 gives mankit/v4's.
			schema = "mankit/v4/commands.schema.json"
		}
		if err := contracts.Validate(schema, body); err != nil {
			t.Errorf("%s on contract v8: not %s: %v\n%s", kind, schema, err, body)
		}
		var e struct {
			Errors []json.RawMessage `json:"errors"`
		}
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatal(err)
		}
		if kind == "ServerList" && len(e.Errors) == 0 {
			t.Errorf("ServerList of a server that does not answer carries no Problem:\n%s", body)
		}
		for _, p := range e.Errors {
			if err := contracts.Validate("problem/v2/problem.schema.json", p); err != nil {
				t.Errorf("%s on contract v8: a Problem is not problem/v2: %v\n%s", kind, err, p)
			}
		}
	}
	if body := call(t, h, "GET", "/api/version", "", asked).Body.Bytes(); contracts.Validate("version/v2/version.schema.json", body) != nil {
		t.Errorf("the version answer on contract v8 is not version/v2:\n%s", body)
	}
	g, err := serveHandler(t, onV4, site(nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if body := call(t, g, "DELETE", "/api/greeting", "", asked).Body.Bytes(); contracts.Validate("question/v2/question.schema.json", body) != nil {
		t.Errorf("the question on contract v8 is not question/v2:\n%s", body)
	}
}
