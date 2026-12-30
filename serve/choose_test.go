package serve_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	contracts "go.naywee.com/contracts/v2"
	"go.naywee.com/mankit/v5/problem"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/store"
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

// choiceSite is a site with one choose route, POST /api/migrate, asking what choiceFor gives, that logs to log and keeps a remembered answer in remembered.
func choiceSite(choiceFor func(*http.Request) (ask.Choice, bool), log io.Writer, ran *[]string, remembered *[]ask.Type) serve.Site {
	return serve.Site{Name: "shop", Log: log, Routes: []serve.Route{{Pattern: "POST /api/migrate", Action: ask.Action{Type: ask.Settings}, ChoiceFor: choiceFor,
		Handler: func(w http.ResponseWriter, r *http.Request) {
			*ran = append(*ran, serve.Chosen(r))
			w.WriteHeader(http.StatusOK)
		}}},
		Remember: func(t ask.Type) error { *remembered = append(*remembered, t); return nil }}
}

// problemOf checks w is an error answer, in whichever envelope, of status with one Problem of type typ whose detail holds detail.
func problemOf(t *testing.T, w *httptest.ResponseRecorder, status int, typ, detail string) {
	t.Helper()
	var e serve.Envelope
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	if w.Code != status || len(e.Errors) != 1 || e.Errors[0].Type != typ || !strings.Contains(e.Errors[0].Detail, detail) {
		t.Fatalf("status %d, errors %+v, want %d %s with %q", w.Code, e.Errors, status, typ, detail)
	}
}

// A choose question in a contract before envelope/v3, whose question/v1 has no style choose, is refused unsupported_contract naming the contract to ask with: 406 on the web, the Problem from Printer.Asked on the CLI, nothing printed.
func TestAChoiceInAContractBeforeEnvelopeV3IsRefused(t *testing.T) {
	var ran []string
	var remembered []ask.Type
	h, err := serveHandler(t, onV3, choiceSite(func(*http.Request) (ask.Choice, bool) { return keepOrTake, true }, io.Discard, &ran, &remembered), nil)
	if err != nil {
		t.Fatal(err)
	}
	problemOf(t, call(t, h, "POST", "/api/migrate", "", map[string]string{serve.ContractHeader: "v1"}), http.StatusNotAcceptable, problem.TypeUnsupportedContract, "ask with contract v2")

	migrate := &cobra.Command{Use: "migrate"}
	p := onV3.Printer(migrate)
	ask.ChooseFlags(migrate)
	var out bytes.Buffer
	migrate.SetOut(&out)
	migrate.SetErr(io.Discard)
	migrate.SetIn(&bytes.Buffer{})
	migrate.SetArgs([]string{"-o", "json", "--contract", "v1"})
	migrate.SilenceErrors, migrate.SilenceUsage = true, true
	migrate.RunE = func(cmd *cobra.Command, _ []string) error {
		_, err := ask.Choose(cmd, keepOrTake)
		return p.Asked(cmd.OutOrStdout(), err)
	}
	err = migrate.Execute()
	var refused *problem.Problem
	if !errors.As(err, &refused) || refused.Type != problem.TypeUnsupportedContract || !strings.Contains(refused.Detail, "ask with contract v2") || out.Len() != 0 {
		t.Fatalf("err %v, stdout %q", err, out.String())
	}
	if len(ran) != 0 {
		t.Fatalf("ran %v", ran)
	}
}

// A ChoiceFor giving a question no one can answer is the route's failure, as a panicking ActionFor is: logged, 500 failed, nothing changed, a program's yes in one call included.
func TestAChoiceNoOneCanAnswerFails(t *testing.T) {
	var ran []string
	var remembered []ask.Type
	var log bytes.Buffer
	noOptions := ask.Choice{Action: keepOrTake.Action, Key: "serve.port", Suggested: "take"}
	h, err := serveHandler(t, onV3, choiceSite(func(*http.Request) (ask.Choice, bool) { return noOptions, true }, &log, &ran, &remembered), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/api/migrate", "/api/migrate?confirm=yes"} {
		problemOf(t, call(t, h, "POST", target, "", nil), http.StatusInternalServerError, problem.TypeFailed, "nothing was changed")
	}
	if len(ran) != 0 || strings.Count(log.String(), "no one can answer") != 2 {
		t.Fatalf("ran %v, log:\n%s", ran, log.String())
	}
}

// remember=yes on a choose answer remembers nothing: Site.Remember is not called.
func TestAChoiceRemembersNothing(t *testing.T) {
	var ran []string
	var remembered []ask.Type
	h, err := serveHandler(t, onV3, choiceSite(func(*http.Request) (ask.Choice, bool) { return keepOrTake, true }, io.Discard, &ran, &remembered), nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := remembered2(t, h); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if len(ran) != 1 || ran[0] != "keep" || len(remembered) != 0 {
		t.Fatalf("ran %v, remembered %v", ran, remembered)
	}
}

// remembered2 answers the choose question of POST /api/migrate with keep and remember=yes.
func remembered2(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	w := call(t, h, "POST", "/api/migrate", "", nil)
	var e struct{ Data ask.ChoiceQuestion }
	if w.Code != http.StatusPreconditionRequired || json.Unmarshal(w.Body.Bytes(), &e) != nil {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	return call(t, h, "POST", "/api/migrate?confirm="+e.Data.ID+"&choice=keep&remember=yes", "", nil)
}

// A route takes ActionFor or ChoiceFor, never both.
func TestARouteWithActionForAndChoiceForIsRefused(t *testing.T) {
	rt := serve.Route{Pattern: "POST /api/migrate", Action: ask.Action{Type: ask.Settings}, Handler: func(http.ResponseWriter, *http.Request) {},
		ActionFor: func(*http.Request) (ask.Action, bool) { return ask.Action{Type: ask.Settings}, true },
		ChoiceFor: func(*http.Request) (ask.Choice, bool) { return keepOrTake, true }}
	if _, err := serveHandler(t, onV3, serve.Site{Name: "shop", Routes: []serve.Route{rt}}, nil); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("err %v", err)
	}
}

// A change to the system itself asks its choose question even when ChoiceFor says it does not ask.
func TestASystemChoiceAsksWhateverChoiceForSays(t *testing.T) {
	var ran []string
	var remembered []ask.Type
	s := choiceSite(func(*http.Request) (ask.Choice, bool) { return keepOrTake, false }, io.Discard, &ran, &remembered)
	s.Routes[0].Action.System = true
	h, err := serveHandler(t, onV3, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := call(t, h, "POST", "/api/migrate", "", map[string]string{serve.ContractHeader: "v2"})
	var e struct{ Data ask.ChoiceQuestion }
	if w.Code != http.StatusPreconditionRequired || json.Unmarshal(w.Body.Bytes(), &e) != nil || !e.Data.System || e.Data.Style != ask.QuestionChoose || len(ran) != 0 {
		t.Fatalf("status %d, ran %v: %s", w.Code, ran, w.Body)
	}
}

// Chosen is empty on a route without a choice, asked and answered with a yes.
func TestChosenIsEmptyWithoutAChoice(t *testing.T) {
	chosen := "unset"
	s := serve.Site{Name: "shop", Routes: []serve.Route{{Pattern: "POST /api/x", Action: ask.Action{Type: ask.Edit}, Handler: func(w http.ResponseWriter, r *http.Request) {
		chosen = serve.Chosen(r)
		w.WriteHeader(http.StatusOK)
	}}}}
	h, err := serveHandler(t, onV3, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, h, "POST", "/api/x?confirm=yes", "", nil); w.Code != http.StatusOK || chosen != "" {
		t.Fatalf("status %d, chosen %q", w.Code, chosen)
	}
}

// An answer to a choose question goes through only while ChoiceFor still gives the question it answers: one whose Key, Action.What, options or Suggested changed since writes nothing, records no choice and is refused 409 with reason changed, as serve.Unasked answers.
func TestAChoiceThatChangedSinceItWasAskedIsRefused(t *testing.T) {
	labelChanged := keepOrTake
	labelChanged.Options = []ask.Option{{ID: "keep", Label: "Keep 5173"}, {ID: "take", Label: "Take 5175"}}
	otherFirst := keepOrTake
	otherFirst.Key, otherFirst.Action.What = "serve.host", "serve.host: the default changed from localhost to 127.0.0.1"
	for name, c := range map[string]struct {
		now   ask.Choice
		taken bool
	}{
		"an option label that changed":             {now: labelChanged},
		"another question first, the same options": {now: otherFirst},
		"the same question":                        {now: keepOrTake, taken: true},
	} {
		t.Run(name, func(t *testing.T) {
			var ran []string
			var remembered []ask.Type
			now := keepOrTake
			h, err := serveHandler(t, onV3, choiceSite(func(*http.Request) (ask.Choice, bool) { return now, true }, io.Discard, &ran, &remembered), nil)
			if err != nil {
				t.Fatal(err)
			}
			v2 := map[string]string{serve.ContractHeader: "v2"}
			w := call(t, h, "POST", "/api/migrate", "", v2)
			var q struct{ Data ask.ChoiceQuestion }
			if w.Code != http.StatusPreconditionRequired || json.Unmarshal(w.Body.Bytes(), &q) != nil {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			now = c.now
			w = call(t, h, "POST", "/api/migrate?confirm="+q.Data.ID+"&choice=keep", "", v2)
			if c.taken {
				if w.Code != http.StatusOK || len(ran) != 1 || ran[0] != "keep" {
					t.Fatalf("status %d, ran %v: %s", w.Code, ran, w.Body)
				}
				return
			}
			problemOf(t, w, http.StatusConflict, problem.TypeRefused, "was not asked then")
			var e serve.Envelope
			if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Errors[0].Reason != store.ReasonChanged {
				t.Fatalf("errors %+v (%v), want reason %s", e.Errors, err, store.ReasonChanged)
			}
			if len(ran) != 0 || len(remembered) != 0 {
				t.Fatalf("ran %v, remembered %v, want nothing", ran, remembered)
			}
		})
	}
}

// AskedChoice is the choose question an answer answered, for the handler to check again against its own plan; it is unset for a request serve asked nothing of (one ChoiceFor gives no question for, and a program's yes in one call) and for an answered ActionFor question, which is no choose question.
func TestAskedChoiceIsTheQuestionAnswered(t *testing.T) {
	for name, c := range map[string]struct {
		action, asks, yes, set bool
	}{
		"an answered question":  {asks: true, set: true},
		"no question":           {},
		"a yes in one call":     {asks: true, yes: true},
		"an ActionFor question": {action: true, asks: true},
	} {
		t.Run(name, func(t *testing.T) {
			var got []ask.Choice
			var set []bool
			rt := serve.Route{Pattern: "POST /api/migrate", Action: ask.Action{Type: ask.Settings},
				ChoiceFor: func(*http.Request) (ask.Choice, bool) { return keepOrTake, c.asks },
				Handler: func(w http.ResponseWriter, r *http.Request) {
					asked, ok := serve.AskedChoice(r)
					got, set = append(got, asked), append(set, ok)
					w.WriteHeader(http.StatusOK)
				}}
			answer := "&choice=keep"
			if c.action {
				rt.ChoiceFor, answer = nil, ""
				rt.ActionFor = func(*http.Request) (ask.Action, bool) { return ask.Action{Type: ask.Settings}, c.asks }
			}
			site := serve.Site{Name: "shop", Log: io.Discard, Routes: []serve.Route{rt}, Remember: func(ask.Type) error { return nil }}
			h, err := serveHandler(t, onV3, site, nil)
			if err != nil {
				t.Fatal(err)
			}
			v2 := map[string]string{serve.ContractHeader: "v2"}
			var w *httptest.ResponseRecorder
			switch {
			case c.yes:
				w = call(t, h, "POST", "/api/migrate?"+serve.ConfirmParam+"="+serve.ConfirmYes, "", v2)
			case c.asks:
				w = call(t, h, "POST", "/api/migrate", "", v2)
				var q struct{ Data ask.ChoiceQuestion }
				if w.Code != http.StatusPreconditionRequired || json.Unmarshal(w.Body.Bytes(), &q) != nil {
					t.Fatalf("status %d: %s", w.Code, w.Body)
				}
				w = call(t, h, "POST", "/api/migrate?confirm="+q.Data.ID+answer, "", v2)
			default:
				w = call(t, h, "POST", "/api/migrate", "", v2)
			}
			if w.Code != http.StatusOK || len(set) != 1 || set[0] != c.set || (c.set && !got[0].Same(keepOrTake)) {
				t.Fatalf("status %d, AskedChoice %+v %v: %s", w.Code, got, set, w.Body)
			}
		})
	}
}
