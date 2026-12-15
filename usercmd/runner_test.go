package usercmd

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"go.naywee.com/mankit/v5/runner"
	"go.naywee.com/mankit/v5/runner/runnertest"
)

func TestACommandStartsThroughARunnerWithoutARealProcess(t *testing.T) {
	var f runnertest.Fake
	f.On(runnertest.Answer{Stdout: "picked\n"}, "git", "cherry-pick")
	c := Command{Label: "pick", Run: "git cherry-pick {hash}"}
	s, err := c.RunSpec("/work/repo", map[string]string{"hash": "a b; rm -rf ~"})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s.Stdout = &out
	p, err := f.Start(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil || out.String() != "picked\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
	got := f.Specs()[0]
	if got.Program != "git" || !slices.Equal(got.Args, []string{"cherry-pick", "a b; rm -rf ~"}) || got.Dir != "/work/repo" || got.Mode != runner.Group {
		t.Fatalf("spec %+v", got)
	}
}

func TestAShellCommandsSpecCarriesItsValuesInTheEnvironment(t *testing.T) {
	c := Command{Label: "log", Run: "git log {hash} | less", Shell: true, Terminal: true}
	s, err := c.RunSpec("", map[string]string{"hash": "$(date)"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(s.Args, func(a string) bool { return bytes.Contains([]byte(a), []byte("$(date)")) }) {
		t.Fatalf("the value is in the line: %q", s.Args)
	}
	if !slices.Contains(s.Env, ValuePrefix+"hash=$(date)") || s.Mode != runner.Terminal {
		t.Fatalf("spec %+v", s)
	}
	var f runnertest.Fake
	f.On(runnertest.Answer{}, s.Program)
	p, err := f.Start(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); runner.Code(err) != 0 {
		t.Fatal(err)
	}
}
