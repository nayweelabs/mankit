package ask

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// keepOrTake is a choose question as a migrate asks it: keep the old default or take the new one, take suggested.
var keepOrTake = Choice{
	Action:    Action{Type: Settings, What: "serve.port: the default changed from 5173 to 5174"},
	Key:       "serve.port",
	Options:   []Option{{ID: "keep", Label: "Keep 5173"}, {ID: "take", Label: "Take 5174"}},
	Suggested: "take",
}

// choose runs a command that asks c; it returns stderr, the option picked and the error.
func choose(t *testing.T, onTerminal bool, c Choice, stdin string, args ...string) (string, string, error) {
	t.Helper()
	was := isTerminal
	isTerminal = func(io.Reader, io.Writer) bool { return onTerminal }
	t.Cleanup(func() { isTerminal = was })
	var picked string
	cmd := &cobra.Command{Use: "migrate", RunE: func(cmd *cobra.Command, _ []string) error {
		var err error
		picked, err = Choose(cmd, c)
		return err
	}}
	cmd.Flags().String("to", "", "a flag of the command's own")
	cmd.Flags().StringP("output", "o", "table", "as serve's printer gives it")
	cmd.Flags().String("contract", "", "as serve's printer gives it")
	ChooseFlags(cmd)
	var errOut bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetErr(&errOut)
	cmd.SetOut(io.Discard)
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	err := cmd.Execute()
	return errOut.String(), picked, err
}

// In a terminal the options are numbered: Enter takes the suggested one, a number or an option's id picks one, anything else refuses.
func TestChooseInATerminal(t *testing.T) {
	prompt := keepOrTake.Action.What + "\n  1) Keep 5173\n  2) Take 5174\nChoose 1-2 [Enter = 2]: "
	for _, c := range []struct {
		stdin, want string
		refused     bool
	}{
		{"\n", "take", false},
		{"1\n", "keep", false},
		{"keep\n", "keep", false},
		{"3\n", "", true},
		{"no\n", "", true},
		{"", "", true},
	} {
		errOut, picked, err := choose(t, true, keepOrTake, c.stdin)
		if !strings.HasPrefix(errOut, prompt) || picked != c.want || errors.Is(err, ErrRefused) != c.refused {
			t.Errorf("reply %q: picked %q, err %v, stderr:\n%s", c.stdin, picked, err, errOut)
		}
	}
}

// --yes takes the suggested option without a question, on a terminal or not.
func TestChooseYesTakesTheSuggestedOption(t *testing.T) {
	for _, onTerminal := range []bool{true, false} {
		errOut, picked, err := choose(t, onTerminal, keepOrTake, "1\n", "--yes")
		if err != nil || picked != "take" || errOut != "" {
			t.Errorf("terminal %v: picked %q, err %v, stderr %q", onTerminal, picked, err, errOut)
		}
	}
}

// With no terminal the command refuses with the Question (an ErrRefused, so it exits 3); --confirm <its id> --choice <option> on the same request answers it, and any other id, option or request asks again.
func TestChooseWithNoTerminalGivesTheQuestionAndTakesTheChoice(t *testing.T) {
	_, picked, err := choose(t, false, keepOrTake, "", "--to", "v2")
	var asked *Asked
	if !errors.As(err, &asked) || !errors.Is(err, ErrRefused) || picked != "" {
		t.Fatalf("picked %q, err %v, want an *Asked refusal", picked, err)
	}
	q := asked.Question
	if q.Style != QuestionChoose || q.Action != Settings || q.Detail != keepOrTake.Action.What || q.Key != "serve.port" || q.Suggested != "take" || len(q.Options) != 2 || q.Options[0] != keepOrTake.Options[0] || len(q.ID) < 16 {
		t.Fatalf("question %+v", q)
	}
	if want := "--confirm " + q.ID + " --choice <keep|take>, or pass --yes for take"; !strings.Contains(err.Error(), want) {
		t.Errorf("refusal %q does not say %q", err, want)
	}
	if _, picked, err := choose(t, false, keepOrTake, "", "--to", "v2", "--confirm", q.ID, "--choice", "keep"); err != nil || picked != "keep" {
		t.Errorf("the answer: picked %q, err %v", picked, err)
	}
	for _, args := range [][]string{
		{"--to", "v2", "--confirm", q.ID, "--choice", "other"},      // not an option
		{"--to", "v2", "--confirm", "x" + q.ID, "--choice", "keep"}, // another id
		{"--to", "v3", "--confirm", q.ID, "--choice", "keep"},       // another request
		{"--to", "v2", "--choice", "keep"},                          // no id
	} {
		if _, picked, err := choose(t, false, keepOrTake, "", args...); !errors.As(err, &asked) || picked != "" {
			t.Errorf("%v: picked %q, err %v, want the question again", args, picked, err)
		}
	}
}

// A choose question no one can answer, or a command without the flags, is the app's error, never a question.
func TestChooseRefusesAQuestionNoOneCanAnswer(t *testing.T) {
	bad := keepOrTake
	bad.Suggested = "later"
	twice := keepOrTake
	twice.Options = []Option{{ID: "keep", Label: "Keep"}, {ID: "keep", Label: "Keep again"}}
	for _, c := range []Choice{bad, twice, {Action: keepOrTake.Action, Key: "serve.port"}} {
		if _, _, err := choose(t, false, c, ""); err == nil || errors.Is(err, ErrRefused) {
			t.Errorf("%+v: err %v, want the app's error", c, err)
		}
	}
	cmd := &cobra.Command{Use: "migrate"}
	Flag(cmd)
	if _, err := Choose(cmd, keepOrTake); err == nil || errors.Is(err, ErrRefused) {
		t.Errorf("without ChooseFlags: err %v", err)
	}
}

// A choose question kept by Questions is taken once, only with one of its options, and never as a yes, which leaves it waiting; one Choice.Check refuses is not kept.
func TestQuestionsTakeAChoiceOnlyWithItsOption(t *testing.T) {
	q := NewQuestions()
	req := Request{Method: "POST", Path: "/api/config/migrate"}
	choose := func(c Choice) ChoiceQuestion {
		t.Helper()
		asked, err := q.Choose(c, req)
		if err != nil {
			t.Fatal(err)
		}
		return asked
	}
	if _, err := q.Choose(Choice{Action: keepOrTake.Action, Key: "serve.port"}, req); err == nil || len(q.waiting) != 0 {
		t.Fatalf("a choice with no options: err %v, %d kept", err, len(q.waiting))
	}
	asked := choose(keepOrTake)
	if asked.Style != QuestionChoose || asked.Key != "serve.port" || asked.Suggested != "take" {
		t.Fatalf("question %+v", asked)
	}
	if _, ok := q.Take(asked.ID, req); ok {
		t.Fatal("a choose question was taken as a yes")
	}
	if c, ok := q.TakeChoice(asked.ID, "keep", req); !ok || c.Key != "serve.port" {
		t.Fatalf("a yes took the choose question away: %+v %v", c, ok)
	}
	again := choose(keepOrTake)
	if _, ok := q.TakeChoice(again.ID, "later", req); ok {
		t.Fatal("taken with an option it does not offer")
	}
	last := choose(keepOrTake)
	if c, ok := q.TakeChoice(last.ID, "keep", req); !ok || c.Key != "serve.port" {
		t.Fatalf("not taken: %+v %v", c, ok)
	}
	if _, ok := q.TakeChoice(last.ID, "keep", req); ok {
		t.Fatal("taken twice")
	}
}

// The terminal shows the Question's detail, the type when the change says nothing more.
func TestChooseShowsTheQuestionsDetail(t *testing.T) {
	bare := keepOrTake
	bare.Action.What = ""
	if errOut, _, _ := choose(t, true, bare, "\n"); !strings.HasPrefix(errOut, "settings\n  1) Keep 5173\n") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

// How the command answers (-o, --contract) is not in the id: the Question asked with -o json is answered by a run without it.
func TestChooseIDLeavesOutHowTheCommandAnswers(t *testing.T) {
	_, _, err := choose(t, false, keepOrTake, "", "-o", "json", "--contract", "v2")
	var asked *Asked
	if !errors.As(err, &asked) {
		t.Fatalf("err %v", err)
	}
	if _, picked, err := choose(t, false, keepOrTake, "", "--confirm", asked.Question.ID, "--choice", "keep"); err != nil || picked != "keep" {
		t.Errorf("picked %q, err %v", picked, err)
	}
}

// Same is true only for the same Key, Action.What, options (ids and labels, in order) and Suggested; the Action's type, Name and System are not compared.
func TestChoiceSameComparesWhatIsAsked(t *testing.T) {
	changed := func(f func(*Choice)) Choice {
		c := keepOrTake
		c.Options = append([]Option{}, keepOrTake.Options...)
		f(&c)
		return c
	}
	for name, c := range map[string]struct {
		other Choice
		same  bool
	}{
		"itself":            {keepOrTake, true},
		"type and system":   {changed(func(c *Choice) { c.Action.Type, c.Action.System = Edit, true }), true},
		"another name":      {changed(func(c *Choice) { c.Action.Name = "acme-invented" }), true},
		"another key":       {changed(func(c *Choice) { c.Key = "serve.host" }), false},
		"another what":      {changed(func(c *Choice) { c.Action.What = "serve.port: the default changed from 5173 to 5175" }), false},
		"another label":     {changed(func(c *Choice) { c.Options[1].Label = "Take 5175" }), false},
		"another id":        {changed(func(c *Choice) { c.Options[0].ID = "old" }), false},
		"options reordered": {changed(func(c *Choice) { c.Options[0], c.Options[1] = c.Options[1], c.Options[0] }), false},
		"an option more":    {changed(func(c *Choice) { c.Options = append(c.Options, Option{ID: "drop", Label: "Drop it"}) }), false},
		"another suggested": {changed(func(c *Choice) { c.Suggested = "keep" }), false},
	} {
		if got := keepOrTake.Same(c.other); got != c.same {
			t.Errorf("%s: Same is %v", name, got)
		}
		if got := c.other.Same(keepOrTake); got != c.same {
			t.Errorf("%s, the other way: Same is %v", name, got)
		}
	}
}
