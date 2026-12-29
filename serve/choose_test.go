package serve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/serve"
)

// keepOrTake is a choose question as a migrate asks it.
var keepOrTake = ask.Choice{
	Action:    ask.Action{Type: ask.Settings, What: "serve.port: the default changed from 5173 to 5174"},
	Key:       "serve.port",
	Options:   []ask.Option{{ID: "keep", Label: "Keep 5173"}, {ID: "take", Label: "Take 5174"}},
	Suggested: "take",
}

// onV3 is an app whose newest contract is on envelope/v3, which answers a Question in question/v2.
var onV3 = serve.App{ID: "designer", Command: "e-designer", Version: "6.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate"}, {Version: "v2", Org: "naywee", Envelope: "v3"}}, Addr: "127.0.0.1:0"}

// A route with ChoiceFor answers 428 with a question/v2 Question of style choose, whatever style the user picked; confirm=<id>&choice=<option> runs it once with that option (Chosen), a wrong option or a used id asks again, and a program's yes in one call takes the suggested option.
func TestServeAsksAChoiceAnd428sUntilAnOptionIsPicked(t *testing.T) {
	var chosen []string
	s := serve.Site{Name: "shop", Routes: []serve.Route{{Pattern: "POST /api/migrate", Action: ask.Action{Type: ask.Settings},
		ChoiceFor: func(*http.Request) (ask.Choice, bool) { return keepOrTake, true },
		Handler: func(w http.ResponseWriter, r *http.Request) {
			chosen = append(chosen, serve.Chosen(r))
			w.WriteHeader(http.StatusOK)
		}}},
		Styles: func() (map[ask.Type]ask.Style, error) { return map[ask.Type]ask.Style{ask.Settings: ask.Never}, nil }}
	h, err := serveHandler(t, onV3, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	v2 := map[string]string{serve.ContractHeader: "v2"}
	question := func() ask.ChoiceQuestion {
		t.Helper()
		w := call(t, h, "POST", "/api/migrate", "", v2)
		if w.Code != http.StatusPreconditionRequired {
			t.Fatalf("status %d, want 428: %s", w.Code, w.Body)
		}
		if err := contracts.Validate("question/v2/question.schema.json", w.Body.Bytes()); err != nil {
			t.Fatalf("not a question/v2 Question: %v\n%s", err, w.Body)
		}
		var e struct{ Data ask.ChoiceQuestion }
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if e.Data.Style != ask.QuestionChoose || e.Data.Key != "serve.port" || e.Data.Suggested != "take" || len(e.Data.Options) != 2 {
			t.Fatalf("question %+v", e.Data)
		}
		return e.Data
	}
	q := question()
	if w := call(t, h, "POST", "/api/migrate?confirm="+q.ID+"&choice=other", "", v2); w.Code != http.StatusPreconditionRequired {
		t.Fatalf("an option it does not offer: status %d", w.Code)
	}
	q = question()
	if w := call(t, h, "POST", "/api/migrate?confirm="+q.ID+"&choice=keep", "", v2); w.Code != http.StatusOK {
		t.Fatalf("the answer: status %d: %s", w.Code, w.Body)
	}
	if w := call(t, h, "POST", "/api/migrate?confirm="+q.ID+"&choice=keep", "", v2); w.Code != http.StatusPreconditionRequired {
		t.Fatalf("the same id again: status %d", w.Code)
	}
	if w := call(t, h, "POST", "/api/migrate?confirm=yes", "", v2); w.Code != http.StatusOK {
		t.Fatalf("a program's yes: status %d: %s", w.Code, w.Body)
	}
	if len(chosen) != 2 || chosen[0] != "keep" || chosen[1] != "take" {
		t.Fatalf("chosen %v, want keep then take", chosen)
	}
}

// With no terminal a command's choose question exits 3, and with -o json Printer.Asked prints the same question/v2 Question the 428 carries.
func TestCLIChoiceExitsThreeWithTheQuestion(t *testing.T) {
	r := &cobra.Command{Use: "e-designer"}
	migrate := &cobra.Command{Use: "migrate", Args: cobra.NoArgs}
	p := onV3.Printer(migrate)
	ask.ChooseFlags(migrate)
	migrate.RunE = func(cmd *cobra.Command, _ []string) error {
		_, err := ask.Choose(cmd, keepOrTake)
		return p.Asked(cmd.OutOrStdout(), err)
	}
	r.AddCommand(migrate)
	helpout.Apply(r, helpout.Info{What: "a test app"})
	var out bytes.Buffer
	r.SetOut(&out)
	r.SetErr(&bytes.Buffer{})
	r.SetIn(&bytes.Buffer{})
	r.SetArgs([]string{"migrate", "-o", "json", "--contract", "v2"})
	code, err := helpout.Execute(context.Background(), r)
	var asked *ask.Asked
	if code != 3 || !errors.As(err, &asked) {
		t.Fatalf("code %d, err %v, want 3 and the question", code, err)
	}
	if err := contracts.Validate("question/v2/question.schema.json", out.Bytes()); err != nil {
		t.Fatalf("not a question/v2 Question: %v\n%s", err, out.String())
	}
	var e struct{ Data ask.ChoiceQuestion }
	if err := json.Unmarshal(out.Bytes(), &e); err != nil || e.Data.ID != asked.Question.ID || e.Data.Style != ask.QuestionChoose {
		t.Fatalf("printed %+v (%v), want the Question %+v", e.Data, err, asked.Question)
	}
}
