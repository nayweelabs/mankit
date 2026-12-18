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
// Each Light takes only its own ticks, so several in one program turn at their
// own pace, and every Busy starts a fresh tick, so a tick the app lost stops
// the spinner only until the next job. With NO_MOTION set to anything but
// empty the spinner stands still and the clue still shows; it is read each
// time, so a zero Light follows it too.
package light

import (
	"fmt"
	"os"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// frames is the spinner; one braille cell, so the header never shifts.
var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// interval is how often the spinner turns.
const interval = 100 * time.Millisecond

// lights numbers each Light's ticks apart from every other Light's.
var lights atomic.Int64

// Job names one piece of work marked busy, for Idle.
type Job int

type job struct {
	id    Job
	label string
}

// tickMsg turns the spinner of the Light with id; a tick with an older tag was superseded.
type tickMsg struct {
	id  int64
	tag int
}

// Light is the zero value until New; a dashboard keeps one in its model.
type Light struct {
	focused   bool
	refreshed time.Time // when the last refresh landed
	jobs      *[]job    // running work, oldest first; replaced, never changed in place, so Light stays comparable and a copy keeps its own
	last      Job       // the last id given out
	frame     int
	id        int64 // which Light a tick belongs to; given at the first tick
	tag       int   // the tick on its way; an older one is dropped
	ticking   bool  // the tick with tag is on its way, so Next starts no second one
}

// New starts focused: terminals report only changes, and the program was
// just started in this pane.
func New() Light { return Light{focused: true} }

// Update follows focus and blur events and the spinner's own ticks, and
// reports whether msg was one of them; another Light's tick is not.
func (l *Light) Update(msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.FocusMsg:
		l.focused = true
	case tea.BlurMsg:
		l.focused = false
	case tickMsg:
		if l.id == 0 || msg.id != l.id {
			return false
		}
		if msg.tag == l.tag && l.ticking {
			l.ticking = false
			l.frame = (l.frame + 1) % len(frames)
		}
	default:
		return false
	}
	return true
}

// Busy marks a job running under label until Idle(job). The command is a
// fresh tick for the spinner, superseding one that may have been lost; nil
// when the spinner stands still.
func (l *Light) Busy(label string) (Job, tea.Cmd) {
	l.last++
	old := l.list()
	js := append(old[:len(old):len(old)], job{id: l.last, label: label})
	l.jobs = &js
	l.ticking = false
	return l.last, l.Next()
}

// Idle ends a job; ending one twice, or the zero Job, does nothing.
func (l *Light) Idle(id Job) {
	js := l.list()
	for i, j := range js {
		if j.id == id {
			left := append(js[:i:i], js[i+1:]...)
			l.jobs = &left
			return
		}
	}
}

// list is the running work; nil before the first Busy.
func (l Light) list() []job {
	if l.jobs == nil {
		return nil
	}
	return *l.jobs
}

// Working reports whether any job runs.
func (l Light) Working() bool { return len(l.list()) > 0 }

// Clue is the newest job's label, with "+N" for the others; empty when idle.
func (l Light) Clue() string {
	js := l.list()
	switch n := len(js); n {
	case 0:
		return ""
	case 1:
		return js[0].label
	default:
		return fmt.Sprintf("%s +%d", js[n-1].label, n-1)
	}
}

// Next is the spinner's next tick while a job runs and motion is on; nil
// otherwise, and nil while a tick is already on its way.
func (l *Light) Next() tea.Cmd {
	if !l.Working() || still() || l.ticking {
		return nil
	}
	if l.id == 0 {
		l.id = lights.Add(1)
	}
	l.tag++
	l.ticking = true
	id, tag := l.id, l.tag
	return tea.Tick(interval, func(time.Time) tea.Msg { return tickMsg{id: id, tag: tag} })
}

// still is NO_MOTION: the clue without the spinner.
func still() bool { return os.Getenv("NO_MOTION") != "" }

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
	case l.Working():
		out := "🔵"
		if !still() {
			out += " " + frames[l.frame]
		}
		if c := l.Clue(); c != "" {
			out += " " + s.Dim.Render(c)
		}
		return out
	case !l.focused:
		return "🟡 " + s.Dim.Render("background")
	}
	return "🟢"
}
