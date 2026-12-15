// Package usercmd is the commands a user adds to a dashboard in
// <config dir>/<app>/config.yaml, the one file of each app a person edits:
// each gets a palette entry, a key if it is free, and runs its line with
// the selection filled in. The same file holds theme: and background:
// (see the theme package).
//
//	theme: nord
//	commands:
//	  - id: cherry-pick
//	    key: C
//	    label: cherry-pick this commit
//	    view: log
//	    run: git cherry-pick {hash}
//	    confirm: true
//
// A line runs without a shell: Cmd splits it into words (spaces separate
// them, single and double quotes group them, a backslash takes the next
// character as it is), fills each {name} in inside its word, and starts the
// program with those words. A value is always part of one word. A line that
// needs a shell (| & ; < > ` or $( outside quotes) is refused when the file
// is read, unless the command says shell: true; it then runs in sh with each
// value in its environment, which the line names as "${NW_MANKIT_V_name}", its prefix ValuePrefix (the old name
// "${MANKIT_V_name}" is set too, for one release);
// there {name} is written bare, not in quotes, since mankit quotes it.
// {input} is the answer to the ask question. The same schema serves every
// app; only the views and placeholders differ (contracts mankit/v4 user-command).
//
// A caller starts a command through a runner (RunSpec, then
// runner.Runner.Start), or as an *exec.Cmd (Cmd). It stops one that is not
// terminal: true on an interrupt by cancelling ctx or with Process.Stop (the
// command runs in its own process group, so the terminal's Ctrl-C does not
// reach it), and a command that reads the terminal (a password prompt, an
// editor) must be terminal: true.
package usercmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/localexec"
	"go.naywee.com/mankit/v5/runner"
	"go.naywee.com/mankit/v5/store"
)

// Command is one entry of the commands file.
type Command struct {
	ID       string `yaml:"id"`       // unique; also what the favorites file stores
	Key      string `yaml:"key"`      // optional; a key a built-in command has is refused
	Label    string `yaml:"label"`    // shown in the palette and the footer
	View     string `yaml:"view"`     // a view name of the app, or "all" (the default)
	Run      string `yaml:"run"`      // the line; {name} placeholders are filled in
	Shell    bool   `yaml:"shell"`    // runs the line in sh, values in its environment
	Ask      string `yaml:"ask"`      // asks this first; the answer is {input}
	Confirm  bool   `yaml:"confirm"`  // asks "run …?" before running
	Terminal bool   `yaml:"terminal"` // hands over the terminal, for interactive commands
}

type file struct {
	Commands []Command `yaml:"commands"`
	// The other settings of config.yaml (theme, background, …) belong to
	// other packages; commands themselves are still read strictly.
	Other map[string]any `yaml:",inline"`
}

// Path is the app's config.yaml in the org's config folder (home.File), or "" when there is none.
func Path(app string) string {
	path, err := home.Config(app, "")
	if err != nil {
		return ""
	}
	return path
}

// oldFile is the file commands lived in before they moved into config.yaml.
const oldFile = "commands.yaml"

// Migrate moves <dir>/commands.yaml into path (config.yaml next to it):
// renamed when there is no config.yaml yet, which keeps its comments (written
// in the app's own form, Form, for an app past v1), else
// appended when config.yaml has no commands yet. The old file stays as
// commands.yaml.migrated. It reports what it did, "" for nothing.
func Migrate(path string) (string, error) {
	if path == "" || filepath.Base(path) != "config.yaml" {
		return "", nil
	}
	dir := filepath.Dir(path)
	old := filepath.Join(dir, oldFile)
	// Nothing to move opens nothing, so a read-only command makes no folder.
	if _, err := os.Lstat(old); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	var did string
	// The move, the merge and the rename are one change in the folder's turn, all or nothing (ADR-S22).
	err := ownChange(dir, "move "+oldFile+" into config.yaml", func(tx store.Tx) error {
		b, there, err := tx.Get(oldFile)
		if err != nil || !there {
			return err
		}
		cur, curThere, err := tx.Get("config.yaml")
		if err != nil {
			return err
		}
		if !curThere && configdoc.Version(configdoc.IDOf(path)) == 1 {
			did = fmt.Sprintf("moved %s to %s", old, path)
			return tx.Move(oldFile, "config.yaml", store.Holds(b.Sum))
		}
		if !curThere {
			// An app past v1 reads only its own form, so the old file is written as a Resource of it, as every new config.yaml is.
			body, err := configdoc.Form(path, b.Body)
			if err != nil {
				return fmt.Errorf("%s: %w", old, err)
			}
			if err := tx.Put("config.yaml", body, store.Absent()); err != nil {
				return err
			}
			did = fmt.Sprintf("moved %s into %s (the old file is %s.migrated)", old, path, oldFile)
			return tx.Move(oldFile, oldFile+".migrated", store.Holds(b.Sum))
		}
		var f file
		if err := configdoc.Decode(path, cur.Body, &f); err != nil {
			return err
		}
		if len(f.Commands) > 0 {
			return nil // config.yaml already has its own commands
		}
		var keys map[string]any
		_ = yaml.Unmarshal(cur.Body, &keys)
		if _, there := configdoc.Map(keys)["commands"]; there {
			return nil // an empty commands: key; leave both files to the user
		}
		merged, ok := configdoc.AppendKeys(cur.Body, b.Body)
		if !ok {
			return nil // config.yaml's spec is not its last part; leave both files to the user
		}
		if err := tx.Put("config.yaml", merged, store.Holds(cur.Sum)); err != nil {
			return err
		}
		did = fmt.Sprintf("added the commands of %s to %s (the old file is %s.migrated)", old, path, oldFile)
		return tx.Move(oldFile, oldFile+".migrated", store.Holds(b.Sum))
	})
	if err != nil {
		return "", err
	}
	return did, nil
}

// ownChange runs fn in one change of dir, an app folder (home.Folder), opened as an own folder (store.Own).
func ownChange(dir, what string, fn func(store.Tx) error) error {
	s, err := store.Own(store.App{ID: home.ID(filepath.Base(dir))}, dir)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.Change(context.Background(), "", what, fn)
}

// Spec is what an app accepts: its view names and its placeholders.
type Spec struct {
	Views        []string // besides "all"
	Placeholders []string // besides "input"
}

var placeholderRe = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// Load reads the commands of path, moving an old commands.yaml in first;
// a missing file is no commands. Unknown fields of a command, bad views,
// unknown placeholders and duplicate ids are errors naming the command.
func Load(path string, s Spec) ([]Command, error) {
	if path == "" {
		return nil, nil
	}
	if _, err := Migrate(path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if b, err = configdoc.KeysText(path, b); err != nil {
		return nil, err
	}
	var doc yaml.Node
	_ = yaml.Unmarshal(b, &doc) // only for the file lines; the decode below says what is wrong
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var f file
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for i := range f.Commands {
		c := &f.Commands[i]
		if c.View == "" {
			c.View = "all"
		}
		key, err := NormalizeKey(c.Key)
		if err != nil {
			return nil, fmt.Errorf("%s: command %d (%s): %w", path, i+1, c.ID, err)
		}
		c.Key = key
		if err := s.check(*c); err != nil {
			return nil, fmt.Errorf("%s: command %d (%s): %w", path, i+1, c.ID, err)
		}
		what, at := "", 0
		if c.Shell {
			what, at = quotedPlaceholder(c.Run)
		} else {
			_, what, at = words(c.Run)
			if what != "" {
				what = shellMessage(what)
			}
		}
		if what != "" {
			line := runLine(&doc, i) + strings.Count(c.Run[:at], "\n")
			return nil, fmt.Errorf("%s:%d: command %d (%s): %s", path, line, i+1, c.ID, what)
		}
		if seen[c.ID] {
			return nil, fmt.Errorf("%s: command %d: id %q is used twice", path, i+1, c.ID)
		}
		seen[c.ID] = true
	}
	return f.Commands, nil
}

func (s Spec) check(c Command) error {
	switch {
	case c.ID == "":
		return errors.New("id is missing")
	case strings.ContainsAny(c.ID, " \t\n"):
		return errors.New("id has spaces")
	case c.Label == "":
		return errors.New("label is missing")
	case strings.TrimSpace(c.Run) == "":
		return errors.New("run is missing")
	case c.View != "all" && !slices.Contains(s.Views, c.View):
		return fmt.Errorf("view %q is not one of all, %s", c.View, strings.Join(s.Views, ", "))
	}
	for _, m := range placeholderRe.FindAllStringSubmatch(c.Run, -1) {
		name := m[1]
		if name == "input" {
			if c.Ask == "" {
				return errors.New("{input} needs an ask question")
			}
			continue
		}
		if !slices.Contains(s.Placeholders, name) {
			return fmt.Errorf("{%s} is not a placeholder; use %s", name, strings.Join(append(slices.Clone(s.Placeholders), "input"), ", "))
		}
	}
	return nil
}

// runLine is the file line of the run: value of the i-th command in doc, 0 when it cannot tell.
func runLine(doc *yaml.Node, i int) int {
	if len(doc.Content) == 0 {
		return 0
	}
	m := doc.Content[0]
	for k := 0; k+1 < len(m.Content); k += 2 {
		if m.Content[k].Value != "commands" || len(m.Content[k+1].Content) <= i {
			continue
		}
		c := m.Content[k+1].Content[i]
		for j := 0; j+1 < len(c.Content); j += 2 {
			if c.Content[j].Value == "run" {
				v := c.Content[j+1]
				if v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
					return v.Line + 1 // a block's text starts on the next line
				}
				return v.Line
			}
		}
	}
	return 0
}

func shellMessage(what string) string {
	return what + "; this line runs without a shell, so add shell: true to run it in sh"
}

// words splits line the way Cmd runs it without a shell: spaces and tabs
// separate words, single quotes keep what they hold as it is, double quotes
// group a word (a backslash in them takes the next " \ $ or ` as it is),
// and a backslash outside quotes takes the next character as it is. Nothing
// else has a meaning. When the line needs a shell (| & ; < > ` or $(
// outside quotes, a new line, or an open quote), what says so and at is
// where in line.
func words(line string) (out []string, what string, at int) {
	line = strings.TrimRight(line, " \t\r\n")
	var w strings.Builder
	inWord := false
	end := func() {
		if inWord {
			out = append(out, w.String())
		}
		w.Reset()
		inWord = false
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case ch == ' ' || ch == '\t':
			end()
		case ch == '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				return nil, "a ' is not closed", i
			}
			w.WriteString(line[i+1 : i+1+j])
			inWord = true
			i += j + 1
		case ch == '"':
			inWord = true
			for i++; ; i++ {
				if i >= len(line) {
					return nil, "a \" is not closed", len(line) - 1
				}
				if line[i] == '"' {
					break
				}
				if line[i] == '\\' && i+1 < len(line) && strings.IndexByte("\"\\$`", line[i+1]) >= 0 {
					i++
				}
				w.WriteByte(line[i])
			}
		case ch == '\\':
			if i+1 < len(line) {
				i++
				if line[i] == '\n' {
					continue // a line continued
				}
				w.WriteByte(line[i])
			}
			inWord = true
		case ch == '\n' || ch == '\r':
			return nil, "it has more than one line", i
		case strings.IndexByte("|&;<>`", ch) >= 0:
			return nil, fmt.Sprintf("%q is outside quotes", ch), i
		case ch == '$' && i+1 < len(line) && line[i+1] == '(':
			return nil, "\"$(\" is outside quotes", i
		default:
			w.WriteByte(ch)
			inWord = true
		}
	}
	end()
	return out, "", 0
}

// quotedPlaceholder finds the first {name} of a shell: true line that
// stands inside quotes or right next to a quote character: the shell would
// split or never read its value there. what says so and at is where in line.
func quotedPlaceholder(line string) (what string, at int) {
	var quote byte // the open quote, 0 outside quotes
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case ch == '\\' && quote != '\'':
			i++
		case ch == '\'' || ch == '"':
			if quote == 0 {
				quote = ch
			} else if quote == ch {
				quote = 0
			}
		case ch == '{':
			m := placeholderRe.FindStringIndex(line[i:])
			if m == nil || m[0] != 0 {
				continue
			}
			end := i + m[1]
			if quote != 0 || (i > 0 && strings.IndexByte(`'"`, line[i-1]) >= 0) || (end < len(line) && strings.IndexByte(`'"`, line[end]) >= 0) {
				return line[i:end] + " is in quotes; write " + line[i:end] + " bare: mankit quotes it", i
			}
			i = end - 1
		}
	}
	return "", 0
}

// checkValues refuses a placeholder without a value and a value that opens
// with "-", which a command would read as an option ({input}, typed by the
// person, excepted).
func (c Command) checkValues(vars map[string]string) error {
	var missing []string
	for _, m := range placeholderRe.FindAllStringSubmatch(c.Run, -1) {
		v := vars[m[1]]
		switch {
		case v == "":
			if !slices.Contains(missing, m[0]) {
				missing = append(missing, m[0])
			}
		case m[1] != "input" && strings.HasPrefix(v, "-"):
			return fmt.Errorf("%s: {%s} is %q, which starts with \"-\" and would be read as an option", c.Label, m[1], v)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s needs %s; select one first", c.Label, strings.Join(missing, ", "))
	}
	return nil
}

// fill puts the values of vars in for the placeholders of s, in one pass, so
// a value is never read for placeholders itself.
func fill(s string, vars map[string]string, value func(string) string) string {
	return placeholderRe.ReplaceAllStringFunc(s, func(p string) string {
		return value(vars[p[1:len(p)-1]])
	})
}

// argv is the program and its arguments of a line without a shell: its
// words, each placeholder filled in inside its word.
func (c Command) argv(vars map[string]string) ([]string, error) {
	ws, what, _ := words(c.Run)
	if what != "" {
		return nil, fmt.Errorf("%s: %s", c.Label, shellMessage(what))
	}
	if len(ws) == 0 {
		return nil, fmt.Errorf("%s: run is empty", c.Label)
	}
	for i, w := range ws {
		ws[i] = fill(w, vars, func(v string) string { return v })
	}
	return ws, nil
}

// Script is the line as the person reads it: the placeholders filled from
// vars, each quoted. A placeholder without a value is an error that says
// which one is missing. Run the command with Cmd.
func (c Command) Script(vars map[string]string) (string, error) {
	if err := c.checkValues(vars); err != nil {
		return "", err
	}
	if c.Shell {
		return fill(c.Run, vars, quote), nil
	}
	args, err := c.argv(vars)
	if err != nil {
		return "", err
	}
	for i, a := range args {
		args[i] = quote(a)
	}
	return strings.Join(args, " "), nil
}

var plainRe = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,^~-]+$`)

// quote makes s one shell word.
func quote(s string) string {
	if plainRe.MatchString(s) {
		return s
	}
	if runtime.GOOS == "windows" {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ValuePrefix starts the name of the environment variable that holds a
// placeholder's value in a shell: true line: {branch} is NW_MANKIT_V_branch.
const ValuePrefix = "NW_MANKIT_V_"

// Deprecated: use ValuePrefix. MANKIT_V_ is still set for one release, so a
// user's line that names "${MANKIT_V_branch}" keeps working; then it goes.
const EnvPrefix = "MANKIT_V_"

// Cmd is c ready to run in dir with vars, as the *exec.Cmd the local runner
// starts for RunSpec; the caller sets Stdin, Stdout and Stderr and starts it.
// cmd.Env holds the dashboard's environment; append to it, never replace it.
// RunSpec says the rest. Prefer RunSpec with a runner.Runner.
func (c Command) Cmd(ctx context.Context, dir string, vars map[string]string) (*exec.Cmd, error) {
	s, err := c.RunSpec(dir, vars)
	if err != nil {
		return nil, err
	}
	return localexec.Command(ctx, s)
}

// stopGrace is how long a stopped command has between SIGINT and SIGKILL.
var stopGrace = runner.DefaultGrace

// RunSpec is c ready to run in dir with vars, for a runner.Runner; the
// caller sets Stdin, Stdout and Stderr. Without Shell the program of the
// line's first word starts directly with the line's words, each value
// inside its word. With Shell the line runs in sh (cmd on Windows) with each
// value in the environment (ValuePrefix + name, and the deprecated EnvPrefix + name for one release), which the line refers to as
// one quoted word, so {name} stands bare there. A placeholder without a
// value, a value but {input} that opens with "-", a line without Shell that
// needs a shell and a Shell line with {name} in quotes are errors. Env holds
// the dashboard's environment in both kinds. A command that is not Terminal
// runs in a process group of its own, which a stop ends as a whole (SIGINT,
// then SIGKILL after a grace).
func (c Command) RunSpec(dir string, vars map[string]string) (runner.Spec, error) {
	if err := c.checkValues(vars); err != nil {
		return runner.Spec{}, err
	}
	s := runner.Spec{Dir: dir, Env: os.Environ(), Mode: runner.Group, Grace: stopGrace}
	if c.Terminal {
		s.Mode = runner.Terminal
	}
	if c.Shell {
		if what, _ := quotedPlaceholder(c.Run); what != "" {
			return runner.Spec{}, fmt.Errorf("%s: %s", c.Label, what)
		}
		s.Program, s.Args = c.shellLine(vars, &s.Env)
		return s, nil
	}
	args, err := c.argv(vars)
	if err != nil {
		return runner.Spec{}, err
	}
	s.Program, s.Args = args[0], args[1:]
	return s, nil
}

// shellLine is the system shell running c's line, each value added to env,
// so no value is part of the line's text.
func (c Command) shellLine(vars map[string]string, env *[]string) (string, []string) {
	script := placeholderRe.ReplaceAllStringFunc(c.Run, func(p string) string {
		name := p[1 : len(p)-1]
		*env = append(*env, ValuePrefix+name+"="+vars[name], EnvPrefix+name+"="+vars[name])
		if runtime.GOOS == "windows" {
			return `"!` + ValuePrefix + name + `!"` // delayed expansion: after the line is read
		}
		return `"${` + ValuePrefix + name + `}"`
	})
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/V:ON", "/C", script}
	}
	return "sh", []string{"-c", script}
}

// Shell runs script in dir with the system shell. It is for an app's own
// lines; a user command runs with Command.RunSpec and a runner.Runner.
func Shell(ctx context.Context, dir, script string) *exec.Cmd {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", script)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", script)
	}
	cmd.Dir = dir
	return cmd
}

// unreachable are keys a terminal cannot tell apart from another key, or
// keeps for itself; ctrl+c always quits the dashboard.
var unreachable = map[string]string{
	"ctrl+c": "ctrl+c always quits",
	"ctrl+i": "the terminal sends ctrl+i as tab",
	"ctrl+m": "the terminal sends ctrl+m as enter",
	"ctrl+[": "the terminal sends ctrl+[ as esc",
	"ctrl+s": "the terminal may keep ctrl+s for flow control",
	"ctrl+q": "the terminal may keep ctrl+q for flow control",
	"ctrl+b": "tmux keeps ctrl+b as its prefix",
}

var named = []string{
	"enter", "tab", "esc", "backspace", "delete", "insert", "home", "end",
	"pgup", "pgdown", "up", "down", "left", "right", "shift+tab",
	"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12",
}

// NormalizeKey is exported so hubman and gitman check config keys: with this
// one rule, not a copy. It checks k is a key a terminal can send and writes it the way
// bubbletea names it: one character (Z, ?), ctrl+<letter>, alt+<character>,
// or a named key such as f5. "" stays "": the command is palette only.
func NormalizeKey(k string) (string, error) {
	if k == "" {
		return "", nil
	}
	lower := strings.ToLower(k)
	switch {
	case len([]rune(k)) == 1:
		if k == " " {
			return "", errors.New(`key " " is space; built-in commands use it`)
		}
		return k, nil
	case strings.HasPrefix(lower, "ctrl+") && len([]rune(lower)) == 6:
		k = lower // ctrl+G and ctrl+g are the same key
	case strings.HasPrefix(lower, "alt+") && len([]rune(k)) == 5:
		k = "alt+" + k[4:] // alt+X keeps its case: it is alt+shift+x
	case slices.Contains(named, lower):
		k = lower
	default:
		return "", fmt.Errorf("key %q is not a key: use one character, ctrl+<letter>, alt+<character> or one of %s", k, strings.Join(named, ", "))
	}
	if why, ok := unreachable[k]; ok {
		return "", fmt.Errorf("key %q cannot be used: %s", k, why)
	}
	return k, nil
}

// Clash is a user command whose key a built-in already has in its view.
type Clash struct {
	ID, Key string
}

// FreeKeys drops the keys that clash with taken (keys per view, "all" for
// every view) and reports the clashes; the commands stay, palette only.
func FreeKeys(cmds []Command, taken map[string][]string) ([]Command, []Clash) {
	var clashes []Clash
	out := slices.Clone(cmds)
	for i, c := range out {
		if c.Key == "" {
			continue
		}
		busy := slices.Contains(taken["all"], c.Key)
		if c.View == "all" {
			for _, keys := range taken {
				busy = busy || slices.Contains(keys, c.Key)
			}
		} else {
			busy = busy || slices.Contains(taken[c.View], c.Key)
		}
		if busy {
			clashes = append(clashes, Clash{c.ID, c.Key})
			out[i].Key = ""
		}
	}
	return out, clashes
}

// ClashMessage is the status line for clashes; "" without any.
func ClashMessage(clashes []Clash) string {
	if len(clashes) == 0 {
		return ""
	}
	var parts []string
	for _, c := range clashes {
		parts = append(parts, fmt.Sprintf("%s (%s)", c.ID, c.Key))
	}
	return "config.yaml: key already taken, palette only: " + strings.Join(parts, ", ")
}

// themeLines go into a new config.yaml, so the theme setting is easy to find.
const themeLines = `#
# Colours (or pass --theme):
#   theme       default, nord, gruvbox, solarized, high-contrast or mono
#   background  auto, dark or light: which variant of the theme
# theme: default
# background: auto
`

// Init writes the starter commands (and the theme settings, commented out)
// to path when it is missing, and reports whether it wrote. An old
// commands.yaml is moved in first. force replaces an existing file, kept
// first as path + ".bak".
func Init(path string, starter []byte, force bool) (wrote bool, backup string, err error) {
	if path == "" {
		return false, "", errors.New("no config folder on this system")
	}
	if _, err := Migrate(path); err != nil {
		return false, "", err
	}
	name := filepath.Base(path)
	// Keeping yours as .bak and writing the starter are one change in the folder's turn (ADR-S22).
	err = ownChange(filepath.Dir(path), "write the starter "+name, func(tx store.Tx) error {
		_, there, err := tx.Get(store.Key(name))
		if err != nil {
			return err
		}
		if there {
			if !force {
				return nil
			}
			bak := store.Key(name + ".bak")
			if err := tx.Remove(bak, store.Anything()); err != nil {
				return err
			}
			if err := tx.Move(store.Key(name), bak, store.Anything()); err != nil {
				return err
			}
			backup = path + ".bak"
		}
		wrote = true
		body, err := configdoc.Form(path, withThemeLines(starter))
		if err != nil {
			return err
		}
		return tx.Put(store.Key(name), body, store.Absent())
	})
	if err != nil {
		return false, "", err
	}
	return wrote, backup, nil
}

// withThemeLines puts themeLines after the starter's first comment block
// line (the schema line), or first when it has none.
func withThemeLines(starter []byte) []byte {
	first, rest, ok := bytes.Cut(starter, []byte("\n"))
	if !ok || !bytes.HasPrefix(first, []byte("# yaml-language-server")) {
		return append([]byte(themeLines[2:]+"\n"), starter...)
	}
	out := append(append([]byte{}, first...), '\n')
	out = append(out, themeLines...)
	return append(out, rest...)
}

// Editor is $VISUAL, else $EDITOR, else vi (notepad on Windows), opening path.
func Editor(path string) *exec.Cmd {
	for _, env := range []string{"VISUAL", "EDITOR"} {
		if e := strings.Fields(os.Getenv(env)); len(e) > 0 {
			return exec.Command(e[0], append(e[1:], path)...)
		}
	}
	if runtime.GOOS == "windows" {
		return exec.Command("notepad", path)
	}
	return exec.Command("vi", path)
}
