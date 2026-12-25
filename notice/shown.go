package notice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/settings"
	"go.naywee.com/mankit/v5/trace"
)

// The meanings a sender gives a message (contracts mankit/v5 notice); a word beyond them is still shown, as the fallback meaning.
const (
	Question = "question"
	Success  = "success"
	Info     = "info"
	Warning  = "warning"
	Error    = "error"
)

// The display kinds, the module's own words that no sender names: a question waits for its answer, a toast leaves after its time, a standard stays until closed.
const (
	KindQuestion = "question"
	KindToast    = "toast"
	KindStandard = "standard"
)

var (
	meanings = []string{Question, Success, Info, Warning, Error}
	kinds    = []string{KindQuestion, KindToast, KindStandard}
	places   = []string{"center", "top-center", "top-right", "bottom-right", "bottom-left"}
)

// Keys are the notify settings every app adds to its own, the one home of their defaults (contracts mankit/v5 app-config); notify.as.<word>.show for a new word is read by its name alone, as no list can hold every word.
var Keys = []settings.Key{
	showKey(Question, KindQuestion),
	showKey(Success, KindToast),
	showKey(Info, KindToast),
	showKey(Warning, KindStandard),
	showKey(Error, KindStandard),
	{Name: FallbackKey, Default: Warning, Values: meanings, Help: "the meaning a message takes when no notify.as.<word>.show maps its own", Loaded: true},
	placeKey(KindQuestion, "center"),
	placeKey(KindToast, "bottom-right"),
	{Name: TimeKey, Default: "10s", Help: "how long a toast stays before it leaves", Loaded: true, Check: checkTime},
	placeKey(KindStandard, "bottom-right"),
}

// FallbackKey and TimeKey are the keys of the fallback meaning and of a toast's time.
const (
	FallbackKey = "notify.as.fallback"
	TimeKey     = "notify.toast.time"
)

// ShowKey is the key that maps meaning to a display kind, notify.as.<meaning>.show.
func ShowKey(meaning string) string { return "notify.as." + meaning + ".show" }

// PlaceKey is the key of where a kind shows, notify.<kind>.place.
func PlaceKey(kind string) string { return "notify." + kind + ".place" }

func showKey(meaning, kind string) settings.Key {
	return settings.Key{Name: ShowKey(meaning), Default: kind, Values: kinds, Help: "how a message meant as " + meaning + " is shown", Loaded: true}
}

func placeKey(kind, place string) settings.Key {
	return settings.Key{Name: PlaceKey(kind), Default: place, Values: places, Help: "where a " + kind + " is shown on the page", Loaded: true}
}

// durationForm is the one form of a time, contracts mankit/v1 queue-settings' wait.value: hours, minutes and seconds, a fraction taken.
var durationForm = regexp.MustCompile(`^([0-9]+(\.[0-9]+)?(h|m|s))+$`)

// checkTime is TimeKey's Check: a duration in durationForm, never zero, refused with ADR-S21's reasons as the queue's keys are.
func checkTime(k settings.Key, value string) error {
	_, err := toastTime(k, value)
	return err
}

func toastTime(k settings.Key, value string) (time.Duration, error) {
	if !durationForm.MatchString(value) {
		return 0, problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("%s is %q, which is no duration of hours, minutes and seconds, such as %s", k.Name, value, k.Default))
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return 0, problem.Fail(problem.TypeRefused, "out_of_range", fmt.Sprintf("%s is %q; it takes a duration above zero, such as %s", k.Name, value, k.Default))
	}
	return d, nil
}

// Note is what a sender hands the module (contracts mankit/v5 notice): plain text, a meaning and, when it has any, technical details; its trace comes with the sender's context.
type Note struct {
	Text    string   `json:"text"`
	Meaning string   `json:"meaning"`
	Details *Details `json:"details,omitempty"`
	// Question is the change waiting for the person's yes, as question/v2's data; given exactly when Meaning is Question.
	Question json.RawMessage `json:"question,omitempty"`
}

// Details are a message's technical details, four of problem/v2's fields, shown only in its closed Technical details part.
type Details struct {
	Type   string          `json:"type,omitempty"`
	Reason string          `json:"reason,omitempty"`
	Detail string          `json:"detail,omitempty"`
	At     []problem.Place `json:"at,omitempty"`
}

// Shown is a message as the page shows it, the data of <product>.notice.shown (contracts mankit/v5 notice.shown): the note and the display the settings gave it.
type Shown struct {
	Note
	Kind  string `json:"kind"`
	Place string `json:"place"`
	Time  string `json:"time,omitempty"` // a toast's alone
}

// ShownType ends the type of the event each message shown sends, <product>.notice.shown.
const ShownType = "notice.shown"

// SenderKey and NoticeKey are the attributes of a message's log line: who sent it, and the notice.shown event that History reads back.
const (
	SenderKey = "sender"
	NoticeKey = "notice"
)

// Notices is the notification module of an app's server: it decides how a sender's message shows, tells the page, and writes it to the log, where the bell's history is read.
type Notices struct {
	Product string // the product ID, the first part of the event's type
	// Settings is the value in effect of a notify key (Keys, or notify.as.<word>.show), as the app reads them in G-STACK-19's order; "" or nil takes the default.
	Settings func(key string) string
	Log      *slog.Logger   // the app's logger (logs.New): every message shown is one line in it
	Events   *features.List // the app's feature list, whose live events tell the page (events.Tell); nil tells none
}

var meaningForm = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Show shows the person note from sender, such as a rule's name: the settings map its meaning to a display kind, and a meaning they do not map,
// or map to no kind the module has, takes the fallback meaning's display and is logged as such. The message goes to the page as <product>.notice.shown
// and to the log as one line, both under ctx's trace, or a new one when ctx carries none, so its Technical details, event and log line share one id.
// It answers the event; a note the contract refuses (empty text, a meaning not of its form, a question given or missing against its meaning) is refused and shown nowhere.
func (n Notices) Show(ctx context.Context, sender string, note Note) (events.Event, error) {
	switch {
	case note.Text == "":
		return events.Event{}, problem.Fail(problem.TypeRefused, "empty", "a notice needs a text")
	case !meaningForm.MatchString(note.Meaning):
		return events.Event{}, problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("a notice's meaning is %q, not a lowercase word", note.Meaning))
	case (note.Meaning == Question) != (len(note.Question) > 0):
		return events.Event{}, problem.Fail(problem.TypeRefused, "out_of_range", "a notice carries a question exactly when its meaning is question")
	}
	if trace.Of(ctx) == "" {
		ctx = trace.With(ctx, trace.New())
	}
	shown, mapped := n.display(note)
	e, err := n.tell(ctx, shown)
	if err != nil {
		return events.Event{}, err
	}
	level, body := slog.LevelInfo, note.Text
	switch {
	case !mapped:
		level, body = slog.LevelWarn, fmt.Sprintf("no mapping for '%s' from %s, shown as %s", note.Meaning, sender, n.fallback())
	case note.Meaning == Warning:
		level = slog.LevelWarn
	case note.Meaning == Error:
		level = slog.LevelError
	}
	if n.Log != nil {
		n.Log.Log(ctx, level, body, slog.String(SenderKey, sender), slog.Any(NoticeKey, e))
	}
	return e, nil
}

// display is note shown as the settings say, and whether they map its meaning; one they do not takes the fallback's kind.
func (n Notices) display(note Note) (Shown, bool) {
	kind, mapped := n.kind(note.Meaning)
	if !mapped {
		if kind, _ = n.kind(n.fallback()); kind == "" {
			kind = KindStandard
		}
	}
	shown := Shown{Note: note, Kind: kind, Place: n.value(PlaceKey(kind), places)}
	if kind == KindToast {
		k, _ := settings.Find(Keys, TimeKey)
		if _, err := toastTime(k, n.setting(TimeKey)); err == nil {
			shown.Time = n.setting(TimeKey)
		} else {
			shown.Time = k.Default
		}
	}
	return shown, mapped
}

// kind is the display kind meaning is mapped to, and whether it is one the module has.
func (n Notices) kind(meaning string) (string, bool) {
	kind := n.setting(ShowKey(meaning))
	return kind, slices.Contains(kinds, kind)
}

// fallback is the fallback meaning in effect.
func (n Notices) fallback() string { return n.value(FallbackKey, meanings) }

// value is key's setting when it is one of allowed, else its default: a value the app should have refused never reaches the page.
func (n Notices) value(key string, allowed []string) string {
	if v := n.setting(key); slices.Contains(allowed, v) {
		return v
	}
	k, _ := settings.Find(Keys, key)
	return k.Default
}

// setting is key's value in effect, its default when unset.
func (n Notices) setting(key string) string {
	if n.Settings != nil {
		if v := n.Settings(key); v != "" {
			return v
		}
	}
	k, _ := settings.Find(Keys, key)
	return k.Default
}

// tell sends shown on the app's live events and answers the event; while they are off, or the app has none, the event is made here as they would make it, so the log keeps it for History all the same.
func (n Notices) tell(ctx context.Context, shown Shown) (events.Event, error) {
	f := events.Found{Type: n.Product + "." + ShownType, Subject: "notice", Data: shown, Actor: actor.Of(ctx)}
	if n.Events != nil {
		e, sent, err := events.Tell(ctx, n.Events, f)
		if err != nil || sent {
			return e, err
		}
	}
	data, err := json.Marshal(shown)
	if err != nil {
		return events.Event{}, errors.New("notice: the message is no JSON: " + err.Error())
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	return events.Event{SpecVersion: "1.0", ID: "notice-" + hex.EncodeToString(id), Source: "/" + n.Product + "/" + n.Product, Type: f.Type, Subject: f.Subject,
		Time: time.Now().UTC(), DataContentType: "application/json", Data: data, TraceParent: trace.Of(ctx), Actor: f.Actor.Name, ActorSource: f.Actor.Source}, nil
}
