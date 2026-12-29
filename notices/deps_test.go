package notices_test

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// A server using the bell links no terminal library: notices depends on neither theme nor notice, nor on lipgloss, bubbletea or any other charmbracelet or termenv package.
func TestNoticesLinksNoTerminalLibrary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, out)
	}
	terminal := []string{"go.naywee.com/mankit/v5/theme", "go.naywee.com/mankit/v5/notice"}
	for _, dep := range strings.Fields(string(out)) {
		if slices.Contains(terminal, dep) || strings.Contains(dep, "charmbracelet") || strings.Contains(dep, "termenv") {
			t.Errorf("notices depends on %s", dep)
		}
	}
}
