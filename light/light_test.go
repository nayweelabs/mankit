package light

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestLightFollowsFocusAndRefresh(t *testing.T) {
	l, s, now := New(), Style{}, time.Now()
	if got := l.Render(s, l.Stale(now, time.Second)); got != "🟢" {
		t.Fatalf("a fresh start has the focus: %q", got)
	}
	if !l.Update(tea.BlurMsg{}) || !strings.HasPrefix(l.Render(s, false), "🟡") {
		t.Fatal("unfocused is yellow")
	}
	l.Update(tea.FocusMsg{})
	l.Refreshed(now.Add(-time.Minute))
	if !l.Stale(now, time.Second) || !strings.HasPrefix(l.Render(s, true), "🔴") {
		t.Fatal("a stale refresh is red")
	}
	if l.Update(tea.KeyMsg{}) {
		t.Fatal("other messages are not focus events")
	}
}

func TestBusyShowsTheClueAndGoesBack(t *testing.T) {
	t.Setenv("NO_MOTION", "")
	l, s := New(), Style{}
	l.Update(tea.BlurMsg{})
	job, cmd := l.Busy("fetching")
	if cmd == nil {
		t.Fatal("the first job starts the spinner")
	}
	if got := l.Render(s, false); !strings.HasPrefix(got, "🔵 ") || !strings.HasSuffix(got, " fetching") {
		t.Fatalf("busy wins over yellow and shows its clue: %q", got)
	}
	before := l.Render(s, false)
	if !l.Update(cmd()) {
		t.Fatal("the light takes its own tick")
	}
	if l.Render(s, false) == before {
		t.Fatal("a tick turns the spinner")
	}
	if !strings.HasPrefix(l.Render(s, true), "🔴") {
		t.Fatal("red wins over busy")
	}
	l.Idle(job)
	if l.Working() || !strings.HasPrefix(l.Render(s, false), "🟡") {
		t.Fatalf("idle goes back to yellow: %q", l.Render(s, false))
	}
	if l.Next() != nil {
		t.Fatal("an idle light does not tick")
	}
}

func TestSeveralJobsShowTheNewestPlusTheRest(t *testing.T) {
	l := New()
	before := l
	first, _ := l.Busy("reading status")
	if before.Working() || before == l {
		t.Fatal("a copy taken before Busy keeps its own, idle state")
	}
	if _, cmd := l.Busy("pushing"); cmd != nil {
		t.Fatal("a second job starts no second spinner")
	}
	if got := l.Clue(); got != "pushing +1" {
		t.Fatalf("clue = %q, want the newest plus one", got)
	}
	l.Idle(first)
	l.Idle(first)
	if got := l.Clue(); got != "pushing" {
		t.Fatalf("clue = %q after the first ended", got)
	}
}

func TestNoMotionKeepsTheClueStill(t *testing.T) {
	t.Setenv("NO_MOTION", "1")
	l := New()
	_, cmd := l.Busy("fetching")
	if cmd != nil {
		t.Fatal("no motion: no spinner")
	}
	if got := l.Render(Style{}, false); got != "🔵 fetching" {
		t.Fatalf("no motion still shows the clue: %q", got)
	}
}
