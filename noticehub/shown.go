// Package noticehub is the bell's server parts: Notices shows a page the messages senders hand it, as the notify settings say (Show),
// takes the page's own (Send) and reads them back from the log (History). The terminal status line's Notice is package notice;
// this package links no terminal library, so a server using the bell does not carry one.
package noticehub

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/configdoc"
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

// MeaningUndo is the meaning of a message that offers to undo what the person just did, Arrange, Tidy or a group (contracts mankit/v5 notice meaning):
// it shows as the Undo after Arrange's settings say (Undo), never through notify.as.undo.show, and the page draws the Undo button itself, as nothing on the wire carries it.
const MeaningUndo = "undo"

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

// Keys are the notify settings every app adds to its own, their defaults read from the schema configdoc.MankitSchema names, their one home; notify.as.<word>.show for a new word is read by its name alone, as no list can hold every word.
// The Undo after Arrange's place and time default to its kind's place and to notify.toast.time, which Undo resolves: the schema names those x-defaults (notify-undo-place-by-kind, notify-undo-time-from-toast) and gives no value.
var Keys = []settings.Key{
	showKey(Question),
	showKey(Success),
	showKey(Info),
	showKey(Warning),
	showKey(Error),
	{Name: FallbackKey, Default: configdoc.Default(FallbackKey), Help: "the meaning a message takes when no notify.as.<word>.show maps its own: question, success, info, warning, error, or a word a notify.as.<word>.show maps; undo is read as warning, with a log line; another is refused (Check) and the last good value kept", Loaded: true, Check: checkWord},
	placeKey(KindQuestion),
	placeKey(KindToast),
	{Name: TimeKey, Default: configdoc.Default(TimeKey), Help: "how long a toast stays before it leaves", Loaded: true, Check: checkTime},
	placeKey(KindStandard),
	{Name: UndoKindKey, Default: configdoc.Default(UndoKindKey), Values: kinds, Help: "how the Undo after Arrange is shown", Loaded: true},
	{Name: UndoPlaceKey, Values: places, Help: "where the Undo after Arrange is shown; empty is the place of its kind, notify.<kind>.place", Loaded: true},
	{Name: UndoTimeKey, Help: "how long the Undo after Arrange stays when it is a toast; empty is notify.toast.time", Loaded: true, Check: checkTime},
}

// FallbackKey and TimeKey are the keys of the fallback meaning and of a toast's time.
const (
	FallbackKey = "notify.as.fallback"
	TimeKey     = "notify.toast.time"
)

// UndoKindKey, UndoPlaceKey and UndoTimeKey are the keys of how, where and how long the Undo after Arrange shows.
const (
	UndoKindKey  = "notify.arrange.undo.kind"
	UndoPlaceKey = "notify.arrange.undo.place"
	UndoTimeKey  = "notify.arrange.undo.time"
)

// ShowKey is the key that maps meaning to a display kind, notify.as.<meaning>.show.
func ShowKey(meaning string) string { return "notify.as." + meaning + ".show" }

// PlaceKey is the key of where a kind shows, notify.<kind>.place.
func PlaceKey(kind string) string { return "notify." + kind + ".place" }

func showKey(meaning string) settings.Key {
	return settings.Key{Name: ShowKey(meaning), Default: configdoc.Default(ShowKey(meaning)), Values: kinds, Help: "how a message meant as " + meaning + " is shown", Loaded: true}
}

func placeKey(kind string) settings.Key {
	return settings.Key{Name: PlaceKey(kind), Default: configdoc.Default(PlaceKey(kind)), Values: places, Help: "where a " + kind + " is shown on the page", Loaded: true}
}

// checkTime is a duration key's Check: settings.Duration, the contracts' form above zero, refused with ADR-S21's reasons as the queue's keys are.
func checkTime(k settings.Key, value string) error {
	_, err := settings.Duration(k, value)
	return err
}

// checkWord is FallbackKey's Check: a word of the meanings' form, undo among them, which fallback reads as warning; whether it maps to a kind (mapsToKind) is Check's, which sees the whole file, as a key's Check sees no other key.
func checkWord(k settings.Key, value string) error {
	if !settings.Word(value) {
		return problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("%s is %q, not a lowercase word such as %s", k.Name, value, k.Default))
	}
	return nil
}

// Check refuses text, a whole config.yaml about to be written at path, in either form, where a notify key holds a value Set would refuse (settings.CheckText),
// or notify.as.fallback is a meaning the app cannot show: neither undo, which fallback reads as warning, nor a word that maps to a kind (mapsToKind) by text's notify.as.<word>.show or its default (contracts mankit/v5 app-config), refused out_of_range as a Problem at its line.
// An app's config door check (settings.Door.Check) calls it, as it does settings.CheckText, so a write it refuses writes nothing and the last good value stays in effect.
func Check(path string, text []byte) error {
	if err := settings.CheckText(path, text, Keys); err != nil {
		return err
	}
	doc, err := configdoc.Parse(path, text)
	if err != nil {
		return err
	}
	m := configdoc.Keys(doc.Content[0])
	if m == nil {
		return nil
	}
	v := configdoc.Lookup(m, FallbackKey)
	// A null or empty fallback is unset and takes its default, as settings.CheckText and Load read it (configdoc.Unset).
	if configdoc.Unset(v) || v.Kind != yaml.ScalarNode || v.Value == MeaningUndo {
		return nil
	}
	// A null or empty show is unset and takes its default, as settings.CheckText and Load read it (configdoc.Unset).
	inText := Notices{Settings: func(key string) string {
		if show := configdoc.Lookup(m, key); !configdoc.Unset(show) && show.Kind == yaml.ScalarNode {
			return show.Value
		}
		return ""
	}}
	if _, ok := mapsToKind(v.Value, inText.setting); ok {
		return nil
	}
	p := problem.Fail(problem.TypeRefused, "out_of_range", fmt.Sprintf("%s is %q, which is not one of %s and which no %s maps to one of %s",
		FallbackKey, v.Value, strings.Join(meanings, ", "), ShowKey(v.Value), strings.Join(kinds, ", ")))
	p.At = []problem.Place{{Line: v.Line}}
	return fmt.Errorf("%s: %w", path, p)
}

// Note is what a sender hands the module: plain text, a meaning and, when it has any, technical details; its trace comes with the sender's context.
// It is contracts mankit/v5 notice but for one thing: the Go Note takes an empty meaning as none given, as rule-kit/v2's left-out as, and Show fills it in
// before the contract's checks, so the shown event always carries a word of the contract's form.
type Note struct {
	Text string `json:"text"`
	// Meaning is what the message means to the person, a lowercase word; "" is none given, which Show replaces with the fallback meaning in effect.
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
	// ShownAs is the meaning shown when the note fell back, the fallback meaning, always a meaning and never a kind; "" when it did not fall back.
	ShownAs string `json:"shownAs,omitempty"`
	Kind    string `json:"kind"`
	Place   string `json:"place"`
	Time    string `json:"time,omitempty"` // a toast's alone
}

// ShownType ends the type of the event each message shown sends, <product>.notice.shown.
const ShownType = "notice.shown"

// SenderKey, NoticeKey and TextKey are the attributes of a message's log line: who sent it, the notice.shown event that History reads back, and, on a line about a fallback, the note's text.
const (
	SenderKey = "sender"
	NoticeKey = "notice"
	TextKey   = "text"
)

// Notices is the notification module of an app's server: it decides how a sender's message shows, tells the page, and writes it to the log, where the bell's history is read.
type Notices struct {
	Product string // the product ID, the first part of the event's type
	// Settings is the value in effect of a notify key (Keys, or notify.as.<word>.show), as the app reads them in G-STACK-19's order; "" or nil takes the default.
	Settings func(key string) string
	Log      *slog.Logger   // the app's logger (logs.New): every message shown is one line in it
	Events   *features.List // the app's feature list, whose live events tell the page (events.TellEvent); nil tells none, and the event is built as events builds it all the same
}

// Show shows the person note from sender, such as a rule's name: the settings map its meaning to a display kind, and a meaning they do not map,
// or map to no kind the module has, takes the fallback meaning's display and is logged as such. The message goes to the page as <product>.notice.shown
// and to the log as one line, both under ctx's trace, or a new one when ctx carries none, so its Technical details, event and log line share one id.
// A note with no meaning ("") is one whose sender gave none, such as a rule with no as: it takes the fallback meaning in effect (fallback) as its own,
// before the checks, so the page and the event carry that word; it is no fallback, so it is logged as one ordinary line at that meaning's level, which, when the fallback is undo read as warning, says so at warn.
// When the fallback in effect is question, such a note needs a question as every question does, and its refusal names the fallback.
// The event's source is /<product>/<thing> with the thing ctx names (events.WithThing), such as the project the note is about, else Events' Config.Thing, /<product>/<product> by default; one events does not take is refused (events.ErrNotAThing).
// It answers the event; a note the contract refuses (empty text, a meaning given that is not of its form, a question given or missing against its meaning)
// or one whose text starts with a known meaning in brackets (meaningInText) is refused and shown nowhere, and so is one whose log line would be over maxLine, too_large (lineFits), as History could not read it back.
func (n Notices) Show(ctx context.Context, sender string, note Note) (events.Event, error) {
	filled := note.Meaning == ""
	var undo bool
	if filled {
		note.Meaning, _, _, undo = n.fallback()
	}
	switch {
	case note.Text == "":
		return events.Event{}, problem.Fail(problem.TypeRefused, "empty", "a notice needs a text")
	case !settings.Word(note.Meaning):
		return events.Event{}, problem.Fail(problem.TypeRefused, "wrong_type", fmt.Sprintf("a notice's meaning is %q, not a lowercase word", note.Meaning))
	case filled && (note.Meaning == Question) != (len(note.Question) > 0):
		return events.Event{}, problem.Fail(problem.TypeRefused, "out_of_range", fmt.Sprintf("a notice with no meaning takes the fallback meaning (%s), here %q, and carries a question exactly when that is question", FallbackKey, note.Meaning))
	case (note.Meaning == Question) != (len(note.Question) > 0):
		return events.Event{}, problem.Fail(problem.TypeRefused, "out_of_range", "a notice carries a question exactly when its meaning is question")
	}
	if err := n.meaningInText(note.Text, note.Meaning); err != nil {
		return events.Event{}, err
	}
	shown, fell := n.display(note)
	if undo {
		if fell == nil {
			fell = &fallen{}
		}
		fell.undo = true
	}
	return n.tell(ctx, sender, note.Text, note.Meaning, fell, ShownType, shown)
}

// ShowUndo shows the person text from sender with meaning undo, the offer to undo what they just did: Show with MeaningUndo, so it takes the Undo after Arrange's
// kind, place and time (Undo), standard when that kind is question as it carries no question (noQuestion), never falls back, and goes to the page as <product>.notice.shown, about ctx's thing as Show's is, and to the log as one line under ctx's trace.
// It serves the page's undo notice, which the page posts through Send under its own traceparent after Arrange, Tidy or a group, holding the Undo button by that trace;
// the server and the CLI send none. An empty text, one starting with a known meaning in brackets (meaningInText), or one whose log line would be over maxLine (lineFits) is refused and shown nowhere.
func (n Notices) ShowUndo(ctx context.Context, sender, text string) (events.Event, error) {
	return n.Show(ctx, sender, Note{Text: text, Meaning: MeaningUndo})
}

// meaningInText refuses text that starts, or one of whose lines starts, after any space or invisible format character (zero width, BOM, bidi marks), with a meaning the module knows in brackets,
// in any case, such as "[warning] Card 12 is blocked" (ADR-N5):
// a meaning written into the text hides a code in what a person reads, so a sender gives it as the meaning. The one home of the rule: Show checks it, so ShowUndo and Send's notices do, and Send's page question.
// A bracket is the ASCII one or the full-width one (［warning］), and the word in it is read without its format characters and the spaces around it ("[war\u200bning]"), as a person reads both the same.
// Known is the five meanings, undo, a word a notify.as.<word>.show sets, the fallback meaning in effect and the message's own meaning: meanings are open words (ADR-N5),
// so a bracket no setting knows, such as "[draft-7]", is the person's text and passes, as do brackets later in a line.
// Known asks only whether a word is set, not whether it maps to a kind: it is not the maps-to-kind rule (mapsToKind).
func (n Notices) meaningInText(text, meaning string) error {
	for i, line := range strings.FieldsFunc(text, lineBreak) {
		bracket, word, ok := bracketAtStart(line)
		if !ok || !settings.Word(word) {
			continue
		}
		fallback, _, _, _ := n.fallback()
		if !slices.Contains(meanings, word) && word != MeaningUndo && word != fallback && word != meaning && n.setting(ShowKey(word)) == "" {
			continue
		}
		where := "a notice's text" // its first line, line breaks before it or not
		if i > 0 {
			where = "a line of a notice's text"
		}
		return problem.Fail(problem.TypeRefused, "out_of_range", fmt.Sprintf("%s starts with %q: give the meaning as its meaning, not in the text", where, bracket))
	}
	return nil
}

// lineBreak is a rune that ends a line of a notice's text as a page shows it.
func lineBreak(r rune) bool {
	return r == '\n' || r == '\r' || r == '\v' || r == '\f' || r == '\u0085' || r == '\u2028' || r == '\u2029'
}

// bracketAtStart is the bracket line starts with, after any space or format character, as written, and the word in it in lowercase, without its format characters and the spaces around it;
// ok is false when line starts with none closed. Either bracket opens and either closes, ASCII or full-width.
func bracketAtStart(line string) (bracket, word string, ok bool) {
	line = strings.TrimLeftFunc(line, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) })
	var rest string
	if rest, ok = strings.CutPrefix(line, "["); !ok {
		if rest, ok = strings.CutPrefix(line, "［"); !ok {
			return "", "", false
		}
	}
	end := strings.IndexAny(rest, "]］")
	if end < 0 {
		return "", "", false
	}
	_, size := utf8.DecodeRuneInString(rest[end:])
	inner := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, rest[:end])
	return line[:len(line)-len(rest)+end+size], strings.ToLower(strings.TrimSpace(inner)), true
}

// fallback is the one home of the fallback meaning in effect and its kind: FallbackKey's setting (fallbackSetting) when it is a word that maps to a kind (mapsToKind),
// else the key's default when one maps it, else standard with the setting's word, or the default when it is none: the meaning is always a meaning; set says whether the setting was taken.
// undo set there is read as warning, and undo says so (fallbackSetting): it offers to undo what the person did, which only a sender that asks for it means,
// so a note with no meaning or an unmapped one never gets an Undo.
func (n Notices) fallback() (meaning, kind string, set, undo bool) {
	v, undo := n.fallbackSetting()
	if settings.Word(v) {
		if kind, ok := n.kind(v); ok {
			return v, kind, true, undo
		}
	}
	k, _ := settings.Find(Keys, FallbackKey)
	if kind, ok := n.kind(k.Default); ok {
		return k.Default, kind, false, undo
	}
	if settings.Word(v) {
		return v, KindStandard, false, undo
	}
	return k.Default, KindStandard, false, undo
}

// fallbackSetting is FallbackKey's setting with undo read as warning (D1034), and whether it read undo, which tell says in each note's line (undoWhy).
func (n Notices) fallbackSetting() (string, bool) {
	if v := n.setting(FallbackKey); v != MeaningUndo {
		return v, false
	}
	return Warning, true
}

// undoWhy is what a note's log line says when notify.as.fallback is undo, read as warning (fallbackSetting).
const undoWhy = "notify.as.fallback is 'undo', which is the offer to undo and never a fallback"

// noQuestionWhy is what a note's log line says when its display would be a question but it carries none, so it is drawn as standard (display, D1045).
const noQuestionWhy = "shown as standard: the question kind needs a question"

// tell sends data to the page as <product>.<typ> and writes it to the log as one line from sender, after a warn line saying why when the fallback maps to no kind,
// both under ctx's trace, or a new one: the one home of a message's event and log lines, a notice's and a page question's alike.
// When the fallback is undo read as warning, the note's own line says so at warn, with the why of a fallback mapped to no kind when there is one: one line per note.
// So does a note drawn as standard because its display would be a question it does not carry (fallen.noQuestion).
// A message whose log line would be over maxLine is refused too_large (lineFits) and neither told nor logged.
func (n Notices) tell(ctx context.Context, sender, text, meaning string, fell *fallen, typ string, data any) (events.Event, error) {
	if err := lineFits(data); err != nil {
		return events.Event{}, err
	}
	if trace.Of(ctx) == "" {
		ctx = trace.With(ctx, trace.New())
	}
	e, _, err := events.TellEvent(ctx, n.Events, events.Found{Type: n.Product + "." + typ, Subject: "notice", Data: data})
	if err != nil {
		return events.Event{}, err
	}
	if n.Log == nil {
		return e, nil
	}
	var why string
	if fell != nil && fell.key != "" {
		why = "which no notify.as.<word>.show maps"
		if fell.key != FallbackKey {
			why = "which is no display kind"
		}
		why = fmt.Sprintf("%s is '%s', %s", fell.key, fell.value, why)
		if !fell.undo {
			n.Log.Log(ctx, slog.LevelWarn, why+"; shown as "+fell.shown, slog.String(SenderKey, sender))
		}
	}
	level, body, attrs := slog.LevelInfo, text, []any{slog.String(SenderKey, sender), slog.Any(NoticeKey, e)}
	switch {
	case fell != nil && fell.meaning != "":
		level, body = slog.LevelWarn, fmt.Sprintf("no mapping for '%s' from %s, shown as %s", meaning, sender, fell.shown)
		attrs = append(attrs, slog.String(TextKey, text))
	case meaning == Warning:
		level = slog.LevelWarn
	case meaning == Error:
		level = slog.LevelError
	}
	if fell != nil && (fell.undo || fell.noQuestion) {
		if fell.meaning == "" {
			attrs = append(attrs, slog.String(TextKey, text))
		}
		if fell.undo {
			body += "; " + undoWhy
			if why != "" {
				body += "; " + why
			}
		}
		if fell.noQuestion {
			body += "; " + noQuestionWhy
		}
		level = max(level, slog.LevelWarn)
	}
	n.Log.Log(ctx, level, body, attrs...)
	return e, nil
}

// fallen is how a message's display was read from the fallback: meaning, the fallback meaning a note the settings do not map takes (ShownAs), "" for a note
// with no meaning, which takes it as its own; shown, what the log says it is shown as, that meaning, or standard when it maps to no kind; the key whose value the
// why names when the fallback maps to no kind: notify.as.fallback, a word no notify.as.<word>.show maps, or that word's notify.as.<word>.show, set to no kind;
// undo, whether notify.as.fallback is undo read as warning; and noQuestion, whether the display would be a question the note does not carry, so it is standard.
type fallen struct {
	meaning    string
	shown      string
	key        string
	value      string
	undo       bool
	noQuestion bool
}

// display is note shown as the settings say, and, when they do not map its meaning, how it fell back: to the fallback meaning's kind,
// else, when the fallback maps to no kind, to its default's, else standard, the fallback meaning named in ShownAs either way. A note of meaning undo takes Undo's display and never falls back.
// A display of kind question for a note that carries no question, through the fallback, a notify.as.<word>.show or Undo's kind, is standard, at standard's place, ShownAs kept (noQuestion, D1045, D1047).
func (n Notices) display(note Note) (Shown, *fallen) {
	if note.Meaning == MeaningUndo {
		shown := Shown{Note: note}
		shown.Kind, shown.Place, shown.Time = n.Undo()
		var fell *fallen
		if shown.Kind, fell = noQuestion(note, shown.Kind, nil); fell != nil {
			shown.Place, shown.Time = n.look(shown.Kind, PlaceKey(shown.Kind), TimeKey)
		}
		return shown, fell
	}
	kind, mapped := n.kind(note.Meaning)
	var fell *fallen
	if !mapped {
		meaning, k, set, undo := n.fallback()
		kind = k
		fell = &fallen{meaning: meaning, shown: meaning, undo: undo}
		if _, ok := n.kind(meaning); !ok {
			fell.shown = KindStandard
		}
		if !set {
			v, _ := n.fallbackSetting()
			fell.key, fell.value = FallbackKey, v
			if s := n.setting(ShowKey(v)); s != "" {
				fell.key, fell.value = ShowKey(v), s
			}
		}
	}
	kind, fell = noQuestion(note, kind, fell)
	shown := Shown{Note: note, Kind: kind}
	if fell != nil {
		shown.ShownAs = fell.meaning
	}
	shown.Place, shown.Time = n.look(kind, PlaceKey(kind), TimeKey)
	return shown, fell
}

// noQuestion is the one home of the rule that a question kind needs a question (D1045, D1047): kind question for a note that carries none is standard,
// and fell, made when nil, says so (fallen.noQuestion); any other kind, or a note with its question, keeps kind and fell.
func noQuestion(note Note, kind string, fell *fallen) (string, *fallen) {
	if kind != KindQuestion || len(note.Question) > 0 {
		return kind, fell
	}
	if fell == nil {
		fell = &fallen{}
	}
	fell.noQuestion = true
	return KindStandard, fell
}

// Undo is how the Undo after Arrange shows as the settings say, the one home of its derived defaults: its kind (notify.arrange.undo.kind), its place, the kind's place when
// notify.arrange.undo.place is unset, and, a toast's alone, its time, notify.toast.time when notify.arrange.undo.time is unset. It is the display of every message of meaning undo (ShowUndo).
func (n Notices) Undo() (kind, place, time string) {
	kind = n.value(UndoKindKey, kinds)
	place, time = n.look(kind, UndoPlaceKey, UndoTimeKey)
	return kind, place, time
}

// look is where kind shows and, a toast's alone, how long: placeKey's and timeKey's settings when they are good, else the kind's place and notify.toast.time; a value the app should have refused never reaches the page.
func (n Notices) look(kind, placeKey, timeKey string) (place, time string) {
	place = n.value(PlaceKey(kind), places)
	if v := n.setting(placeKey); slices.Contains(places, v) {
		place = v
	}
	if kind != KindToast {
		return place, ""
	}
	for _, key := range []string{timeKey, TimeKey} {
		k, _ := settings.Find(Keys, key)
		if v := n.setting(key); v != "" {
			if _, err := settings.Duration(k, v); err == nil {
				return place, v
			}
		}
	}
	k, _ := settings.Find(Keys, TimeKey)
	return place, k.Default
}

// kind is the display kind meaning is mapped to in the settings in effect, and whether it is one the module has (mapsToKind).
func (n Notices) kind(meaning string) (string, bool) { return mapsToKind(meaning, n.setting) }

// mapsToKind is the one home of the rule that a word maps to a display kind: show, a key's value with its default when unset, gives the word's notify.as.<word>.show,
// and ok says whether that is one of the kinds. Check asks it of the fallback in a config.yaml about to be written, fallback and display of the settings in effect;
// undo as a fallback is outside it, read as warning (fallbackSetting).
func mapsToKind(word string, show func(key string) string) (kind string, ok bool) {
	kind = show(ShowKey(word))
	return kind, slices.Contains(kinds, kind)
}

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
