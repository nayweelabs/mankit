// Package ask is how a CLI asks before it changes anything, in the style the user picked for that type of change; with no terminal it refuses without --yes.
package ask

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/logs"
)

// ErrRefused is wrapped by every refusal, so a caller can tell a refusal from a failure.
var ErrRefused = errors.New("refused")

// yesFlag is the flag that makes a change without asking.
const yesFlag = "yes"

// Action is one change: its type, what it will change, the name a name question asks to type, and whether it changes the system itself.
type Action struct {
	Type Type
	What string
	Name string
	// System marks a change to the system itself (uninstalling, removing a token, dropping data, deleting a board): its default style is name.
	System bool
}

// Answer is a yes; Remember means the user asked to stop asking for this type: the caller saves never for it in the product's own config.
type Answer struct {
	Remember bool
}

// isTerminal reports whether the question can be asked: stdin and stderr are both a terminal.
var isTerminal = func(in io.Reader, out io.Writer) bool {
	return logs.Terminal(in) && logs.Terminal(out)
}

// readers is one reader per command, so a verb that asks twice loses no typed line to a buffer; the key is weak, so a command that is done is not kept.
var readers sync.Map // weak.Pointer[cobra.Command] -> *bufio.Reader

func reader(cmd *cobra.Command) *bufio.Reader {
	key := weak.Make(cmd)
	r, had := readers.LoadOrStore(key, bufio.NewReader(cmd.InOrStdin()))
	if !had {
		runtime.AddCleanup(cmd, func(k weak.Pointer[cobra.Command]) { readers.Delete(k) }, key)
	}
	return r.(*bufio.Reader)
}

// Flag adds --yes to cmd, the one way to make a change without being asked.
func Flag(cmd *cobra.Command) {
	cmd.Flags().Bool(yesFlag, false, "make the change without asking")
}

// Change asks before cmd makes a in style (empty or unknown: Default(a), name without a Name: yes-no, never on a.System: Default(a)); a no is an ErrRefused.
// A cmd without --yes (Flag) is an error of the app, never a question.
func Change(cmd *cobra.Command, a Action, style Style) (Answer, error) {
	f := cmd.Flag(yesFlag)
	if f == nil {
		return Answer{}, fmt.Errorf("%s has no --yes flag: the app must call ask.Flag on it", cmd.CommandPath())
	}
	if f.Value.String() == "true" {
		return Answer{}, nil
	}
	in, out := cmd.InOrStdin(), cmd.ErrOrStderr()
	if !isTerminal(in, out) {
		return Answer{}, fmt.Errorf("%w: %s; pass --yes to make the change", ErrRefused, a.What)
	}
	style = a.style(style)
	if style == Never {
		return Answer{}, nil
	}
	fmt.Fprintf(out, "%s\n%s", a.What, a.question(style))
	reply, err := reader(cmd).ReadString('\n')
	if err != nil {
		fmt.Fprintln(out)
	} else if answer, yes := a.answer(style, strings.TrimSpace(reply)); yes {
		return answer, nil
	}
	return Answer{}, fmt.Errorf("%w: %s", ErrRefused, a.What)
}

// style is the style the question takes: Default(a) for an empty or unknown one or a never on a system change, yes-no for name when there is no name to type.
func (a Action) style(s Style) Style {
	if _, err := ParseStyle(string(s)); err != nil || a.System && s == Never {
		s = Default(a)
	}
	if s == Name && a.Name == "" {
		return YesNo
	}
	return s
}

// question offers to stop asking only where a remembered answer counts: never on a change to the system itself.
func (a Action) question(s Style) string {
	switch {
	case s == Name && a.System:
		return fmt.Sprintf("Type %s to go ahead: ", a.Name)
	case s == Name:
		return fmt.Sprintf("Type %s to go ahead (add ! to stop asking for %s): ", a.Name, a.Type)
	case a.System:
		return "Proceed? [y/N] "
	}
	return "Proceed? [y/N/a] "
}

// answer reads reply: whether it says yes, and whether it asks to stop asking, which a change to the system itself does not accept.
func (a Action) answer(s Style, reply string) (Answer, bool) {
	if s == Name {
		return Answer{Remember: reply == a.Name+"!"}, reply == a.Name || reply == a.Name+"!" && !a.System
	}
	switch strings.ToLower(reply) {
	case "y", "yes":
		return Answer{}, true
	case "a", "always":
		return Answer{Remember: true}, !a.System
	}
	return Answer{}, false
}
