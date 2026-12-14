// Package runnertest is the runner port's test kit: a Fake Runner that
// records every Spec it is given and answers from a script, without starting
// a process.
package runnertest

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"go.naywee.com/mankit/v5/runner"
)

// Answer is what a scripted process does.
type Answer struct {
	Stdout, Stderr string // written to the Spec's Stdout and Stderr
	Code           int    // its exit code; not 0 makes Wait return a *runner.ExitError
	StartErr       error  // Start fails with it, as for a program that is not there
	Hold           bool   // it runs until Stop or the end of Start's context, then ends with code -1
}

// Fake is a Runner that starts nothing. Its zero value refuses every Spec; On scripts the answers.
type Fake struct {
	mu      sync.Mutex
	answers []rule
	specs   []runner.Spec
	inputs  []string
	pid     int
}

type rule struct {
	program string
	args    []string
	answer  Answer
}

// On makes a Spec of program whose arguments start with args answer a; the rule added last that matches wins.
func (f *Fake) On(a Answer, program string, args ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, rule{program, args, a})
}

// Specs are the Specs Start was given, in order.
func (f *Fake) Specs() []runner.Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.specs)
}

// Inputs are what each Spec's Stdin held, in the order of Specs; the fake reads it to its end once the process runs, so check after Wait.
func (f *Fake) Inputs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.inputs)
}

// Lines are the Specs Start was given as "program arg …", in order, for a short check.
func (f *Fake) Lines() []string {
	var out []string
	for _, s := range f.Specs() {
		out = append(out, strings.Join(append([]string{s.Program}, s.Args...), " "))
	}
	return out
}

// Start records s and answers it from the script; a Spec no rule matches fails to start.
func (f *Fake) Start(ctx context.Context, s runner.Spec) (runner.Process, error) {
	f.mu.Lock()
	f.specs = append(f.specs, s)
	f.inputs = append(f.inputs, "")
	idx := len(f.inputs) - 1
	var a *Answer
	for i := len(f.answers) - 1; i >= 0; i-- {
		r := f.answers[i]
		if r.program == s.Program && len(r.args) <= len(s.Args) && slices.Equal(r.args, s.Args[:len(r.args)]) {
			a = &r.answer
			break
		}
	}
	f.pid++
	pid := 100000 + f.pid
	f.mu.Unlock()
	if a == nil {
		return nil, fmt.Errorf("runnertest: no answer for %s %s", s.Program, strings.Join(s.Args, " "))
	}
	if a.StartErr != nil {
		return nil, a.StartErr
	}
	p := &process{pid: pid, answer: *a, done: make(chan struct{}), stop: make(chan struct{})}
	go p.run(ctx, s, func(in string) { f.mu.Lock(); f.inputs[idx] = in; f.mu.Unlock() })
	return p, nil
}

type process struct {
	pid    int
	answer Answer
	done   chan struct{}
	stop   chan struct{}
	once   sync.Once
	code   int
}

func (p *process) run(ctx context.Context, s runner.Spec, input func(string)) {
	defer close(p.done)
	if s.Stdin != nil {
		b, _ := io.ReadAll(s.Stdin)
		input(string(b))
	}
	write(s.Stdout, p.answer.Stdout)
	write(s.Stderr, p.answer.Stderr)
	p.code = p.answer.Code
	if p.answer.Hold {
		select {
		case <-p.stop:
		case <-ctx.Done():
		}
		p.code = -1
	}
}

func write(w io.Writer, s string) {
	if w != nil && s != "" {
		_, _ = io.WriteString(w, s)
	}
}

func (p *process) Pid() int { return p.pid }

func (p *process) Wait() error {
	<-p.done
	if p.code != 0 {
		return &runner.ExitError{Code: p.code}
	}
	return nil
}

func (p *process) Stop() error {
	p.once.Do(func() { close(p.stop) })
	return nil
}
