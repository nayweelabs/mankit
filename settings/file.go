package settings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/internal/configcheck"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/configwrite"
	"go.naywee.com/mankit/v5/internal/encode"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/store"
)

// FileKind is the kind of the config door's answer: the app's config.yaml as text (contracts mankit/v3 config-file).
const FileKind = "ConfigFile"

// Hidden is what a secret value is shown as; sent back in its place, it keeps the value the file holds when it is written.
const Hidden = configcheck.Hidden

// AnyVersion is the version of a write that read no file before, such as `config apply <file>`: it replaces whatever is there.
const AnyVersion = "*"

// File is an app's config.yaml as the config door shows it (contracts mankit/v3 config-file, where each field's meaning is written).
type File struct {
	Path    string `json:"path"`
	Text    string `json:"text"`
	Version string `json:"version"`
	Hidden  string `json:"hidden"`
}

// Put is what the config door's PUT sends (contracts mankit/v3 config-file-put): the whole new text and the version of the file it was read at.
type Put struct {
	Text    string `json:"text"`
	Version string `json:"version"`
}

// Door is the config door of an app: mankit reads, checks and writes its config.yaml, and the app plugs in what only it knows (ADR-S04).
// Both doors take it: GET and PUT /api/config (settings/cli Routes) and the app's `config apply`, which calls Write with AnyVersion, so the config has one way to be written.
type Door struct {
	Path func() string // the app's config.yaml, as AddTo takes it; "" is no config folder
	Keys []Key         // the app's keys (Keys); a Secret one is shown Hidden
	// Schema is the contracts path of the config's schema, such as designer/config/v1/config.schema.json: an app names its <app>/config/vN schema, and mankit's shared keys come from mankit/config/v1, which that schema must build on or the app does not start (configdoc.SharesMankit). A write it refuses is refused at every problem's line (Problems), and the schemas routes check the config against it, and a set writes the config in full by it, adding only the keys it takes (configwrite.Full); "" checks against none and a set writes its key alone.
	Schema string
	// Check is the app's own reading of a whole config, text as it would be written; nil checks it is YAML with keys at the top, which mankit checks first anyway.
	// A *problem.Problem it gives keeps its type and reason; any other error is refused, pointing at the file and at the line its message names ("line 3: …"). Either way no secret value shows in it.
	// It runs twice: in Prepare, and again inside the config folder's turn on the text as it is written, so it must be quick and must never write.
	Check func(path string, text []byte) error
	// Apply is the app's config apply: it makes what text lists, such as e-designer's projects, and writes text with write, mankit's one writer, last; nil writes text as it is.
	// write takes only the text Apply was given, and refuses with reason changed when the file moved on since it was read, so Apply makes nothing it cannot undo before it.
	Apply func(ctx context.Context, text []byte, write func([]byte) error) error
}

// path is the door's config.yaml, or a failure on a system without a config folder.
func (d Door) path() (string, error) {
	if d.Path == nil || d.Path() == "" {
		return "", problem.Fail(problem.TypeFailed, "", "no config folder on this system")
	}
	return d.Path(), nil
}

// Values is the door's config.yaml and one row per key of it, as Rows reads them: the variables of the app its folder names, then the file, then each default; a failure on a system without a config folder.
func (d Door) Values() (string, []Row, error) {
	path, err := d.path()
	if err != nil {
		return "", nil, err
	}
	rows, err := d.Rows(configdoc.IDOf(path), d.Keys)
	return path, rows, err
}

// Read is the config.yaml as the door shows it: its text with every secret value Hidden, and the version of that text; a missing file is empty text and version "".
// A file the door cannot read as a config is a failure naming its line, and its text is never shown: config apply writes a good one.
func (d Door) Read() (File, error) {
	path, err := d.path()
	if err != nil {
		return File{}, err
	}
	raw, err := readFile(path)
	if err != nil {
		return File{}, err
	}
	f := File{Path: path, Hidden: Hidden}
	if raw == nil {
		return f, nil
	}
	text, err := hide(raw, d.Keys)
	if err != nil {
		return File{}, broken(path, err)
	}
	f.Text, f.Version = string(text), store.SumOf(text)
	return f, nil
}

// broken is the failure of a config.yaml the door cannot read as a config, its file and line in At and none of its text.
func broken(path string, err error) error {
	place := problem.Place{File: fileOf(path)}
	place.Line, _ = lineOf(err)
	return &problem.Problem{Type: problem.TypeFailed, Detail: "it cannot be read as a config, so it is not shown; write a good one with config apply <file>", At: []problem.Place{place}}
}

// Prepare is text as Write would write it, without writing: in the Resource form (a bare text moved into spec, contracts mankit/v3 app-config); refused when the file is no longer at version (reason changed),
// each Hidden placeholder given back the value it hides now, and refused, naming its line when it can, where it is not a config mankit takes or the app's Check refuses it.
// No refusal holds a secret value.
func (d Door) Prepare(text []byte, version string) ([]byte, error) {
	path, err := d.path()
	if err != nil {
		return nil, err
	}
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	secrets := append(secretsIn(raw, d.Keys), secretsIn(text, d.Keys)...)
	if version != AnyVersion && !versionForm.MatchString(version) {
		return nil, problem.FailAt(problem.TypeRefused, "", fileOf(path), fmt.Sprintf("nothing was written: %q is no version; send the version the config was read at, empty for no file", version))
	}
	if version != AnyVersion && version != shownVersion(raw, d.Keys) {
		return nil, changed(path)
	}
	if _, err := mapping(text); err != nil {
		return nil, refusedAt(path, err, secrets)
	}
	full, err := keep(path, text, raw, d.Keys)
	if err != nil {
		return nil, refusedAt(path, err, secrets)
	}
	return d.checkWhole(path, full, true, secrets)
}

// Write makes text the config.yaml, whole, as Prepare checks it, through the app's Apply; version is the version Read gave (File.Version), or AnyVersion.
// Nothing is written on an error. The file is replaced in one step, in the config folder's turn (ADR-S14), only if it is still at version then, and each Hidden takes the value the file holds in that turn.
func (d Door) Write(ctx context.Context, text []byte, version string) error {
	full, err := d.Prepare(text, version)
	if err != nil {
		return err
	}
	path, _ := d.path()
	write := func(t []byte) error {
		if !bytes.Equal(t, full) {
			return problem.FailAt(problem.TypeFailed, "", fileOf(path), "nothing was written: the app's config apply wrote other text than the text the door checked")
		}
		return d.replace(path, text, version)
	}
	if d.Apply == nil {
		return write(full)
	}
	return d.Apply(ctx, full, write)
}

// replace makes text the file at path, whole, in its folder's turn (store.EditFile), replaced in one step and read back: refused with reason changed when the file is no longer at version, unless version is AnyVersion,
// and each Hidden given back the value the file holds in that turn, so a secret changed since it was read is kept as it is now.
func (d Door) replace(path string, text []byte, version string) error {
	return store.EditFile(path, func(body []byte, there bool) ([]byte, error) {
		if !there {
			body = nil
		}
		if version != AnyVersion && version != shownVersion(body, d.Keys) {
			return nil, changed(path)
		}
		secrets := append(secretsIn(body, d.Keys), secretsIn(text, d.Keys)...)
		full, err := keep(path, text, body, d.Keys)
		if err != nil {
			return nil, refusedAt(path, err, secrets)
		}
		// The secrets put back now may differ from those Prepare checked, so the text it writes is checked again.
		full, err = d.checkWhole(path, full, true, secrets)
		if err != nil {
			return nil, err
		}
		if err := configdoc.Unchanged(path, body, full); err != nil {
			return nil, err
		}
		if !there {
			if full, err = d.created(path, full); err != nil {
				return nil, err
			}
		}
		return append([]byte{}, full...), nil
	})
}

// Edit changes the door's config.yaml in its folder's turn, as store.EditFile does with edit, for a writer of a part of it, such as Set, ask.EditAll or the features store:
// the whole text edit gives back is checked as Prepare checks a whole write (checkWhole), against Schema and then by the app's Check, before it is written; one they refuse is refused, type refused, and nothing is written.
// The text is checked even when edit changes nothing, so a change that does nothing, on a file the Schema or Check already refuses, is refused too.
// What edit refuses is given back as it is; edit giving back nil (no file) is not checked. Without a config folder it is ErrNoConfigDir.
func (d Door) Edit(edit func(old []byte, there bool) ([]byte, error)) error {
	if d.Path == nil || d.Path() == "" {
		return ErrNoConfigDir
	}
	path := d.Path()
	return store.EditFile(path, func(old []byte, there bool) ([]byte, error) {
		out, err := edit(old, there)
		if err != nil || out == nil {
			return out, err
		}
		if !there || !bytes.Equal(out, old) {
			if out, err = configwrite.Full(d.Schema, path, old, out); err != nil {
				return nil, refusedAt(path, err, append(secretsIn(old, d.Keys), secretsIn(out, d.Keys)...))
			}
		}
		if !there {
			if out, err = d.created(path, out); err != nil {
				return nil, err
			}
		}
		if err := configdoc.Unchanged(path, old, out); err != nil {
			return nil, err
		}
		return d.checkWhole(path, out, false, append(secretsIn(old, d.Keys), secretsIn(out, d.Keys)...))
	})
}

// created is out, a config.yaml the door creates at path where no file was, named at this build's version when the door's Schema takes metadata.contracts (configdoc.Created), so it reads today's defaults; a Schema that cannot be read is refused in one line (G-CODE-8).
func (d Door) created(path string, out []byte) ([]byte, error) {
	takes, err := configdoc.TakesContracts(d.Schema)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if !takes {
		return out, nil
	}
	return configdoc.Created(out), nil
}

// checkWhole is text, a whole config about to be written at path, as it is written, or its refusal: the one check of every write of the door.
// text is checked against Schema as typed (schemaCheck), so the lines are its own; then, when form is set, put in the Resource form (configdoc.Form), as a whole write is; then checked by the app's Check as it is written. Each refusal is as refusedAt gives it, secrets shown Hidden.
func (d Door) checkWhole(path string, text []byte, form bool, secrets []string) ([]byte, error) {
	if err := d.schemaCheck(path, text); err != nil {
		return nil, refusedAt(path, err, secrets)
	}
	if form {
		var err error
		if text, err = configdoc.Form(path, text); err != nil {
			return nil, refusedAt(path, err, secrets)
		}
	}
	if d.Check != nil {
		if err := d.Check(path, text); err != nil {
			return nil, refusedAt(path, err, secrets)
		}
	}
	return text, nil
}

// Problems is every problem of text as the config against Schema (configcheck.Check), checked as the write takes it: a bare text as spec of the app's Resource, and Hidden good only as the value of a secret key, the one the write puts back; none when the door names no Schema.
func (d Door) Problems(text string) ([]configcheck.Problem, error) {
	if d.Schema == "" {
		return nil, nil
	}
	var c configcheck.Config
	if d.Path != nil {
		c.ID = configdoc.IDOf(d.Path())
	}
	for _, k := range d.Keys {
		if k.Secret {
			c.Secrets = append(c.Secrets, keyPath(k.Name))
		}
	}
	return configcheck.Check(d.Schema, text, &c)
}

// schemaCheck refuses text, the config as typed with its secrets given back, where Schema finds a problem: one refusal for each, at its own line with its own reason (problem.Problems), before Form, so the lines are the text's own.
func (d Door) schemaCheck(path string, text []byte) error {
	found, err := d.Problems(string(text))
	if err != nil {
		return problem.FailAt(problem.TypeFailed, "", fileOf(path), fmt.Sprintf("%s cannot be checked against %s: %v", fileOf(path), d.Schema, err))
	}
	if len(found) == 0 {
		return nil
	}
	out := make(problem.Problems, len(found))
	for i, p := range found {
		out[i] = &problem.Problem{Type: problem.TypeRefused, Detail: p.Detail, At: []problem.Place{{File: fileOf(path), Line: p.Line, Path: p.Path}}}
	}
	return out
}

// versionForm is every version Read gives: empty for no file, or sha256: and its hex.
var versionForm = regexp.MustCompile(`^(sha256:[0-9a-f]{64})?$`)

// shownVersion is the version of a file's bytes as the door shows them: the store's sum of its text with secrets Hidden, so it gives no secret away; "" for no file (nil), and for a file the door cannot read a word outside versionForm, which Prepare refuses as a version, so it matches nothing sent.
func shownVersion(raw []byte, keys []Key) string {
	if raw == nil {
		return ""
	}
	text, err := hide(raw, keys)
	if err != nil {
		return "unreadable"
	}
	return store.SumOf(text)
}

// changed is the refusal of a write to a file that moved on since it was read.
func changed(path string) error {
	return problem.FailAt(problem.TypeRefused, store.ReasonChanged, fileOf(path), fmt.Sprintf("%s changed since it was read, so nothing was written; read it again and make the change on what it holds now", fileOf(path)))
}

// readFile is the file at path, nil when there is none and empty when it is empty; one that cannot be read is an error, never taken for absent.
func readFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = &fs.PathError{Op: pe.Op, Path: fileOf(path), Err: pe.Err} // named as read names it, never by its absolute path
	}
	if err != nil {
		return nil, problem.FailAt(problem.TypeFailed, "", fileOf(path), fmt.Sprintf("%s cannot be read: %v", fileOf(path), err))
	}
	if raw == nil {
		raw = []byte{}
	}
	return raw, nil
}

// refusedAt is err as the door's refusal, saying nothing was written, with every secret value in it shown Hidden: each of problem.Problems, and a *problem.Problem, keeps its type, reason and places; any other error is refused at path, at its line (lineOf).
func refusedAt(path string, err error, secrets []string) error {
	var many problem.Problems
	var one *problem.Problem
	switch {
	case errors.As(err, &many):
		out := make(problem.Problems, len(many))
		for i, p := range many {
			out[i] = scrubbed(path, p, secrets)
		}
		if len(out) > 1 {
			// Each problem on a line of its own, as a person reads them at a terminal.
			return fmt.Errorf("nothing was written:\n%w", out)
		}
		err = out
	case errors.As(err, &one):
		err = scrubbed(path, one, secrets)
	default:
		// The place names the line, so the detail is the bare reason, as an editor shows it beside the line.
		line, detail := lineOf(err)
		err = &problem.Problem{Type: problem.TypeRefused, Detail: scrub(detail, secrets), At: []problem.Place{{File: fileOf(path), Line: line}}}
	}
	return fmt.Errorf("nothing was written: %w", err)
}

// scrubbed is p with every secret value in its texts shown Hidden, and each place in the config, named by its path or by a line only, naming the file as fileOf does.
func scrubbed(path string, p *problem.Problem, secrets []string) *problem.Problem {
	out := *p
	out.Detail, out.Title = scrub(p.Detail, secrets), scrub(p.Title, secrets)
	// The app's Check may name the file by its path, as it is given it; mapping names a line only.
	out.At = slices.Clone(p.At)
	for i := range out.At {
		if out.At[i].File == path || out.At[i].File == "" && out.At[i].Line > 0 {
			out.At[i].File = fileOf(path)
		}
	}
	return &out
}

// lineOf is the line err is at and its bare reason: a *problem.Problem's first place and detail; else the line its text names, as yaml.v3 says a syntax error's line only there and an app's Check may give a plain error ("line 3: …").
func lineOf(err error) (int, string) {
	var p *problem.Problem
	if errors.As(err, &p) {
		if len(p.At) == 0 {
			return 0, p.Detail
		}
		return p.At[0].Line, p.Detail
	}
	return configdoc.CutLine(strings.TrimPrefix(err.Error(), "yaml: "))
}

// scrub is s with every secret value in it replaced by Hidden, in every form a message may quote it: as it is and YAML-quoted, and each of those Go-quoted (%q); the longest first, so one secret holding another is hidden whole.
func scrub(s string, secrets []string) string {
	var forms []string
	for _, v := range secrets {
		if v == "" || v == Hidden {
			continue
		}
		// The value as a file may write it, and each of those as %q quotes it again.
		written := []string{v}
		for _, q := range []string{configwrite.Quote(v, yaml.DoubleQuotedStyle), configwrite.Quote(v, yaml.SingleQuotedStyle), doubleQuoted(v)} {
			written = append(written, q[1:len(q)-1])
		}
		for _, w := range written {
			q := strconv.Quote(w)
			forms = append(forms, w, q[1:len(q)-1])
		}
	}
	sort.Slice(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	for _, f := range forms {
		s = strings.ReplaceAll(s, f, Hidden)
	}
	return s
}

// secretsIn is every secret value b sets, read as plainly as it can be, so a refusal can hide them even when b is not a config the door takes.
func secretsIn(b []byte, keys []Key) []string {
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	var out []string
	for _, k := range keys {
		if !k.Secret {
			continue
		}
		// Every value set for the key counts, the key written twice too.
		m := configdoc.Keys(doc.Content[0])
		if m == nil {
			continue
		}
		if t, ok := strings.CutPrefix(k.Name, ask.Section+"."); ok {
			if _, m = pair(&doc, ask.Section); m == nil || m.Kind != yaml.MappingNode {
				continue
			}
			k.Name = t
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == k.Name {
				out = append(out, scalars(m.Content[i+1])...)
			}
		}
	}
	return out
}

// scalars are the values of every scalar in n, an alias's target too.
func scalars(n *yaml.Node) []string {
	switch {
	case n == nil:
		return nil
	case n.Kind == yaml.AliasNode:
		return scalars(n.Alias)
	case n.Kind == yaml.ScalarNode:
		return []string{n.Value}
	}
	var out []string
	for _, c := range n.Content {
		out = append(out, scalars(c)...)
	}
	return out
}

// refusedLine is a refusal at line n of path, its detail the bare reason, as refusedAt gives it.
func refusedLine(path string, n int, detail string) error {
	return &problem.Problem{Type: problem.TypeRefused, Detail: detail, At: []problem.Place{{File: fileOf(path), Line: n}}}
}

// fileOf is the config at path as a refusal's place names it: by its name in the app's config folder, never the machine path problem/v2 forbids; the detail names the path for a person.
func fileOf(path string) string { return filepath.Base(path) }

// mapping is b's one document, nil when b has no keys; anything but keys at the top, a second document, a key written twice in one section, or an anchor, alias or merge key is refused, naming its line.
// A config takes no anchor, alias or merge key, as a value they share could carry a secret past the keys that hide it.
func mapping(b []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		line := more.Line
		if err != nil {
			return nil, err
		}
		return nil, atLine(line, "a second YAML document; the config is one")
	}
	if len(doc.Content) == 0 || doc.Content[0].Tag == "!!null" {
		return nil, nil
	}
	if top := doc.Content[0]; top.Kind != yaml.MappingNode {
		return nil, atLine(top.Line, "expected keys at the top")
	}
	if p := configcheck.Plain(doc.Content[0]); p != nil {
		return nil, atLine(p.Line, p.Detail)
	}
	return &doc, nil
}

// atLine is a refusal at line n of a text whose file mapping does not know: refusedAt names it.
func atLine(n int, detail string) error {
	return &problem.Problem{Type: problem.TypeRefused, Detail: detail, At: []problem.Place{{Line: n}}}
}

// secretValue is the value node of a set secret: a scalar that is not empty; nil when the key is not set.
func secretValue(v *yaml.Node) *yaml.Node {
	if configdoc.Unset(v) {
		return nil
	}
	return v
}

// span is a piece of text to put in place of b[from:to].
type span struct {
	from, to int
	text     string
}

// splice puts each span in place, from the last, so the offsets of the others hold.
func splice(b []byte, spans []span) []byte {
	sort.Slice(spans, func(i, j int) bool { return spans[i].from > spans[j].from })
	out := append([]byte{}, b...)
	for _, s := range spans {
		out = bytes.Join([][]byte{out[:s.from], []byte(s.text), out[s.to:]}, nil)
	}
	return out
}

// spanOf is where the scalar v of the key k sits in b, ok false when it does not sit on k's line as one piece.
func spanOf(b []byte, k, v *yaml.Node) (from, to int, ok bool) {
	if v.Kind != yaml.ScalarNode || v.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) != 0 {
		return 0, 0, false
	}
	start, end, _ := configwrite.LineBounds(b, k.Line)
	from, to, err := configwrite.ValueSpan(b[start:end], k, v)
	if err != nil {
		return 0, 0, false
	}
	return start + from, start + to, true
}

// hide is b with every set secret of keys shown Hidden, in place, so every other byte stays; a secret it cannot replace in place, such as a block, makes it write the whole file anew from its keys, so a secret never shows.
func hide(b []byte, keys []Key) ([]byte, error) {
	doc, err := mapping(b)
	if err != nil || doc == nil {
		return b, err
	}
	var spans []span
	whole := false
	for _, key := range keys {
		if !key.Secret {
			continue
		}
		k, v := pair(doc, key.Name)
		if v = secretValue(v); v == nil {
			continue
		}
		from, to, ok := spanOf(b, k, v)
		if !ok {
			whole = true
		}
		spans = append(spans, span{from, to, configwrite.Quote(Hidden, v.Style)})
		*v = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: Hidden, Line: v.Line, Column: v.Column}
	}
	if whole {
		return encode.YAML(doc)
	}
	return splice(b, spans), nil
}

// keep is text with each secret sent as Hidden given back the value raw, the file now, holds for it, in place; a Hidden for a secret raw does not set, or one not on its key's line, is refused at its line.
func keep(path string, text, raw []byte, keys []Key) ([]byte, error) {
	doc, err := mapping(text)
	if err != nil || doc == nil {
		return text, err
	}
	now, err := mapping(raw)
	if err != nil {
		now = nil // a file that is not a config now has no value to keep, so a Hidden sent is refused below
	}
	var spans []span
	for _, key := range keys {
		if !key.Secret {
			continue
		}
		k, v := pair(doc, key.Name)
		if v == nil || v.Kind != yaml.ScalarNode || v.Value != Hidden {
			continue
		}
		_, old := pair(now, key.Name)
		if old = secretValue(old); old == nil || old.Kind != yaml.ScalarNode {
			return nil, refusedLine(path, v.Line, fmt.Sprintf("%s is sent as %s, but the file holds no value for it to keep; write its value", key.Name, Hidden))
		}
		from, to, ok := spanOf(text, k, v)
		if !ok {
			return nil, refusedLine(path, v.Line, fmt.Sprintf("%s is sent as %s away from its key's line; write \"%s: %s\" on one line to keep its value", key.Name, Hidden, k.Value, Hidden))
		}
		spans = append(spans, span{from, to, kept(old)})
	}
	if len(spans) == 0 {
		return text, nil
	}
	out := splice(text, spans)
	// What was put back reads back as the value kept, or nothing is written.
	back, err := mapping(out)
	for _, key := range keys {
		if !key.Secret || err != nil {
			continue
		}
		_, sent := pair(doc, key.Name)
		_, got := pair(back, key.Name)
		_, old := pair(now, key.Name)
		if sent != nil && sent.Kind == yaml.ScalarNode && sent.Value == Hidden && (got == nil || got.Value != old.Value) {
			err = refusedLine(path, sent.Line, fmt.Sprintf("%s would not read back as the value it keeps; write its value", key.Name))
		}
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

// kept is the text a kept secret is written as on one line: in its own quotes, single-quoted where a bare comma or bracket would end it inside {braces}, and double-quoted with escapes where it holds a line break or another control character, which no other style keeps on one line.
func kept(old *yaml.Node) string {
	if strings.IndexFunc(old.Value, unicode.IsControl) >= 0 {
		return doubleQuoted(old.Value)
	}
	style := old.Style & (yaml.DoubleQuotedStyle | yaml.SingleQuotedStyle)
	if style == 0 && strings.ContainsAny(old.Value, ",[]{}") {
		style = yaml.SingleQuotedStyle
	}
	return configwrite.Quote(old.Value, style)
}

// doubleQuoted is s as a YAML double-quoted scalar, every control character escaped.
func doubleQuoted(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\\' || r == '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
