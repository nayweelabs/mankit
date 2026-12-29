// Package configdoctest is for tests of what a config write leaves: the keys a full write adds to a config (G-CODE-9 bullet 3, D480).
package configdoctest

import "strings"

// MankitFull is every key of mankit's that contracts mankit/v7 app-config gives a value when it is missing, as a set writes them into a config that holds none (G-CODE-9 bullet 3), in the order the reader gives them.
// It repeats the schema's defaults on purpose, as a canary: a default contracts changes breaks the tests that use it, so the change is seen, not taken in unnoticed.
var MankitFull = []string{
	"background: auto", "notify.arrange.undo.kind: toast", "notify.as.error.show: standard", "notify.as.fallback: warning", "notify.as.info.show: toast",
	"notify.as.question.show: question", "notify.as.success.show: toast", "notify.as.warning.show: standard", "notify.question.place: center",
	"notify.standard.place: bottom-right", "notify.toast.place: bottom-right", "notify.toast.time: 10s", "queue.limit: 2m0s", "queue.wait: 30s",
	"retention.events.days: 30", "retention.events.size-mb: 200", "retention.logs.days: 90", "retention.logs.size-mb: 500", "theme: default",
	"notify.arrange.undo.place: bottom-right", "notify.arrange.undo.time: 10s",
}

// InFull is text, a config after a set, with each key of MankitFull it does not hold added at its end, as the set's full write adds them, in its line ends and, in the Resource form, two spaces in; taken names keys the set took out, which stay out.
func InFull(text string, taken ...string) string {
	nl, indent := "\n", ""
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	if strings.Contains(text, "\nspec:") {
		indent = "  "
	}
	held := map[string]bool{}
	for _, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		if key, _, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && !strings.HasPrefix(key, "#") {
			held[key] = true
		}
	}
	for _, k := range taken {
		held[k] = true
	}
	var add []string
	for _, line := range MankitFull {
		if key, _, _ := strings.Cut(line, ":"); !held[key] {
			add = append(add, indent+line)
		}
	}
	if len(add) == 0 {
		return text
	}
	if strings.HasSuffix(text, nl) || strings.TrimPrefix(text, "\ufeff") == "" {
		return text + strings.Join(add, nl) + nl
	}
	return text + nl + strings.Join(add, nl) // a missing last newline stays missing
}
