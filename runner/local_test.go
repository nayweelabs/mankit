package runner_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
		Args:    []string{"-c", `read in; printf '%s|%s|%s|' "$in" "$1" "$NW_MANKIT_TEST_RUNNER"; pwd; echo oops >&2`, "sh", "one arg; not split"},
		Env:     []string{"NW_MANKIT_TEST_RUNNER=from env", "PATH=" + os.Getenv("PATH")},
		Dir:     dir,
		Stdin:   strings.NewReader("typed\n"),
		Stdout:  &out,
		Stderr:  &errOut,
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
	for _, mode := range []runner.Mode{runner.Group, runner.Session} {
		stopsTheWholeGroup(t, mode)
	}
}

func stopsTheWholeGroup(t *testing.T, mode runner.Mode) {
	lines := map[string]string{
		"subshell":          "(sleep 1; touch survived); echo end",
		"ignores SIGINT":    "(trap '' INT; sleep 1; touch survived)",
		"in the background": "(sleep 1; touch survived) & wait",
		"output kept open":  "(sleep 1; touch survived) & echo started",
	}
	for what, line := range lines {
		for _, by := range []string{"Stop", "context"} {
			t.Run(fmt.Sprintf("%s by %s in mode %d", what, by, mode), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var out bytes.Buffer
				p, err := runner.Local{}.Start(ctx, runner.Spec{Program: "sh", Args: []string{"-c", line}, Dir: dir, Stdout: &out, Mode: mode, Grace: 300 * time.Millisecond})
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

// TestAStopSendsSIGINTFirst lets a process that traps SIGINT clean up, in every mode, by Stop and by the end of the context.
func TestAStopSendsSIGINTFirst(t *testing.T) {
	unixOnly(t)
	for _, mode := range []runner.Mode{runner.Group, runner.Terminal, runner.Session} {
		for _, by := range []string{"Stop", "context"} {
			t.Run(fmt.Sprintf("mode %d by %s", mode, by), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var out syncBuffer
				p, err := runner.Local{}.Start(ctx, runner.Spec{
					Program: "sh", Args: []string{"-c", `trap 'echo cleaned; kill $! 2>/dev/null; exit 0' INT; echo ready; sleep 5 & wait`},
					Stdout: &out, Mode: mode, Grace: 3 * time.Second,
				})
				if err != nil {
					t.Fatal(err)
				}
				for !strings.Contains(out.String(), "ready") {
					time.Sleep(10 * time.Millisecond)
				}
				if by == "Stop" {
					_ = p.Stop()
				} else {
					cancel()
				}
				_ = p.Wait()
				if !strings.Contains(out.String(), "cleaned") {
					t.Fatalf("no SIGINT before the kill: %q", out.String())
				}
			})
		}
	}
}

func TestAStopAfterWaitDoesNothing(t *testing.T) {
	unixOnly(t)
	for _, mode := range []runner.Mode{runner.Group, runner.Terminal, runner.Session} {
		p, err := runner.Local{}.Start(context.Background(), runner.Spec{Program: "true", Mode: mode})
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Wait(); err != nil {
			t.Fatal(err)
		}
		if err := p.Stop(); !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("mode %d: Stop after Wait: %v", mode, err)
		}
	}
}

// TestWaitDoesNotHangOnAChildHoldingTheOutput: a Terminal process is not stopped as a group, so only WaitDelay ends the wait.
func TestWaitDoesNotHangOnAChildHoldingTheOutput(t *testing.T) {
	unixOnly(t)
	var out bytes.Buffer
	p, err := runner.Local{}.Start(context.Background(), runner.Spec{
		Program: "sh", Args: []string{"-c", "sleep 4 & echo started"}, Stdout: &out, Mode: runner.Terminal, Grace: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = p.Wait()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("Wait took %v", d)
	}
}

// syncBuffer is a bytes.Buffer a test reads while the process writes it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
