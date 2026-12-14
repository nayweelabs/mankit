package runnertest_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/runner"
	"go.naywee.com/mankit/v5/runner/runnertest"
)

var _ runner.Runner = (*runnertest.Fake)(nil)

func TestTheFakeAnswersFromItsScriptAndRecordsTheSpecs(t *testing.T) {
	var f runnertest.Fake
	f.On(runnertest.Answer{Stdout: "any\n"}, "git")
	f.On(runnertest.Answer{Stdout: "main\n", Stderr: "note\n"}, "git", "branch", "--show-current")
	f.On(runnertest.Answer{Code: 128, Stderr: "fatal\n"}, "git", "push")

	run := func(args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		p, err := f.Start(context.Background(), runner.Spec{Program: "git", Args: args, Dir: "/work/repo", Stdout: &out, Stderr: &errOut})
		if err != nil {
			t.Fatal(err)
		}
		err = p.Wait()
		return out.String(), errOut.String(), err
	}
	if out, errOut, err := run("branch", "--show-current"); out != "main\n" || errOut != "note\n" || err != nil {
		t.Fatalf("%q %q %v", out, errOut, err)
	}
	if out, _, err := run("status"); out != "any\n" || err != nil {
		t.Fatalf("the program rule: %q %v", out, err)
	}
	_, errOut, err := run("push", "origin", "main")
	var e *runner.ExitError
	if !errors.As(err, &e) || e.Code != 128 || errOut != "fatal\n" {
		t.Fatalf("want code 128: %v %q", err, errOut)
	}
	want := []string{"git branch --show-current", "git status", "git push origin main"}
	if got := f.Lines(); !slices.Equal(got, want) {
		t.Fatalf("lines %q, want %q", got, want)
	}
	if s := f.Specs()[0]; s.Dir != "/work/repo" {
		t.Fatalf("spec %+v", s)
	}
}

func TestTheFakeRefusesASpecWithoutAnswer(t *testing.T) {
	var f runnertest.Fake
	f.On(runnertest.Answer{}, "git", "status")
	if _, err := f.Start(context.Background(), runner.Spec{Program: "git", Args: []string{"log"}}); err == nil {
		t.Fatal("an unscripted spec started")
	}
	missing := errors.New("not found")
	f.On(runnertest.Answer{StartErr: missing}, "tool")
	if _, err := f.Start(context.Background(), runner.Spec{Program: "tool"}); !errors.Is(err, missing) {
		t.Fatalf("want the start error: %v", err)
	}
	if len(f.Specs()) != 2 {
		t.Fatalf("specs %+v", f.Specs())
	}
}

func TestAHeldFakeProcessEndsOnStopOrContext(t *testing.T) {
	var f runnertest.Fake
	f.On(runnertest.Answer{Hold: true}, "serve")
	p, err := f.Start(context.Background(), runner.Spec{Program: "serve"})
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- p.Wait() }()
	select {
	case <-waited:
		t.Fatal("a held process ended by itself")
	case <-time.After(50 * time.Millisecond):
	}
	_ = p.Stop()
	if err := <-waited; runner.Code(err) != -1 {
		t.Fatalf("want code -1 after a stop: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	p, err = f.Start(ctx, runner.Spec{Program: "serve"})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := p.Wait(); runner.Code(err) != -1 {
		t.Fatalf("want code -1 after the context ends: %v", err)
	}
}

func TestTheFakeRecordsWhatStdinHeld(t *testing.T) {
	var f runnertest.Fake
	f.On(runnertest.Answer{}, "git", "commit")
	for _, in := range []io.Reader{strings.NewReader("the message\n"), nil} {
		p, err := f.Start(context.Background(), runner.Spec{Program: "git", Args: []string{"commit", "-F", "-"}, Stdin: in})
		if err != nil {
			t.Fatal(err)
		}
		_ = p.Wait()
	}
	if got := f.Inputs(); !slices.Equal(got, []string{"the message\n", ""}) {
		t.Fatalf("inputs %q", got)
	}
}
