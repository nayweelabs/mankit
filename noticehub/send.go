package noticehub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/trace"
)

// SendSchema is the contract of POST Path's body: a page's notice or a page question with its own choices.
const SendSchema = "mankit/v5/notice-send.schema.json"

// AskedType ends the type of the event a page question sends, <product>.notice.asked.
const AskedType = "notice.asked"

// SenderPage is who sends every message POST Path takes: the app's own page.
const SenderPage = "page"

// The kinds of POST Path's answer: the event told, a notice's notice.shown or a page question's notice.asked.
const (
	ShownKind = "NoticeShown"
	AskedKind = "NoticeAsked"
)

// Choice is one answer a page question offers: the word the page gets back and the label the person reads.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Asked is a page question as the page shows it, the data of <product>.notice.asked (contracts mankit/v5 notice.asked):
// unlike a Note's question, nothing waits on the server, so it is always a question dialog, at notify.question.place.
type Asked struct {
	Text    string   `json:"text"`
	Meaning string   `json:"meaning"`
	Details *Details `json:"details,omitempty"`
	Choices []Choice `json:"choices"`
	Kind    string   `json:"kind"`
	Place   string   `json:"place"`
}

// Send is the app's notice route, the page telling its own message through the module (contracts mankit/v5 notice-send), so the page holds no map or defaults:
// a notice is shown as Show shows a sender's, an undo notice (MeaningUndo) as ShowUndo shows it, a page question is told as <product>.notice.asked, both from SenderPage under the request's trace, its traceparent and tracestate as they came in (serve.Trace).
// It answers POST Path by default; the app names its own route as its contract does by setting the Pattern of the route Send answers, still a POST under /api/ as serve asks of a Reads route (Designer: POST /api/projects/{project}/notices), and its Config.ThingFor reads the thing from it.
// Its event names the thing the request is about as a change of it does: the source is /<product>/<thing> with the thing Events' Config.ThingFor reads from the request (events.ThingOf, ADR-S08), else Config.Thing.
// ThingFor runs once per POST, before the body is checked, so a refused body asks it too; that is accepted, as a bad answer is said once in the log.
// It answers the event told; a message whose log line would be over maxLine is refused too_large (413) before anything is logged or told (lineFits); a body the contract refuses, a question naming one choice value twice, or a text starting with a known meaning in brackets (meaningInText) is refused and shown nowhere.
// It asks nothing (Reads): a message changes nothing a person would be asked about.
// log is read on each request, because serve hands the app its logger only after the routes are built; nil, or a nil logger, means n.Log; see serve.Site.Logged.
// Only the logger is read so: Events and Settings are the app's before it builds its routes, a pointer and a function read at each message.
func (n Notices) Send(log func() *slog.Logger) serve.Route {
	return serve.Route{Pattern: http.MethodPost + " " + Path, Reads: true, Handler: func(w http.ResponseWriter, r *http.Request) {
		raw, err := serve.ReadBody(r)
		if err != nil {
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		m := n
		if log != nil {
			if l := log(); l != nil {
				m.Log = l
			}
		}
		tp, ts := serve.Trace(r)
		ctx := events.WithThing(trace.Carry(r.Context(), tp, ts), events.ThingOf(m.Events, r))
		kind, e, err := m.send(ctx, raw)
		if err != nil {
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		serve.Write(w, r, http.StatusOK, kind, e)
	}}
}

// send tells the message raw holds, checked against SendSchema, and answers the kind of the answer and the event.
func (n Notices) send(ctx context.Context, raw []byte) (string, events.Event, error) {
	if !json.Valid(raw) {
		return "", events.Event{}, problem.Fail(problem.TypeRefused, serve.ReasonNotJSON, "the body is not JSON")
	}
	var invalid *contracts.Invalid
	if err := contracts.Validate(SendSchema, raw); errors.As(err, &invalid) {
		return "", events.Event{}, problem.Fail(problem.TypeRefused, "out_of_range", "the body is not a notice nor a page question (contracts "+SendSchema+"): "+err.Error())
	} else if err != nil {
		return "", events.Event{}, err
	}
	var q Asked
	if err := json.Unmarshal(raw, &q); err != nil {
		return "", events.Event{}, err
	}
	if q.Meaning != Question {
		var note Note
		if err := json.Unmarshal(raw, &note); err != nil {
			return "", events.Event{}, err
		}
		e, err := n.Show(ctx, SenderPage, note)
		return ShownKind, e, err
	}
	seen := map[string]bool{}
	for _, c := range q.Choices {
		if seen[c.Value] {
			return "", events.Event{}, problem.Fail(problem.TypeRefused, "duplicate", fmt.Sprintf("the question gives the choice %q twice", c.Value))
		}
		seen[c.Value] = true
	}
	if err := n.meaningInText(q.Text, q.Meaning); err != nil {
		return "", events.Event{}, err
	}
	q.Kind = KindQuestion
	q.Place, _ = n.look(KindQuestion, PlaceKey(KindQuestion), TimeKey)
	e, err := n.tell(ctx, SenderPage, q.Text, q.Meaning, nil, AskedType, q)
	return AskedKind, e, err
}

// lineSlack is what a message's log line holds besides its text and data: the record's time, severity and resource, and the event's id, source, type, trace and actor.
const lineSlack = 4 * 1024

// lineFits refuses a message whose log line would be over maxLine, which History could not read back: tell, the one home of a message's lines, asks it of every message,
// a page's (Send) and one the server shows itself (Show, ShowUndo) alike (ADR-N3), before anything is logged or told.
// The line is measured as logs writes it, after its redaction, which can make a text longer ("key:a" is written "key:[redacted]"), so with the same redact.JSONIn,
// and JSON-encoded with its escaping (json.Marshal writes '<' as \u003c, six bytes): the data as the event's (under its "data" key), the text, which the data holds under "text",
// as the record's body and once more as its text attribute, which a message that falls back carries, and lineSlack for the rest.
// The data is redacted once: its text is read back from the redacted data, which redact.String, a fixpoint, gives as the logs write it, so the text is not redacted a second time to be measured.
func lineFits(data any) error {
	d, err := json.Marshal(data)
	if err != nil {
		return err
	}
	d = redact.JSONIn("data", d)
	var t struct {
		Text json.RawMessage `json:"text"`
	}
	if err := json.Unmarshal(d, &t); err != nil {
		return err
	}
	if size := len(d) + 2*len(t.Text) + lineSlack; size > maxLine {
		return problem.Fail(problem.TypeRefused, serve.ReasonTooLarge, fmt.Sprintf("the message is not shown: its log line would be about %d bytes, over the %d bytes a log line of the bell may hold; send a shorter text", size, maxLine))
	}
	return nil
}
