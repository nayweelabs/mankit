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
	if l.Next() == nil {
		t.Fatal("a busy light ticks on")
	}
	if !strings.HasPrefix(l.Render(s, true), "🔴") {
		t.Fatal("red wins over busy")
	}
	l.Idle(job)
	if l.Working() || !strings.HasPrefix(l.Render(s, false), "🟡") {
		t.Fatalf("idle goes back to yellow: %q", l.Render(s, false))
	}
}

func TestSeveralJobsShowTheNewestPlusTheRest(t *testing.T) {
	l := New()
	before := l
	first, _ := l.Busy("reading status")
	if before.Working() || before == l {
		t.Fatal("a copy taken before Busy keeps its own, idle state")
	}
	l.Busy("pushing")
	if got := l.Clue(); got != "pushing +1" {
		t.Fatalf("clue = %q, want the newest plus one", got)
	}
	l.Idle(first)
	l.Idle(first)
	if got := l.Clue(); got != "pushing" {
		t.Fatalf("clue = %q after the first ended", got)
	}
}

func TestALostTickDoesNotStopTheSpinner(t *testing.T) {
	t.Setenv("NO_MOTION", "")
	l, s := New(), Style{}
	_, lost := l.Busy("reading status") // the app never runs this tick
	if l.Next() != nil {
		t.Fatal("one tick at a time")
	}
	_, fresh := l.Busy("pushing")
	if fresh == nil {
		t.Fatal("the next job starts a fresh tick")
	}
	before := l.Render(s, false)
	if !l.Update(lost()) || l.Render(s, false) != before || l.Next() != nil {
		t.Fatal("the superseded tick is taken and dropped")
	}
	if !l.Update(fresh()) || l.Render(s, false) == before || l.Next() == nil {
		t.Fatal("the fresh tick turns the spinner and ticks on")
	}
}

func TestEachLightTakesOnlyItsOwnTicks(t *testing.T) {
	t.Setenv("NO_MOTION", "")
	a, b := New(), New()
	_, tick := a.Busy("fetching")
	b.Busy("pushing")
	if b.Update(tick()) {
		t.Fatal("another light's tick is not this one's")
	}
}

func TestNoMotionKeepsTheClueStill(t *testing.T) {
	var l Light // a zero Light follows NO_MOTION too
	t.Setenv("NO_MOTION", "1")
	_, cmd := l.Busy("fetching")
	if cmd != nil {
		t.Fatal("no motion: no spinner")
	}
	if got := l.Render(Style{}, false); got != "🔵 fetching" {
		t.Fatalf("no motion still shows the clue: %q", got)
	}
}

func TestAnEmptyClueLeavesNoSpace(t *testing.T) {
	t.Setenv("NO_MOTION", "1")
	l := New()
	l.Busy("")
	if got := l.Render(Style{}, false); got != "🔵" {
		t.Fatalf("an empty label renders the dot alone: %q", got)
	}
}
