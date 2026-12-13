package usercmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// bare are lines whose placeholders all stand bare.
var bare = []string{
	"git cherry-pick {hash}",
	"printf %s {input} > note-{file}.txt",
	"a=1; echo {hash} | cat",
	"( echo {hash} )",
	"echo x # a comment\necho {hash}",
	"git log --format=%h,%s {hash}",
	"git show {hash}:{file}",
	"cat <<EOF\nhi\nEOF\necho {hash}",
	"echo $(date) {hash} `date` '{' \"}\"",
	"echo \"a \\\\\"{hash}",
	"echo '\"' {hash} '\"'",
	"docker compose exec -T {file} sh -c {input}",
	"eval {input}",
}

// notBare are lines with a placeholder where its value would not stay one word, or would be read as code.
var notBare = map[string]string{
	"single quotes":                  "echo '{hash}'",
	"double quotes":                  `echo "next after {hash}"`,
	"escaped quotes in quotes":       `echo "a \"{hash}\" b"`,
	"backticks":                      "echo `echo {hash}`",
	"command substitution":           "echo $(echo {hash})",
	"command substitution nested":    "echo $(echo $(echo {hash}))",
	"parameter default":              "echo ${x:-{hash}}",
	"quotes inside parameter":        `echo "${x:-"{hash}"}"`,
	"ansi-c quotes":                  `echo $'it\'s {hash}'`,
	"locale quotes":                  `echo $"{hash}"`,
	"hash in backticks then quotes":  "echo `echo a #` \"{hash}\"",
	"hash in parameter then quotes":  `echo ${x:- #}"{hash}"`,
	"dollar before":                  "echo ${hash}",
	"backslash before":               `echo \{hash}`,
	"here-string quoted":             `cat <<<"{hash}"`,
	"here-string bare":               "cat <<< {hash}",
	"here-document":                  "cat <<EOF\n{hash}\nEOF",
	"here-document dash":             "cat <<-EOF\n\t{hash}\n\tEOF",
	"here-document quoted word":      "cat <<'EOF'\n{hash}\nEOF",
	"here-document word":             "cat <<{hash}\nx\n{hash}",
	"comment":                        "echo a # {hash}",
	"eval":                           "eval echo {hash}",
	"sh -c":                          "sh -c {hash}",
	"bash -lc":                       "bash -lc {hash}",
	"sh -c behind env":               "env X=1 /bin/sh -c {hash}",
	"sh -c behind xargs":             "echo x | xargs zsh -c {hash}",
	"source":                         "source {hash}",
	"dot":                            ". {hash}",
	"let":                            "let {hash}",
	"arithmetic command":             "(( {hash} ))",
	"arithmetic expansion":           "echo $(( {hash} + 1 ))",
	"old arithmetic":                 "echo $[ {hash} ]",
	"double brackets":                "[[ {hash} -eq 1 ]]",
	"line continued in quotes":       "echo \"x\\\n{hash}\"",
	"quotes over two lines":          "echo 'a\nb {hash}'",
	"second line in quotes":          "echo {hash}\necho \"{file}\"",
	"eval of input inside quotes":    `eval "{input}"`,
	"sh -c on its own command after": "true; sh -c {hash}",
}

func TestPlacementLeavesBarePlaceholders(t *testing.T) {
	for _, run := range bare {
		if name, why, _ := placement(run); name != "" {
			t.Errorf("%q: {%s} %s", run, name, why)
		}
	}
}

func TestPlacementRefusesEveryOtherPlace(t *testing.T) {
	for what, run := range notBare {
		if name, _, _ := placement(run); name == "" {
			t.Errorf("%s: %q passed", what, run)
		}
	}
}

func TestPlacementGivesTheLine(t *testing.T) {
	if _, _, line := placement("echo a\necho b\necho '{hash}'"); line != 3 {
		t.Fatalf("line %d, want 3", line)
	}
}

func TestLoadRefusesAPlaceholderInQuotesWithItsFileLine(t *testing.T) {
	path := write(t, "commands:\n  - id: a\n    label: a\n    run: |\n      echo hi\n      echo \"{hash}\"\n")
	_, err := Load(path, spec)
	if err == nil || !strings.Contains(err.Error(), path+":6:") || !strings.Contains(err.Error(), "{hash}") {
		t.Fatalf("want the file line 6 and the name: %v", err)
	}
	path = write(t, "commands:\n  - {id: a, label: a, run: \"echo '{hash}'\"}\n")
	if _, err := Load(path, spec); err == nil || !strings.Contains(err.Error(), path+":2:") {
		t.Fatalf("want the file line 2: %v", err)
	}
}

// odd are values that hold shell code; each must arrive as the same one word.
var odd = []string{
	"v1$(touch${IFS}pwned)",
	"v1`touch pwned`",
	`x\'$(touch pwned)\'`,
	"a\ntouch pwned",
	"x[$(touch pwned)]",
	"a b'; touch pwned; '",
	`"; touch pwned; "`,
	"*",
}

func TestCmdPassesValuesThroughTheEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh lines")
	}
	for _, v := range odd {
		dir := t.TempDir()
		c := Command{Label: "show", Run: "printf '<%s>' {hash} x{file}y"}
		cmd, err := c.Cmd(context.Background(), dir, map[string]string{"hash": v, "file": v})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(cmd.Args, " "), "touch") {
			t.Fatalf("a value is in the line: %q", cmd.Args)
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if want := "<" + v + "><x" + v + "y>"; string(out) != want {
			t.Errorf("%q: got %q, want %q", v, out, want)
		}
		if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
			t.Errorf("%q ran", v)
		}
	}
}

func TestCmdAndScriptRefuseWhatLoadRefuses(t *testing.T) {
	for what, run := range notBare {
		c := Command{Label: "x", Run: run, Ask: "a"}
		vars := map[string]string{"hash": "v1$(touch pwned)", "file": "f", "input": "i"}
		if _, err := c.Cmd(context.Background(), t.TempDir(), vars); err == nil {
			t.Errorf("%s: Cmd ran %q", what, run)
		}
		if _, err := c.Script(vars); err == nil {
			t.Errorf("%s: Script filled %q", what, run)
		}
	}
}

func TestAValueOpeningWithADashIsRefused(t *testing.T) {
	c := Command{Label: "log", Run: "git log {hash}"}
	if _, err := c.Cmd(context.Background(), t.TempDir(), map[string]string{"hash": "--output=hit"}); err == nil || !strings.Contains(err.Error(), "{hash}") {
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
