package notice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/problem"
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

// Send is POST Path, the page telling its own message through the module (contracts mankit/v5 notice-send), so the page holds no map or defaults:
// a notice is shown as Show shows a sender's, a page question is told as <product>.notice.asked, both from SenderPage under the request's traceparent.
// It answers the event told; a body the contract refuses, or a question naming one choice value twice, is refused and shown nowhere.
// It asks nothing (Reads): a message changes nothing a person would be asked about.
func (n Notices) Send() serve.Route {
	return serve.Route{Pattern: http.MethodPost + " " + Path, Reads: true, Handler: func(w http.ResponseWriter, r *http.Request) {
		ctx := trace.With(r.Context(), r.Header.Get("traceparent"))
		kind, e, err := n.send(ctx, r.Body)
		if err != nil {
			serve.WriteError(w, r, serve.StatusOf(err), err)
			return
		}
		serve.Write(w, r, http.StatusOK, kind, e)
	}}
}

// send tells the message body holds, checked against SendSchema, and answers the kind of the answer and the event.
func (n Notices) send(ctx context.Context, body io.Reader) (string, events.Event, error) {
	raw, err := io.ReadAll(body)
	if err != nil {
		return "", events.Event{}, problem.Fail(problem.TypeFailed, "", "the request body could not be read: "+err.Error())
	}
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
	q.Kind = KindQuestion
	q.Place, _ = n.look(KindQuestion, PlaceKey(KindQuestion), TimeKey)
	e, err := n.tell(ctx, SenderPage, q.Text, q.Meaning, nil, AskedType, q)
	return AskedKind, e, err
}
