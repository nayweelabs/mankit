package usercmd

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// literal are values that look like shell text; each must reach the program as the same one argument.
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

func TestWordsSplitsTheLine(t *testing.T) {
	cases := map[string][]string{
		"git commit -m 'a message'":     {"git", "commit", "-m", "a message"},
		`echo "a \"b\" c" d`:            {"echo", `a "b" c`, "d"},
		`echo a\ b "x\y"`:               {"echo", "a b", `x\y`},
		"echo $HOME ~ *.go {hash}":      {"echo", "$HOME", "~", "*.go", "{hash}"},
		"echo '' x\n":                   {"echo", "", "x"},
		"git log --format=%h,%s {hash}": {"git", "log", "--format=%h,%s", "{hash}"},
		"echo a\\\nb":                   {"echo", "ab"},
	}
	for line, want := range cases {
		if got, what, _ := words(line); what != "" || !slices.Equal(got, want) {
			t.Errorf("%q: got %q (%s), want %q", line, got, what, want)
		}
	}
}

func TestALineWithoutShellRunsTheProgramWithEachValueAsOneArgument(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("printf")
	}
	for _, v := range literal {
		c := Command{Label: "show", Run: "printf '[%s]' {hash} x{file}y"}
		cmd, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": v, "file": v})
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"printf", "[%s]", v, "x" + v + "y"}; !slices.Equal(cmd.Args, want) {
			t.Fatalf("%q: args %q, want %q", v, cmd.Args, want)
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

func TestAValueIsNotReadForPlaceholders(t *testing.T) {
	c := Command{Label: "show", Run: "echo {hash} {file}"}
	cmd, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": "{file}", "file": "f"})
	if err != nil || !slices.Equal(cmd.Args[1:], []string{"{file}", "f"}) {
		t.Fatalf("%q %v", cmd.Args, err)
	}
}

func TestAShellLineGetsItsValuesFromTheEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh lines")
	}
	for _, v := range literal {
		c := Command{Label: "show", Run: "printf '[%s]' {hash} x{file}y | cat", Shell: true}
		cmd, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": v, "file": v})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(cmd.Args, " "), v) {
			t.Fatalf("%q: the value is in the line: %q", v, cmd.Args)
		}
		if !slices.Contains(cmd.Env, EnvPrefix+"hash="+v) || !slices.Contains(cmd.Env, OldEnvPrefix+"hash="+v) {
			t.Fatalf("%q: not in the environment under both names", v)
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

func TestAShellLineRefusesAPlaceholderInQuotes(t *testing.T) {
	for _, run := range []string{`printf '[%s]' "{hash}"`, `printf '[%s]' '{hash}'`, `echo "pre {hash} post"`, `echo x"{hash}"`, `echo {hash}"x"`} {
		c := Command{Label: "show", Run: run, Shell: true}
		if _, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": "a b"}); err == nil || !strings.Contains(err.Error(), "write {hash} bare: mankit quotes it") {
			t.Errorf("%q: %v", run, err)
		}
	}
	path := write(t, "commands:\n  - id: a\n    label: a\n    shell: true\n    run: |\n      git log \\\n        \"{hash}\" | less\n")
	if _, err := Load(path, spec); err == nil || !strings.Contains(err.Error(), path+":7:") || !strings.Contains(err.Error(), "write {hash} bare") {
		t.Fatalf("want the file line 7 and the hint: %v", err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("sh lines")
	}
	c := Command{Label: "show", Run: `printf '[%s]' {hash} | cat`, Shell: true}
	cmd, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": "a b *"})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := cmd.Output(); err != nil || string(out) != "[a b *]" {
		t.Fatalf("got %q %v, want one argument", out, err)
	}
}

func TestAShellLineMayStillNameTheOldVariable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh lines")
	}
	c := Command{Label: "show", Run: "printf '%s|%s' {x} {x}", Shell: true}
	s, err := c.RunSpec(t.TempDir(), map[string]string{"x": "one"})
	if err != nil {
		t.Fatal(err)
	}
	s.Args = []string{"-c", `printf '%s|%s' "${NW_MANKIT_V_x}" "${MANKIT_V_x}"`}
	cmd := exec.Command(s.Program, s.Args...)
	cmd.Env = s.Env
	out, err := cmd.Output()
	if err != nil || string(out) != "one|one" {
		t.Fatalf("got %q, %v, want one|one", out, err)
	}
}

func TestAppendingToEnvKeepsTheEnvironment(t *testing.T) {
	for _, sh := range []bool{false, true} {
		c := Command{Label: "env", Run: "env", Shell: sh}
		cmd, err := c.Cmd(context.Background(), t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Env = append(cmd.Env, "NW_MANKIT_TEST_EXTRA=1")
		if !slices.ContainsFunc(cmd.Env, func(e string) bool { return strings.HasPrefix(e, "PATH=") }) {
			t.Fatalf("shell %v: PATH is gone after an append: %q", sh, cmd.Env)
		}
	}
}

// needShell are lines that mean something only to a shell.
var needShell = map[string]string{
	"pipe":                 "git log | less",
	"and":                  "git fetch && git status",
	"or":                   "git pull || true",
	"semicolon":            "cd x; ls",
	"background":           "sleep 1 &",
	"output to a file":     "git log > log.txt",
	"input from a file":    "wc -l < {file}",
	"backticks":            "echo `date`",
	"command substitution": "echo $(date)",
	"two lines":            "echo a\necho b",
	"open quote":           "echo 'a",
	"open double quote":    `echo "a`,
}

func TestLoadRefusesALineThatNeedsAShellWithoutShellTrue(t *testing.T) {
	for what, run := range needShell {
		c := Command{Label: "x", Run: run}
		if _, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"file": "f"}); err == nil || !strings.Contains(err.Error(), "shell: true") {
			t.Errorf("%s: Cmd took %q: %v", what, run, err)
		}
	}
	path := write(t, "commands:\n  - id: a\n    label: a\n    run: |\n      git log \\\n        | less\n")
	if _, err := Load(path, spec); err == nil || !strings.Contains(err.Error(), path+":6:") || !strings.Contains(err.Error(), "shell: true") {
		t.Fatalf("want the file line 6 and the hint: %v", err)
	}
	path = write(t, "commands:\n  - {id: a, label: a, run: 'git log {hash} | less', shell: true}\n  - {id: b, label: b, run: 'git commit -m \"{hash} done\"'}\n")
	if cmds, err := Load(path, spec); err != nil || len(cmds) != 2 || !cmds[0].Shell {
		t.Fatalf("%+v %v", cmds, err)
	}
}

func TestAValueOpeningWithADashIsRefused(t *testing.T) {
	for _, sh := range []bool{false, true} {
		c := Command{Label: "log", Run: "git log {hash}", Shell: sh}
		if _, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": "--output=x"}); err == nil || !strings.Contains(err.Error(), "{hash}") {
			t.Fatalf("shell %v: want {hash} refused: %v", sh, err)
		}
		if _, err := c.Script(map[string]string{"hash": "-x"}); err == nil {
			t.Fatalf("shell %v: Script filled -x", sh)
		}
		in := Command{Label: "ask", Run: "echo {input}", Ask: "what", Shell: sh}
		if _, err := in.Cmd(context.Background(), t.TempDir(), map[string]string{"input": "-n"}); err != nil {
			t.Fatalf("shell %v: {input} is the person's own: %v", sh, err)
		}
	}
}

func TestScriptShowsBothKinds(t *testing.T) {
	vars := map[string]string{"hash": "a b"}
	if got, err := (Command{Run: `git commit -m "{hash} done"`}).Script(vars); err != nil || got != `git commit -m 'a b done'` {
		t.Fatalf("%q %v", got, err)
	}
	if got, err := (Command{Run: "git log {hash} | less", Shell: true}).Script(vars); err != nil || got != `git log 'a b' | less` {
		t.Fatalf("%q %v", got, err)
	}
}

func TestAStopEndsEverythingTheLineStarted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups")
	}
	defer func(g time.Duration) { stopGrace = g }(stopGrace)
	stopGrace = 300 * time.Millisecond
	cmds := map[string]Command{
		"subshell":           {Run: "(sleep 1; touch survived); echo end", Shell: true},
		"ignores SIGINT":     {Run: "(trap '' INT; sleep 1; touch survived)", Shell: true},
		"in the background":  {Run: "(sleep 1; touch survived) & wait", Shell: true},
		"shell ignores INT":  {Run: "trap '' INT; sh -c 'trap \"\" INT; sleep 1; touch survived'", Shell: true},
		"output kept open":   {Run: "(sleep 1; touch survived) & echo started", Shell: true},
		"carries {hash} too": {Run: "(sleep 1; touch survived {hash})", Shell: true},
		"without a shell":    {Run: "sh -c '(sleep 1; touch survived) & wait'"},
	}
	for what, c := range cmds {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		c.Label = what
		cmd, err := c.Cmd(ctx, dir, map[string]string{"hash": "h"})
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
	for _, sh := range []bool{false, true} {
		cmd, err := Command{Label: "t", Run: "true", Terminal: true, Shell: sh}.Cmd(context.Background(), t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if cmd.SysProcAttr != nil && runtime.GOOS != "windows" {
			t.Fatal("a terminal command in a group of its own cannot read the terminal")
		}
	}
}
