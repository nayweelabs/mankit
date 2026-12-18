// Package light is the header's traffic light, to tell several dashboards
// apart in tmux: green has the focus, yellow keeps refreshing in the
// background, red has stopped getting updates.
//
// Focus comes from the terminal's focus events: run the program with
// tea.WithReportFocus(); tmux passes them on only with `set -g focus-events on`.
//
// While work runs the light is busy: a blue dot, a spinner and a short clue
// such as "fetching", with "+N" when more jobs run at once. Busy wins over
// green and yellow; red wins over everything. Mark a job with Busy and end it
// with Idle, on success and on error alike:
//
//	job, cmd := m.light.Busy("fetching") // cmd starts the spinner's tick
//	...
//	m.light.Idle(job)
//
// and hand every message to Update, then return Next:
//
//	if m.light.Update(msg) {
//		return m, m.light.Next()
//	}
//
// With NO_MOTION set to anything but empty the spinner stands still and the
// clue still shows.
package light

import (
	"fmt"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// frames is the spinner; one braille cell, so the header never shifts.
var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// interval is how often the spinner turns.
const interval = 100 * time.Millisecond

// Job names one piece of work marked busy, for Idle.
type Job int

type job struct {
	id    Job
	label string
}

// tickMsg turns the spinner; only the light's own Next sends it.
type tickMsg struct{}

// Light is the zero value until New; a dashboard keeps one in its model.
type Light struct {
	focused   bool
	refreshed time.Time // when the last refresh landed
	jobs      []job     // running work, oldest first
	last      Job       // the last id given out
	frame     int
	ticking   bool // a tick is on its way, so Next starts no second one
	still     bool // NO_MOTION: the clue without the spinner
}

// New starts focused: terminals report only changes, and the program was
// just started in this pane.
func New() Light { return Light{focused: true, still: os.Getenv("NO_MOTION") != ""} }

// Update follows focus and blur events and the spinner's ticks, and reports
// whether msg was one of them.
func (l *Light) Update(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.FocusMsg:
		l.focused = true
	case tea.BlurMsg:
		l.focused = false
	case tickMsg:
		l.ticking = false
		l.frame = (l.frame + 1) % len(frames)
	default:
		return false
	}
	return true
}

// Busy marks a job running under label until Idle(job). The command starts
// the spinner when it is not turning yet; nil otherwise.
func (l *Light) Busy(label string) (Job, tea.Cmd) {
	l.last++
	l.jobs = append(l.jobs, job{id: l.last, label: label})
	return l.last, l.Next()
}

// Idle ends a job; ending one twice, or the zero Job, does nothing.
func (l *Light) Idle(id Job) {
	for i, j := range l.jobs {
		if j.id == id {
			l.jobs = append(l.jobs[:i:i], l.jobs[i+1:]...)
			return
		}
	}
}

// Working reports whether any job runs.
func (l Light) Working() bool { return len(l.jobs) > 0 }

// Clue is the newest job's label, with "+N" for the others; empty when idle.
func (l Light) Clue() string {
	switch n := len(l.jobs); n {
	case 0:
		return ""
	case 1:
		return l.jobs[0].label
	default:
		return fmt.Sprintf("%s +%d", l.jobs[n-1].label, n-1)
	}
}

// Next is the spinner's next tick while a job runs and motion is on; nil
// otherwise, and nil while a tick is already on its way.
func (l *Light) Next() tea.Cmd {
	if len(l.jobs) == 0 || l.still || l.ticking {
		return nil
	}
	l.ticking = true
	return tea.Tick(interval, func(time.Time) tea.Msg { return tickMsg{} })
}

// Refreshed records a refresh that landed at now.
func (l *Light) Refreshed(now time.Time) { l.refreshed = now }

func (l Light) Focused() bool { return l.focused }

// Stale is true when the last refresh is older than after; never before the first.
func (l Light) Stale(now time.Time, after time.Duration) bool {
	return !l.refreshed.IsZero() && now.Sub(l.refreshed) > after
}

// Style colours the labels next to yellow, red and busy.
type Style struct{ Dim, Error lipgloss.Style }

// Render is the light for the header; failing turns it red, as stale does.
func (l Light) Render(s Style, failing bool) string {
	switch {
	case failing:
		return "🔴 " + s.Error.Render("not updating")
	case len(l.jobs) > 0 && l.still:
		return "🔵 " + s.Dim.Render(l.Clue())
	case len(l.jobs) > 0:
		return "🔵 " + frames[l.frame] + " " + s.Dim.Render(l.Clue())
	case !l.focused:
		return "🟡 " + s.Dim.Render("background")
	}
	return "🟢"
}
