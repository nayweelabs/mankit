package usercmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// literal are values that look like shell text; each must reach the line as the same one word.
var literal = []string{
	"two words",
	"it's",
	`say "hi"`,
	"v1$(date)",
	"v1`date`",
	"line one\nline two",
	"a;b|c&d",
	"*",
	"~",
	"$HOME",
}

func TestCmdGivesValuesThroughTheEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh lines")
	}
	for _, v := range literal {
		c := Command{Label: "show", Run: "printf '[%s]' {hash} x{file}y | cat"}
		cmd, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": v, "file": v})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(cmd.Args, " "), v) {
			t.Fatalf("%q: the value is in the line: %q", v, cmd.Args)
		}
		if !slices.Contains(cmd.Env, EnvPrefix+"hash="+v) {
			t.Fatalf("%q: not in the environment", v)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if want := "[" + v + "][x" + v + "y]"; string(out) != want {
			t.Errorf("%q: got %q, want %q", v, out, want)
		}
	}
}

func TestAValueOpeningWithADashIsRefused(t *testing.T) {
	c := Command{Label: "log", Run: "git log {hash}"}
	if _, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": "--output=x"}); err == nil || !strings.Contains(err.Error(), "{hash}") {
		t.Fatalf("want {hash} refused: %v", err)
	}
	if _, err := c.Script(map[string]string{"hash": "-x"}); err == nil {
		t.Fatal("Script filled -x")
	}
	in := Command{Label: "ask", Run: "echo {input}", Ask: "what"}
	if _, err := in.Cmd(context.Background(), t.TempDir(), map[string]string{"input": "-n"}); err != nil {
		t.Fatalf("{input} is the person's own: %v", err)
	}
}

func TestAStopEndsEverythingTheLineStarted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups")
	}
	defer func(g time.Duration) { stopGrace = g }(stopGrace)
	stopGrace = 300 * time.Millisecond
	lines := map[string]string{
		"subshell":           "(sleep 1; touch survived); echo end",
		"ignores SIGINT":     "(trap '' INT; sleep 1; touch survived)",
		"in the background":  "(sleep 1; touch survived) & wait",
		"shell ignores INT":  "trap '' INT; sh -c 'trap \"\" INT; sleep 1; touch survived'",
		"output kept open":   "(sleep 1; touch survived) & echo started",
		"carries {hash} too": "(sleep 1; touch survived {hash})",
	}
	for what, run := range lines {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cmd, err := Command{Label: what, Run: run}.Cmd(ctx, dir, map[string]string{"hash": "h"})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		cancel()
		_ = cmd.Wait()
		time.Sleep(1500 * time.Millisecond)
		if _, err := os.Stat(filepath.Join(dir, "survived")); err == nil {
			t.Errorf("%s: a child outlived the stop", what)
		}
	}
}

func TestATerminalCommandStaysInTheDashboardsGroup(t *testing.T) {
	cmd, err := Command{Label: "t", Run: "true", Terminal: true}.Cmd(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.SysProcAttr != nil && runtime.GOOS != "windows" {
		t.Fatal("a terminal command in a group of its own cannot read the terminal")
	}
}
