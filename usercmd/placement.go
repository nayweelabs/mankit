package usercmd

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A placeholder stands bare: as a word of the line, or part of one, outside
// every quote and construct of the shell. There its value stays one word, so
// placement refuses every other place, and the places where the shell would
// read the value as code.

// what a scan is inside, innermost last
const (
	inSingle   = iota // '...'
	inANSI            // $'...'
	inDouble          // "..." and $"..."
	inBacktick        // `...`
	inCommand         // $(...)
	inParen           // (...) within $(...) or arithmetic
	inParam           // ${...}
	inArith           // $((...)) and ((...))
	inArithB          // $[...]
	inTest            // [[ ... ]]
)

var insideName = map[int]string{
	inSingle:   "'...'",
	inANSI:     "$'...'",
	inDouble:   `"..."`,
	inBacktick: "backticks",
	inCommand:  "$(...)",
	inParen:    "$(...)",
	inParam:    "${...}",
	inArith:    "arithmetic $((...)) or ((...))",
	inArithB:   "arithmetic $[...]",
	inTest:     "[[ ... ]]",
}

// shells are the commands whose -c argument is a shell line.
var shells = []string{"sh", "bash", "zsh", "dash", "ksh", "mksh", "ash", "fish"}

// codeWords are the commands that read their arguments as shell code.
var codeWords = []string{"eval", "source", "let"}

// placement is the first placeholder in run that does not stand bare, and
// why, with the line of run it is on (1 for the first); "" when every one does.
// {input} is what the person typed at the ask question, so it may be the
// code of eval or sh -c; it may stand nowhere else either.
func placement(run string) (name, why string, line int) {
	var open []int
	var heredocs []string // here-document words waiting for the end of the line
	var words []string    // the words of the current command, at the top level
	var word strings.Builder
	hereString := false // the next word is a here-string
	line = 1
	endWord := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			hereString = false
		}
		word.Reset()
	}
	endCommand := func() { endWord(); words = words[:0]; hereString = false }
	seen := map[int]bool{} // where the scan met a placeholder
	top := func() int {
		if len(open) == 0 {
			return -1
		}
		return open[len(open)-1]
	}
	shellLevel := func() bool { t := top(); return t == -1 || t == inCommand || t == inParen }
	for i := 0; i < len(run); i++ {
		if (run[i] == '$' || run[i] == '\\') && placeholderAt.MatchString(run[i+1:]) {
			return placeholderAt.FindStringSubmatch(run[i+1:])[1], fmt.Sprintf("follows %q", run[i]), line
		}
		if m := placeholderAt.FindStringSubmatch(run[i:]); m != nil {
			name = m[1]
			seen[i] = true
			switch {
			case len(open) > 0:
				return name, "sits inside " + insideName[open[len(open)-1]], line
			case hereString:
				return name, "is a here-string", line
			case name != "input" && runsCode(words):
				return name, "is code the command runs (eval, sh -c, source or .)", line
			}
			word.WriteString(m[0])
			i += len(m[0]) - 1
			continue
		}
		c := run[i]
		t := top()
		if c == '\n' {
			line++
		}
		switch {
		case t == inSingle:
			if c == '\'' {
				open = open[:len(open)-1]
			} else if len(open) == 1 {
				word.WriteByte(c)
			}
		case t == inANSI && c == '\\':
			i++
		case t == inANSI:
			if c == '\'' {
				open = open[:len(open)-1]
			}
		case c == '\\':
			if i+1 < len(run) {
				i++
				if run[i] == '\n' {
					line++
				} else if len(open) == 0 || (len(open) == 1 && t == inDouble) {
					word.WriteByte(run[i])
				}
			}
		case c == '"' && t == inDouble:
			open = open[:len(open)-1]
		case c == '`' && t == inBacktick:
			open = open[:len(open)-1]
		case c == '`':
			open = append(open, inBacktick)
		case strings.HasPrefix(run[i:], "$((") || strings.HasPrefix(run[i:], "$["):
			if run[i+1] == '[' {
				open = append(open, inArithB)
				i++
			} else {
				open = append(open, inArith)
				i += 2
			}
		case strings.HasPrefix(run[i:], "$("):
			open = append(open, inCommand)
			i++
		case strings.HasPrefix(run[i:], "${"):
			open = append(open, inParam)
			i++
		case c == '$' && i+1 < len(run) && run[i+1] == '"' && t != inDouble:
			open = append(open, inDouble)
			i++
		case t == inDouble:
			if len(open) == 1 {
				word.WriteByte(c)
			}
		case c == '$' && i+1 < len(run) && run[i+1] == '\'':
			open = append(open, inANSI)
			i++
		case c == '"':
			open = append(open, inDouble)
		case c == '\'':
			open = append(open, inSingle)
		case t == inParam && c == '}':
			open = open[:len(open)-1]
		case t == inArith && strings.HasPrefix(run[i:], "))"):
			open = open[:len(open)-1]
			i++
		case t == inArithB && c == ']':
			open = open[:len(open)-1]
		case t == inTest && strings.HasPrefix(run[i:], "]]"):
			open = open[:len(open)-1]
			i++
		case c == '(' && (t == inCommand || t == inParen || t == inArith):
			open = append(open, inParen)
		case c == ')' && (t == inCommand || t == inParen):
			open = open[:len(open)-1]
		case !shellLevel():
		case c == '#' && (len(open) > 0 || word.Len() == 0) && (i == 0 || strings.ContainsRune(" \t\n;&|()", rune(run[i-1]))):
			end := strings.IndexByte(run[i:], '\n')
			if end < 0 {
				end = len(run) - i
			}
			if m := placeholderRe.FindStringSubmatch(run[i : i+end]); m != nil {
				return m[1], "is in a comment", line
			}
			i += end - 1
		case strings.HasPrefix(run[i:], "((") && word.Len() == 0 && len(words) == 0:
			open = append(open, inArith)
			i++
		case strings.HasPrefix(run[i:], "[[") && word.Len() == 0 && len(words) == 0:
			open = append(open, inTest)
			i++
		case strings.HasPrefix(run[i:], "<<<"):
			if len(open) == 0 {
				endWord()
				hereString = true
			}
			i += 2
			continue
		case strings.HasPrefix(run[i:], "<<"):
			w, n := heredocWord(run[i+2:])
			if m := placeholderRe.FindStringSubmatch(w); m != nil {
				return m[1], "is a here-document's word", line
			}
			heredocs = append(heredocs, w)
			i += 1 + n
		case c == '\n' && len(heredocs) > 0:
			// the here-documents' lines follow this line, each ending at its word alone on a line
			rest := run[i+1:]
			for _, w := range heredocs {
				dash := strings.HasPrefix(w, "-")
				w = strings.TrimPrefix(w, "-")
				for rest != "" {
					l, after, _ := strings.Cut(rest, "\n")
					rest = after
					line++
					if dash {
						l = strings.TrimLeft(l, "\t")
					}
					if l == w {
						break
					}
					if m := placeholderRe.FindStringSubmatch(l); m != nil {
						return m[1], "is in a here-document", line
					}
				}
			}
			heredocs = nil
			i = len(run) - len(rest) - 1
			if len(open) == 0 {
				endCommand()
			}
		case len(open) > 0:
		case c == ' ' || c == '\t':
			endWord()
		case strings.ContainsRune("\n;&|()", rune(c)):
			endCommand()
		default:
			word.WriteByte(c)
		}
	}
	// a placeholder the scan stepped over is part of something the scan took whole
	for _, at := range placeholderRe.FindAllStringSubmatchIndex(run, -1) {
		if !seen[at[0]] {
			return run[at[2]:at[3]], "is not a word of the line", 1 + strings.Count(run[:at[0]], "\n")
		}
	}
	return "", "", 0
}

// placeholderAt is a placeholder at the start of the text.
var placeholderAt = regexp.MustCompile(`^\{([a-z][a-z0-9_]*)\}`)

// runsCode tells whether the words before a placeholder make it code: an
// argument of eval, source, let or ., or the line of sh -c (any shell, any
// flags holding c), also behind a command such as env, sudo or xargs.
func runsCode(words []string) bool {
	for i, w := range words {
		if slices.Contains(codeWords, w) || (i == 0 && w == ".") {
			return true
		}
		if slices.Contains(shells, filepath.Base(w)) {
			for _, f := range words[i+1:] {
				if len(f) > 1 && f[0] == '-' && f[1] != '-' && strings.ContainsRune(f, 'c') {
					return true
				}
			}
		}
	}
	return false
}

// heredocWord is the word after << (with - kept in front for <<-), its
// quotes taken off, and how many bytes it took.
func heredocWord(s string) (string, int) {
	n, dash := 0, ""
	if strings.HasPrefix(s, "-") {
		n, dash = 1, "-"
	}
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	var w strings.Builder
	for n < len(s) && !strings.ContainsRune(" \t\n;&|<>()", rune(s[n])) {
		switch s[n] {
		case '\'', '"':
			q := s[n]
			n++
			for n < len(s) && s[n] != q {
				w.WriteByte(s[n])
				n++
			}
		case '\\':
			if n+1 < len(s) {
				n++
				w.WriteByte(s[n])
			}
		default:
			w.WriteByte(s[n])
		}
		n++
	}
	return dash + w.String(), n
}
