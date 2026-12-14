package runner_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/runner"
)

func unixOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("sh and process groups")
	}
}

func TestLocalRunsTheSpec(t *testing.T) {
	unixOnly(t)
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	p, err := runner.Local{}.Start(context.Background(), runner.Spec{
		Program: "sh",
		Args:    []string{"-c", `read in; printf '%s|%s|%s|' "$in" "$1" "$RUNNER_TEST"; pwd; echo oops >&2`, "sh", "one arg; not split"},
		Env:     []string{"RUNNER_TEST=from env", "PATH=" + os.Getenv("PATH")},
		Dir:     dir,
		Stdin:   strings.NewReader("typed\n"),
		Stdout:  &out,
		Stderr:  &errOut,
		Group:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.Pid() <= 0 {
		t.Fatalf("pid %d", p.Pid())
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	if want := "typed|one arg; not split|from env|" + real + "\n"; out.String() != want {
		t.Fatalf("stdout %q, want %q", out.String(), want)
	}
	if errOut.String() != "oops\n" {
		t.Fatalf("stderr %q", errOut.String())
	}
}

func TestLocalReportsTheExitCode(t *testing.T) {
	unixOnly(t)
	p, err := runner.Local{}.Start(context.Background(), runner.Spec{Program: "sh", Args: []string{"-c", "exit 3"}})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Wait()
	var e *runner.ExitError
	if !errors.As(err, &e) || e.Code != 3 || runner.Code(err) != 3 {
		t.Fatalf("want exit code 3: %v", err)
	}
}

func TestLocalRefusesASpecWithoutAProgramAndAMissingProgram(t *testing.T) {
	if _, err := (runner.Local{}).Start(context.Background(), runner.Spec{}); err == nil {
		t.Fatal("a spec without a program started")
	}
	if _, err := (runner.Local{}).Start(context.Background(), runner.Spec{Program: "runner-test-no-such-program"}); err == nil {
		t.Fatal("a missing program started")
	}
}

// TestAStopEndsTheWholeGroup stops a line whose children ignore SIGINT or keep the output open, by Stop and by the end of the context.
func TestAStopEndsTheWholeGroup(t *testing.T) {
	unixOnly(t)
	lines := map[string]string{
		"subshell":          "(sleep 1; touch survived); echo end",
		"ignores SIGINT":    "(trap '' INT; sleep 1; touch survived)",
		"in the background": "(sleep 1; touch survived) & wait",
		"output kept open":  "(sleep 1; touch survived) & echo started",
	}
	for what, line := range lines {
		for _, by := range []string{"Stop", "context"} {
			t.Run(what+" by "+by, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var out bytes.Buffer
				p, err := runner.Local{}.Start(ctx, runner.Spec{Program: "sh", Args: []string{"-c", line}, Dir: dir, Stdout: &out, Group: true, Grace: 300 * time.Millisecond})
				if err != nil {
					t.Fatal(err)
				}
				time.Sleep(200 * time.Millisecond)
				if by == "Stop" {
					_ = p.Stop()
				} else {
					cancel()
				}
				_ = p.Wait()
				time.Sleep(1500 * time.Millisecond)
				if _, err := os.Stat(filepath.Join(dir, "survived")); err == nil {
					t.Error("a child outlived the stop")
				}
			})
		}
	}
}
