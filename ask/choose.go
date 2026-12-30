package ask

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The flags a choose question is answered with without a terminal: --confirm <id> --choice <option>, the id of the Question the command gave and the option picked.
const (
	confirmFlag = "confirm"
	choiceFlag  = "choice"
)

// QuestionChoose is question/v2's word for a question that picks one of its options.
const QuestionChoose = "choose"

// Option is one answer a choose question offers: the id the answer sends back, and the label a person reads.
type Option struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Choice is a change that asks the person to pick one of its options rather than say yes: the change, the settings key the options decide, the options, and the id of the one Enter and --yes take.
// It asks whatever style the user picked for the type, since a remembered yes picks no option; only --yes, or a program's yes in one call, skips it, taking Suggested.
type Choice struct {
	Action    Action
	Key       string
	Options   []Option
	Suggested string
}

// Same is whether c is still the choose question o: the same Key, Action.What, options (each id and label, in order) and Suggested; Action.Type, Action.Name and Action.System are not compared. It is the one check that an answer to o still answers c, for serve's gate and for a handler that checks again against its own plan.
func (c Choice) Same(o Choice) bool {
	return c.Key == o.Key && c.Action.What == o.Action.What && c.Suggested == o.Suggested && slices.Equal(c.Options, o.Options)
}

// Asked is the refusal of a choose question with no terminal to ask it on: it carries the Question, for the caller to answer with --confirm <id> --choice <option>; it wraps ErrRefused, so helpout.Execute exits 3.
type Asked struct {
	Question ChoiceQuestion
}

func (a *Asked) Error() string {
	ids := make([]string, len(a.Question.Options))
	for i, o := range a.Question.Options {
		ids[i] = o.ID
	}
	return fmt.Sprintf("%s: %s; answer with --%s %s --%s <%s>, or pass --yes for %s", ErrRefused, a.Question.Detail, confirmFlag, a.Question.ID, choiceFlag, strings.Join(ids, "|"), a.Question.Suggested)
}

func (a *Asked) Unwrap() error { return ErrRefused }

// ChooseFlags adds --yes (unless cmd has it), --confirm and --choice to cmd, the flags Choose reads.
func ChooseFlags(cmd *cobra.Command) {
	if cmd.Flags().Lookup(yesFlag) == nil {
		Flag(cmd)
	}
	cmd.Flags().String(confirmFlag, "", "the id of the question this command asked, to answer it with --choice")
	cmd.Flags().String(choiceFlag, "", "the option picked for the question named by --confirm")
}

// Choose asks the person to pick one of c's options and gives the id picked: --yes takes c.Suggested; --confirm <id> --choice <option> answers the Question this command gave for exactly this request;
// in a terminal it lists the options by number and Enter takes c.Suggested; with no terminal it is an *Asked carrying the Question. Any other answer is an ErrRefused.
// A cmd without ChooseFlags, or a c without options, with an option twice or with a Suggested not among them, is an error of the app, never a question.
func Choose(cmd *cobra.Command, c Choice) (string, error) {
	if err := c.Check(); err != nil {
		return "", fmt.Errorf("%s: %w", cmd.CommandPath(), err)
	}
	yes, confirm, choice := cmd.Flag(yesFlag), cmd.Flag(confirmFlag), cmd.Flag(choiceFlag)
	if yes == nil || confirm == nil || choice == nil {
		return "", fmt.Errorf("%s has no --yes, --confirm or --choice flag: the app must call ask.ChooseFlags on it", cmd.CommandPath())
	}
	if yes.Value.String() == "true" {
		return c.Suggested, nil
	}
	id := cliID(cmd, c)
	if confirm.Value.String() == id && c.has(choice.Value.String()) {
		return choice.Value.String(), nil
	}
	in, out := cmd.InOrStdin(), cmd.ErrOrStderr()
	if !isTerminal(in, out) {
		return "", &Asked{Question: c.question(id)}
	}
	fmt.Fprintln(out, c.question(id).Detail)
	at := 0
	for i, o := range c.Options {
		fmt.Fprintf(out, "  %d) %s\n", i+1, o.Label)
		if o.ID == c.Suggested {
			at = i + 1
		}
	}
	fmt.Fprintf(out, "Choose 1-%d [Enter = %d]: ", len(c.Options), at)
	reply, err := reader(cmd).ReadString('\n')
	if err != nil {
		fmt.Fprintln(out)
	} else if picked, ok := c.pick(strings.TrimSpace(reply)); ok {
		return picked, nil
	}
	return "", fmt.Errorf("%w: %s", ErrRefused, c.Action.What)
}

// Check refuses a choice no one can answer: no settings key, no options, an option without its id or label or twice, or a Suggested not among them; Choose and Questions.Choose ask only a choice it takes.
func (c Choice) Check() error {
	if c.Key == "" || len(c.Options) == 0 {
		return errors.New("a choose question needs its key and at least one option")
	}
	seen := map[string]bool{}
	for _, o := range c.Options {
		if o.ID == "" || o.Label == "" || seen[o.ID] {
			return fmt.Errorf("a choose question's options each need an id and a label, every id once: %+v", c.Options)
		}
		seen[o.ID] = true
	}
	if !seen[c.Suggested] {
		return fmt.Errorf("a choose question's suggested option %q is not one of its options", c.Suggested)
	}
	return nil
}

// has reports whether id is one of c's options.
func (c Choice) has(id string) bool {
	return slices.ContainsFunc(c.Options, func(o Option) bool { return o.ID == id })
}

// pick reads a terminal reply: empty is Suggested, a number counts the options from 1, and an option's id names it.
func (c Choice) pick(reply string) (string, bool) {
	if reply == "" {
		return c.Suggested, true
	}
	if n, err := strconv.Atoi(reply); err == nil && n >= 1 && n <= len(c.Options) {
		return c.Options[n-1].ID, true
	}
	return reply, c.has(reply)
}

// question is c as the Question with id, the one form the CLI and serve give it.
func (c Choice) question(id string) ChoiceQuestion {
	return ChoiceQuestion{Question: c.Action.asQuestion(id, QuestionChoose), Key: c.Key, Options: slices.Clone(c.Options), Suggested: c.Suggested}
}

// notInID are the flags of how a command answers, not what it changes: serve's printer's -o and --contract, so the same request answered in another format or contract takes the same id.
var notInID = []string{yesFlag, confirmFlag, choiceFlag, "output", "contract"}

// cliID is the id of c's Question for this run of cmd: a sum of the command, its arguments and flags (the answer's own and notInID left out) and the question, so the same request asked the same question gets the same id in the next run, and any other none.
// A command keeps no question between runs, so the id binds the answer to its request by its sum; the yes is the person's, never a guard, as --yes shows.
func cliID(cmd *cobra.Command, c Choice) string {
	parts := []string{cmd.CommandPath()}
	parts = append(parts, cmd.Flags().Args()...)
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if !slices.Contains(notInID, f.Name) {
			parts = append(parts, "--"+f.Name+"="+f.Value.String())
		}
	})
	parts = append(parts, string(c.Action.Type), strconv.FormatBool(c.Action.System), c.Action.What, c.Key, c.Suggested)
	for _, o := range c.Options {
		parts = append(parts, o.ID, o.Label)
	}
	for i, p := range parts {
		parts[i] = strconv.Quote(p)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}
