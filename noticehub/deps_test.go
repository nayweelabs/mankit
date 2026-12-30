package noticehub_test

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// A server using the bell links no terminal library: noticehub depends on neither theme nor notice, nor on lipgloss, bubbletea or any other charmbracelet or termenv package.
// Only go list's standard output is the list: a "go: downloading ..." line goes to standard error and is kept for the failure message alone.
func TestNoticesLinksNoTerminalLibrary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("go list -deps: %v\n%s", err, exit.Stderr)
		}
		t.Fatalf("go list -deps: %v", err)
	}
	terminal := []string{"go.naywee.com/mankit/v5/theme", "go.naywee.com/mankit/v5/notice"}
	for _, dep := range strings.Fields(string(out)) {
		if slices.Contains(terminal, dep) || strings.Contains(dep, "charmbracelet") || strings.Contains(dep, "termenv") {
			t.Errorf("noticehub depends on %s", dep)
		}
	}
}
