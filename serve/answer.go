// Package serve is the server every app shares: the guard, the contract, the answers, one trace per piece of work (Trace, TraceOf, WithTrace), asking before a change, and serve --detach with server list, server stop and server link.
package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.naywee.com/contracts/v2"
	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/internal/forms"
	"go.naywee.com/mankit/v5/problem"
)

// App is what an app tells serve about itself.
type App struct {
	ID        string     // the product ID: source.app, apiVersion, the cookie name
	Command   string     // the CLI's name, such as e-designer; empty is ID
	Title     string     // the app's name people read, such as Designer; empty is ID
	Version   string     // the app's version
	Contracts []Contract // the contract versions it answers, each with its envelope, oldest first; the last is the default
	Addr      string     // the address serve binds by default, such as 127.0.0.1:7480
	DataFlag  string     // the flag, without its dashes, that names where the app's data is, such as project, for mcp's help; empty for an app that needs none
	Carrier   string     // the product that carries this app, such as a library answering in its own form inside a product: source.app names it; empty is ID
}

// Contract is one contract version an app answers, the org word its answers' apiVersion starts with, and the envelope they come in.
// Org is the word contracts names this version with, the one home of its name: naywee for every new contract version; a released one keeps its word, such as elderlygate, until its next version (CT-RULE-1).
// Envelope is "v1" (ran, error/v1 items), "v2" (source, problem/v1), "v3" (source, problem/v2, with version/v2 and question/v2) or "v4" (v3's shape, problem/v3); empty is "v1", so a plain {Version: "v1", Org: "elderlygate"} stays on today's envelope.
// An answer contracts gives on an older envelope than its contract's stays on it (ownEnvelope): on envelope/v4, mankit's own answers, the version and the question stay on envelope/v3.
// A contract an app has released keeps its shape (CT-RULE-1), so an app moves to a newer envelope with its next contract version.
// A new envelope is a new Envelope value, never a new field.
// Handler, Commands and a Printer refuse an App whose contracts break this: an envelope serve does not write, a mankit set its envelope has not, a version given twice, no Org, an envelope going back, or, for an app contracts knows, an answer form contracts apiversion/v2 does not list; Encode refuses an answer whose apiVersion is not <org>/<app>/<family>/v<n>.
type Contract struct {
	Version  string
	Org      string
	Envelope string
	// Mankit is the mankit set the contract's mankit answers (FeatureList, LicenseShow) meet, "v4", "v5" or "v6" on envelope/v3 and "v6" or "v7" on envelope/v4, the contract's to say as a released one keeps its shape (CT-RULE-1); empty is its envelope's released set (mankitSets).
	Mankit string
}

// contractVersion is the form of a contract version (contracts envelope ran.contract).
var contractVersion = regexp.MustCompile(`^v[0-9]+$`)

// orgWord is the form of the first part of an apiVersion (contracts envelope apiVersion).
var orgWord = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// apiVersionForm is the form of every apiVersion (contracts envelope apiVersion).
var apiVersionForm = regexp.MustCompile(`^[a-z][a-z0-9-]*/[a-z][a-z0-9-]*/[a-z][a-z0-9-]*/v[0-9]+$`)

// appForms are the answer forms contracts apiversion/v2 lists, <org>/<app>/app/<v>, by app: the one home of each contract version's name.
var appForms = sync.OnceValues(func() (map[string][]string, error) {
	raw, err := contracts.FS.ReadFile("apiversion/v2/forms.yaml")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Forms []struct {
			New string `yaml:"new"`
		} `yaml:"forms"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("contracts apiversion/v2 forms.yaml: %w", err)
	}
	out := map[string][]string{}
	for _, f := range doc.Forms {
		if parts := strings.Split(f.New, "/"); len(parts) == 4 && parts[2] == "app" {
			out[parts[1]] = append(out[parts[1]], f.New)
		}
	}
	return out, nil
})

// envelopes are the envelopes serve writes, oldest first; each has its branch in Envelope.MarshalJSON, and a test fails when one has none.
var envelopes = []string{"v1", "v2", "v3", "v4"}

// mankitSets are the mankit sets serve answers in on each envelope, the released set first, which an empty Contract.Mankit answers:
// mankit/v1 on envelope/v1, mankit/v3 (or mankit/v2 where v3 has none) on envelope/v2, mankit/v4, mankit/v5 (or mankit/v4 where v5 has none) or mankit/v6 (its ConfigList, mankit/v5's other answers: mankitset.HasV5) on envelope/v3,
// and mankit/v6 on envelope/v4, its answers still on envelope/v3 (ownEnvelope), or mankit/v7, whose answers are on envelope/v4.
var mankitSets = map[string][]string{"v1": {"v1"}, "v2": {"v3"}, "v3": {"v4", "v5", "v6"}, "v4": {"v6", "v7"}}

// ownSchemaForms are the forms of the answers every app gives in contracts' own words, by kind: their schema names the envelope they come in (ownEnvelope).
var ownSchemaForms = map[string]string{VersionKind: VersionAPIVersion, QuestionKind: QuestionAPIVersion}

// mankitFiles are mankit's answers whose contracts file their kind does not name, by kind: contracts names CommandList's file "commands", not command-list, and has it in mankit/v4 only, on envelope/v3.
var mankitFiles = map[string]string{CommandsKind: "mankit/v4/commands.schema.json"}

// envelopeRef is the envelope an answer's schema builds on, its first allOf.
var envelopeRef = regexp.MustCompile(`(?:^|/)envelope/(v[0-9]+)/envelope\.schema\.json$`)

// ownEnvelopes keeps ownEnvelope's answer for each mankit set and kind, as contracts never changes while the app runs.
var ownEnvelopes sync.Map

// ownEnvelope is the envelope contracts gives an answer of kind in mankit set set, as its schema names it: the version answer's and the question's own (ownSchemaForms),
// else mankit's answer in set, or in the set before it where set has none, down to mankit/v4, as contracts DesignerSchema finds it; empty for an answer that is not mankit's, such as the app's own or an Error.
// The floor at mankit/v4 and the mankit-first order copy contracts' mankitOf and DesignerSchema, which are not exported: if contracts moves either, this must move with it.
// The risk: an app's own kind named like a mankit answer, as mankit/v4 has one of that name, is taken for mankit's and answered on envelope/v3.
func ownEnvelope(set, kind string) string {
	key := set + " " + kind
	if e, ok := ownEnvelopes.Load(key); ok {
		return e.(string)
	}
	var schemas []string
	if form, ok := ownSchemaForms[kind]; ok {
		parts := strings.Split(form, "/")
		schemas = []string{parts[2] + "/" + parts[3] + "/" + parts[2] + ".schema.json"}
	}
	n, _ := strconv.Atoi(strings.TrimPrefix(set, "v"))
	for ; n >= 4; n-- {
		schemas = append(schemas, contracts.MankitSchema("v"+strconv.Itoa(n), kind))
	}
	// After the sets, so a newer set that names the kind's file, such as mankit/v7 command-list, wins over mankit/v4's commands.
	if file, ok := mankitFiles[kind]; ok {
		schemas = append(schemas, file)
	}
	e := ""
	for _, schema := range schemas {
		raw, err := contracts.FS.ReadFile(schema)
		if err != nil {
			continue
		}
		var doc struct {
			AllOf []struct {
				Ref string `json:"$ref"`
			} `json:"allOf"`
		}
		if json.Unmarshal(raw, &doc) == nil && len(doc.AllOf) > 0 {
			if m := envelopeRef.FindStringSubmatch(doc.AllOf[0].Ref); m != nil {
				e = m[1]
				break
			}
		}
	}
	ownEnvelopes.Store(key, e)
	return e
}

// mankit is c's mankit set, its envelope's released one when it names none.
func (c Contract) mankit() string {
	if sets, ok := mankitSets[c.envelope()]; ok && c.Mankit == "" {
		return sets[0]
	}
	return c.Mankit
}

// envelope is c's envelope, "v1" when it names none.
func (c Contract) envelope() string {
	if c.Envelope == "" {
		return "v1"
	}
	return c.Envelope
}

// versions are the contract versions the app answers, oldest first.
func (a App) versions() []string {
	out := make([]string, len(a.Contracts))
	for i, c := range a.Contracts {
		out[i] = c.Version
	}
	return out
}

// The reasons serve gives with a type; problem/v2 says what each means.
const (
	ReasonToken            = "token"
	ReasonHost             = "host"
	ReasonPlainHTTP        = "plain_http"
	ReasonOrigin           = "origin"
	ReasonNotJSON          = "not_json"
	ReasonUnconfirmed      = "unconfirmed"
	ReasonConfigUnreadable = "config_unreadable"
	ReasonCoreNeedsValues  = "core_needs_values"
	ReasonTooLarge         = "too_large"
	ReasonCLIOnly          = "cli_only"   // the command of the route, or of the request (Route.Command or Commands), is CLI only on this machine (CLIOnlyVariable)
	ReasonBusy             = "busy"       // /mcp runs as many tool calls as it takes at once, and this one is past them
	ReasonWrongArgs        = "wrong_args" // a call gives two inputs that exclude each other, such as a tool's text and the flag it reads in place of
	// servers --check: no server is listed, or one listed does not answer.
	ReasonNoneListed   = "none_listed"
	ReasonNotAnswering = "not_answering"
	// A server cannot keep its history within its limits (ADR-E10): it cannot delete the old log files or event segments its limits no longer keep, or cannot open its data folder for its event history; it goes on, and the next clean tries again.
	ReasonRetentionFailed = "retention_failed"
)

// Source says where an answer comes from; contracts envelope/v3 describes each field and why it exists, and envelope/v1 names it ran.
type Source struct {
	Name     string `json:"name"`
	App      string `json:"app"`
	Version  string `json:"version"`
	Contract string `json:"contract"`
}

// Envelope is every answer, from the CLI and from HTTP alike, in the envelope its contract names: envelope/v4, v3, v2 or v1.
type Envelope struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Source     Source            `json:"source"`
	Data       any               `json:"data"`
	Errors     []problem.Problem `json:"errors"`

	form      string   // the envelope it is written in, one of envelopes; empty is v3
	supported []string // the contracts an error/v1 unsupported_contract lists
}

// APIVersion is the apiVersion of the app's answers in contract: <org>/<id>/app/<contract>, with the Org its Contract names.
// Only a contract Contract has taken reaches it; any other, as for an answer made outside Handler, starts with naywee, the word of every new form.
func (a App) APIVersion(contract string) string {
	org := "naywee"
	if i := slices.IndexFunc(a.Contracts, func(c Contract) bool { return c.Version == contract }); i >= 0 {
		org = a.Contracts[i].Org
	}
	return org + "/" + a.ID + "/app/" + contract
}

// Contract is the contract to answer when a reader asks for asked (--contract or Accept-Contract): the default when asked is empty, else asked if the app answers it.
func (a App) Contract(asked string) (string, error) {
	if asked == "" {
		return a.Contracts[len(a.Contracts)-1].Version, nil
	}
	if slices.Contains(a.versions(), asked) {
		return asked, nil
	}
	return "", problem.Fail(problem.TypeUnsupportedContract, "", fmt.Sprintf("%s does not answer contract %s; it answers %s", a.command(), asked, strings.Join(a.versions(), ", ")))
}

// form is the envelope contract is answered in, as its Contract names.
// Only a contract Contract has taken reaches it; any other, as for an answer made outside Handler, is answered in v1, the envelope every reader reads.
func (a App) form(contract string) string {
	i := slices.IndexFunc(a.Contracts, func(c Contract) bool { return c.Version == contract })
	if i < 0 {
		return "v1"
	}
	return a.Contracts[i].envelope()
}

// inForms is data holding mankit's own files, such as a server list's records, that gives a copy with each file's apiVersion mapped by f; an answer shows them in the naywee forms on envelope/v3 and after, the released ones before it (every mankit set of an envelope names the same forms: Contract.Mankit).
type inForms interface {
	WithForms(f func(apiVersion string) string) any
}

// inReleased is data with a field only its form on envelope/v3 and after has, such as a CLI-only command's variable, that gives its copy without it for the released forms before it.
type inReleased interface {
	Released() any
}

// inMankit is data with a field only some mankit sets have, such as license show's count of pro features, that gives its copy in the set its contract answers (Contract.Mankit).
type inMankit interface {
	ForMankit(set string) any
}

// mankit is the mankit set contract is answered in, as its Contract names it; any other contract, as for form, is answered in v1's.
func (a App) mankit(contract string) string {
	i := slices.IndexFunc(a.Contracts, func(c Contract) bool { return c.Version == contract })
	if i < 0 {
		return "v1"
	}
	return a.Contracts[i].mankit()
}

// nayweeForms is whether an answer in envelope form takes the naywee forms: envelope/v3 and every envelope after it do.
func nayweeForms(form string) bool {
	return slices.Index(envelopes, form) >= slices.Index(envelopes, "v3")
}

// Answer is a good answer of kind about the thing name (empty is the app's ID), in contract: in its envelope, or the older one contracts gives the answer in (ownEnvelope).
func (a App) Answer(name, contract, kind string, data any) Envelope {
	if name == "" {
		name = a.ID
	}
	form := a.form(contract)
	if own := ownEnvelope(a.mankit(contract), kind); own != "" && slices.Index(envelopes, own) < slices.Index(envelopes, form) {
		form = own
	}
	naywee := nayweeForms(form)
	if d, ok := data.(inReleased); ok && !naywee {
		data = d.Released()
	}
	if d, ok := data.(inMankit); ok {
		data = d.ForMankit(a.mankit(contract))
	}
	if files, ok := data.(inForms); ok {
		mapped := forms.Released
		if naywee {
			mapped = forms.Next
		}
		data = files.WithForms(mapped)
	}
	app := a.ID
	if a.Carrier != "" {
		app = a.Carrier
	}
	return Envelope{
		APIVersion: a.APIVersion(contract),
		Kind:       kind,
		Source:     Source{Name: name, App: app, Version: a.Version, Contract: contract},
		Data:       data,
		Errors:     []problem.Problem{},
		form:       form,
		supported:  a.versions(),
	}
}

// Failure is the answer that carries err: each of problem.Problems in errors, its own place and detail kept; an error that is not a *Problem is a Problem of type failed.
// The answer's kind is Error in both envelopes: it says the answer failed, and each Problem in errors says why, so the two words never name one thing.
func (a App) Failure(name, contract string, err error) Envelope {
	env := a.Answer(name, contract, "Error", nil)
	var many problem.Problems
	if !errors.As(err, &many) {
		env.Errors = []problem.Problem{problemOf(err)}
		return env
	}
	env.Errors = make([]problem.Problem, len(many))
	for i, p := range many {
		env.Errors[i] = problemOf(p)
	}
	return env
}

// problemOf is err as the Problem an answer carries: its own when it is a *Problem, else one of type failed, filled in as problem/v2 asks.
func problemOf(err error) problem.Problem {
	p := problem.Fail(problem.TypeFailed, "", err.Error())
	if errors.As(err, &p) {
		copied := *p
		p = &copied
	}
	p.APIVersion, p.Kind = problem.APIVersion, problem.Kind
	if p.Detail == "" {
		p.Detail = strings.TrimSuffix(p.Type+": "+p.Reason, ": ")
	}
	// A place must say at least one thing (problem/v2), so an empty one is dropped.
	p.At = slices.DeleteFunc(slices.Clone(p.At), func(at problem.Place) bool { return at == (problem.Place{}) })
	if len(p.At) == 0 {
		p.At = nil
	}
	return *p
}

// codeOf is the error/v1 code a Problem had before Problems: the owner's words back from type and reason, else the reason, else the type.
func codeOf(p problem.Problem) string {
	switch {
	case p.Type == problem.TypeRefused && p.Reason == ReasonToken:
		return "token_refused"
	case p.Type == problem.TypeRefused && p.Reason == ReasonHost:
		return "host_refused"
	case p.Type == problem.TypeRefused && p.Reason == ReasonOrigin:
		return "origin_refused"
	case p.Reason != "":
		return p.Reason
	}
	return p.Type
}

// errorV1 is a Problem as contracts error/v1 writes it, for a contract still on envelope/v1.
type errorV1 struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Code       string   `json:"code"`
	Message    string   `json:"message"`
	At         *atV1    `json:"at,omitempty"`
	Supported  []string `json:"supported,omitempty"`
}

type atV1 struct {
	File  string `json:"file,omitempty"`
	Field string `json:"field,omitempty"`
}

// MarshalJSON writes the envelope its contract names, so an app's released contract keeps its bytes; one branch for each of envelopes.
// envelope/v2, v3 and v4 are one shape, each Problem in the form its envelope names.
func (e Envelope) MarshalJSON() ([]byte, error) {
	type plain Envelope
	switch e.form {
	case "v4":
		return json.Marshal(plain(e.problemsIn(problem.V3APIVersion)))
	case "", "v3":
		return json.Marshal(plain(e.problemsIn(problem.APIVersion)))
	case "v2":
		return json.Marshal(plain(e.problemsIn(problem.ReleasedAPIVersion)))
	case "v1":
		return e.v1JSON()
	}
	return nil, fmt.Errorf("serve: no writer for envelope %q", e.form)
}

// problemsIn is e with each Problem in errors given apiVersion, as a decoded answer may hold another envelope's.
func (e Envelope) problemsIn(apiVersion string) Envelope {
	e.Errors = slices.Clone(e.Errors)
	for i := range e.Errors {
		e.Errors[i].APIVersion = apiVersion
	}
	return e
}

// v1JSON is e as envelope/v1: ran, and error/v1 items with the code each refusal had before Problems.
func (e Envelope) v1JSON() ([]byte, error) {
	out := struct {
		APIVersion string    `json:"apiVersion"`
		Kind       string    `json:"kind"`
		Ran        Source    `json:"ran"`
		Data       any       `json:"data"`
		Errors     []errorV1 `json:"errors"`
	}{APIVersion: e.APIVersion, Kind: e.Kind, Ran: e.Source, Data: e.Data, Errors: []errorV1{}}
	for _, p := range e.Errors {
		item := errorV1{APIVersion: e.APIVersion, Kind: "Error", Code: codeOf(p), Message: p.Detail}
		if len(p.At) > 0 && (p.At[0].File != "" || p.At[0].Path != "") {
			item.At = &atV1{File: p.At[0].File, Field: p.At[0].Path}
		}
		if item.Code == problem.TypeUnsupportedContract {
			item.Supported = e.supported
		}
		out.Errors = append(out.Errors, item)
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads envelope/v4, v3 and v2, and envelope/v1 through contracts' upgrade step, so a reader such as servers reads an app that has not moved yet.
// What it reads is one value either way: encoded again, a decoded answer comes out as envelope/v3.
func (e *Envelope) UnmarshalJSON(b []byte) error {
	var probe struct {
		Ran json.RawMessage `json:"ran"`
	}
	if err := json.Unmarshal(b, &probe); err != nil {
		return err
	}
	if probe.Ran != nil {
		up, err := contracts.UpgradeEnvelope(b)
		if err != nil {
			return err
		}
		b = up
	}
	type plain Envelope
	var out plain
	if err := json.Unmarshal(b, &out); err != nil {
		return err
	}
	*e = Envelope(out)
	return nil
}

// Encode writes e as indented JSON, the same bytes from the CLI and from HTTP.
// It refuses an answer whose apiVersion is not <org>/<app>/<family>/v<n>, such as one from an App whose contract names no Org, so no such answer is written.
func Encode(w io.Writer, e Envelope) error {
	if !apiVersionForm.MatchString(e.APIVersion) {
		return fmt.Errorf("serve: the answer's apiVersion %q is not <org>/<app>/<family>/v<n>; give each of the app's contracts its Org", e.APIVersion)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(e)
}

// folder is the name of the app's folders under the org's: its product ID, as everywhere (an app's folders under the old org name may differ, home.Renamed).
func (a App) folder() string { return a.ID }

// Name is the app's name people read in its texts: its Title, else its ID.
func (a App) Name() string {
	if a.Title != "" {
		return a.Title
	}
	return a.ID
}

func (a App) command() string {
	if a.Command != "" {
		return a.Command
	}
	return a.ID
}

// appCommand is the form of an app's command, its ID when it has none: one word of small letters, digits and dashes, as a CLI-only variable and contracts mankit/v3 commands take it.
var appCommand = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// check refuses an App serve cannot answer for.
func (a App) check() error {
	if a.ID == "" || a.Version == "" || len(a.Contracts) == 0 {
		return errors.New("serve: an App needs its ID, its Version and at least one contract")
	}
	if !appCommand.MatchString(a.command()) {
		return fmt.Errorf("serve: the app's command %q is not one word of small letters, digits and dashes, such as nw-designer", a.command())
	}
	forms, err := appForms()
	if err != nil {
		return err
	}
	listed := forms[a.ID]
	seen, last := map[string]bool{}, 0
	for _, c := range a.Contracts {
		at := slices.Index(envelopes, c.envelope())
		switch {
		case !contractVersion.MatchString(c.Version):
			return fmt.Errorf("serve: contract %q is not vN", c.Version)
		case !orgWord.MatchString(c.Org):
			return fmt.Errorf("serve: contract %s names the org word %q; give the word contracts names it with, such as naywee", c.Version, c.Org)
		// contracts names every answer form of an app it knows; an app it knows nothing of, such as an example, has nothing to meet.
		case len(listed) > 0 && !slices.Contains(listed, a.APIVersion(c.Version)):
			return fmt.Errorf("serve: contract %s answers as %s, which contracts apiversion/v2 does not list; it lists %s", c.Version, a.APIVersion(c.Version), strings.Join(listed, ", "))
		case at < 0:
			return fmt.Errorf("serve: contract %s names the envelope %q, which serve does not write; it writes %v", c.Version, c.Envelope, envelopes)
		case !slices.Contains(mankitSets[c.envelope()], c.mankit()):
			return fmt.Errorf("serve: contract %s names the mankit set %q, which serve does not answer on envelope %s; it answers %v there", c.Version, c.Mankit, c.envelope(), mankitSets[c.envelope()])
		case seen[c.Version]:
			return fmt.Errorf("serve: contract %s is given twice", c.Version)
		// A reader moving to a newer contract never meets an older envelope, so the envelopes only go forward.
		case at < last:
			return fmt.Errorf("serve: contract %s goes back to envelope %s after a newer one", c.Version, c.envelope())
		}
		seen[c.Version], last = true, at
	}
	return nil
}
