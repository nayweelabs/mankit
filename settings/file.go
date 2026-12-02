package settings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tugbayatilla/mankit/v4/internal/encode"
	"github.com/tugbayatilla/mankit/v4/problem"
	"github.com/tugbayatilla/mankit/v4/store"
)

// FileKind is the kind of the config door's answer: the app's config.yaml as text (contracts mankit/v3 config-file).
const FileKind = "ConfigFile"

// Hidden is what a secret value is shown as; sent back in its place, it keeps the value as it is.
const Hidden = "<hidden>"

// AnyVersion is the version of a write that read no file before, such as `config apply <file>`: it replaces whatever is there.
const AnyVersion = "*"

// File is an app's config.yaml as the config door shows it (contracts mankit/v3 config-file, where each field's meaning is written).
type File struct {
	Path    string `json:"path"`
	Text    string `json:"text"`
	Version string `json:"version"`
	Hidden  string `json:"hidden"`
}

// Put is what the config door's PUT sends: the whole new text and the version of the file it was read at.
type Put struct {
	Text    string `json:"text"`
	Version string `json:"version"`
}

// Door is the config door of an app: mankit reads, checks and writes its config.yaml, and the app plugs in what only it knows (ADR-S04).
// Both doors take it: GET and PUT /api/config (settings/cli Routes) and the app's `config apply`, which calls Write with AnyVersion, so the config has one way to be written.
type Door struct {
	Path func() string // the app's config.yaml, as AddTo takes it; "" is no config folder
	Keys []Key         // the app's keys (Keys); a Secret one is shown Hidden
	// Check is the app's own reading of a whole config, text as it would be written; nil checks it is YAML with keys at the top, which mankit checks first anyway.
	// A *problem.Problem it gives is answered as it is; any other error is refused, pointing at the file and at the line its message names ("line 3: …").
	Check func(path string, text []byte) error
	// Apply is the app's config apply: it makes what text lists, such as e-designer's projects, and writes text with write, mankit's one writer, last; nil writes text as it is.
	// write refuses with reason changed when the file moved on since it was read, so Apply makes nothing it cannot undo before it.
	Apply func(ctx context.Context, text []byte, write func([]byte) error) error
}

// errNoFolder is the refusal of a door on a system without a config folder.
var errNoFolder = errors.New("no config folder on this system")

// path is the door's config.yaml, or errNoFolder.
func (d Door) path() (string, error) {
	if d.Path == nil || d.Path() == "" {
		return "", problem.Fail(problem.TypeFailed, "", errNoFolder.Error())
	}
	return d.Path(), nil
}

// Read is the config.yaml as the door shows it: its text with every secret value Hidden, and its version; a missing file is empty text and version "".
func (d Door) Read() (File, error) {
	path, err := d.path()
	if err != nil {
		return File{}, err
	}
	raw, err := readFile(path)
	if err != nil {
		return File{}, err
	}
	f := File{Path: path, Hidden: Hidden, Version: versionOf(raw)}
	if raw == nil {
		return f, nil
	}
	text, err := hide(raw, d.Keys)
	if err != nil {
		return File{}, problem.FailAt(problem.TypeFailed, "", path, fmt.Sprintf("%s cannot be shown: %v", path, err))
	}
	f.Text = string(text)
	return f, nil
}

// Prepare is text as Write would write it, without writing: refused when the file is no longer at version (reason changed),
// each Hidden placeholder given back the value it hides, and refused, naming its line when it can, where it is not YAML with keys at the top or the app's Check refuses it.
func (d Door) Prepare(text []byte, version string) ([]byte, error) {
	path, err := d.path()
	if err != nil {
		return nil, err
	}
	raw, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if version != AnyVersion && version != versionOf(raw) {
		return nil, changed(path)
	}
	if _, err := mapping(text); err != nil {
		return nil, refusedAt(path, err)
	}
	full, err := keep(path, text, raw, d.Keys)
	if err != nil {
		return nil, err
	}
	if d.Check != nil {
		if err := d.Check(path, full); err != nil {
			return nil, refusedAt(path, err)
		}
	}
	return full, nil
}

// Write makes text the config.yaml, whole, as Prepare checks it, through the app's Apply; version is the file's version as it was read (File.Version), or AnyVersion.
// Nothing is written on an error. The file is replaced in one step, in the config folder's turn (ADR-S14), and only if it still is at version then.
func (d Door) Write(ctx context.Context, text []byte, version string) error {
	full, err := d.Prepare(text, version)
	if err != nil {
		return err
	}
	path, _ := d.path()
	write := func(t []byte) error { return Replace(path, t, version) }
	if d.Apply == nil {
		return write(full)
	}
	return d.Apply(ctx, full, write)
}

// Replace makes text the file at path, whole, in its folder's turn (store.EditFile), replaced in one step and read back; it is refused with reason changed when the file is no longer at version, unless version is AnyVersion.
func Replace(path string, text []byte, version string) error {
	return store.EditFile(path, func(body []byte, there bool) ([]byte, error) {
		if !there {
			body = nil
		}
		if version != AnyVersion && version != versionOf(body) {
			return nil, changed(path)
		}
		return append([]byte{}, text...), nil
	})
}

// versionOf is the version of a file's bytes: the store's sum, or "" for no file (nil).
func versionOf(raw []byte) string {
	if raw == nil {
		return ""
	}
	return store.SumOf(raw)
}

// changed is the refusal of a write to a file that moved on since it was read.
func changed(path string) error {
	return problem.FailAt(problem.TypeRefused, store.ReasonChanged, path, fmt.Sprintf("%s changed since it was read, so nothing was written; read it again and make the change on what it holds now", path))
}

// readFile is the file at path, nil when there is none and empty when it is empty; one that cannot be read is an error, never taken for absent.
func readFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, problem.FailAt(problem.TypeFailed, "", path, fmt.Sprintf("%s cannot be read: %v", path, err))
	}
	if raw == nil {
		raw = []byte{}
	}
	return raw, nil
}

// lineIn finds the line a YAML or app message names.
var lineIn = regexp.MustCompile(`\bline (\d+)\b`)

// refusedAt is err as the door's refusal: a *problem.Problem as it is, else refused at path, at the line its message names.
func refusedAt(path string, err error) error {
	var p *problem.Problem
	if errors.As(err, &p) {
		return p
	}
	detail := strings.TrimPrefix(err.Error(), "yaml: ")
	place := problem.Place{File: path}
	if m := lineIn.FindStringSubmatch(detail); m != nil {
		place.Line, _ = strconv.Atoi(m[1])
	}
	return &problem.Problem{Type: problem.TypeRefused, Detail: path + ": " + detail, At: []problem.Place{place}}
}

// refusedLine is a refusal at line n of path.
func refusedLine(path string, n int, detail string) error {
	return &problem.Problem{Type: problem.TypeRefused, Detail: fmt.Sprintf("%s: line %d: %s", path, n, detail), At: []problem.Place{{File: path, Line: n}}}
}

// mapping is b's one document, nil when b has no keys; anything but keys at the top, or a second document, is refused.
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
		return nil, fmt.Errorf("line %d: a second YAML document; the config is one", line)
	}
	if len(doc.Content) == 0 || doc.Content[0].Tag == "!!null" {
		return nil, nil
	}
	if top := doc.Content[0]; top.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("line %d: expected keys at the top", top.Line)
	}
	return &doc, nil
}

// secretValue is the value node of a set secret: a scalar that is not empty; nil when the key is not set.
func secretValue(v *yaml.Node) *yaml.Node {
	if v == nil || v.Kind == yaml.ScalarNode && (v.Tag == "!!null" || v.Value == "") {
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
		out = join(out[:s.from], []byte(s.text), out[s.to:])
	}
	return out
}

// spanOf is where the scalar v of the key k sits in b, ok false when it does not sit on k's line as one piece.
func spanOf(b []byte, k, v *yaml.Node) (from, to int, ok bool) {
	if v.Kind != yaml.ScalarNode || v.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) != 0 || v.Anchor != "" {
		return 0, 0, false
	}
	start, end, _ := lineBounds(b, k.Line)
	from, to, err := valueSpan(b[start:end], k, v)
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
		spans = append(spans, span{from, to, quote(Hidden, v.Style)})
		*v = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: Hidden, Line: v.Line, Column: v.Column}
	}
	if whole {
		return encode.YAML(doc)
	}
	return splice(b, spans), nil
}

// keep is text with each secret sent as Hidden given back the value raw, the file now, holds for it, in place; a Hidden for a secret raw does not set, or one not on its key's line, is refused at its line.
func keep(path string, text, raw []byte, keys []Key) ([]byte, error) {
	doc, _ := mapping(text)
	if doc == nil {
		return text, nil
	}
	now, err := mapping(raw)
	if err != nil {
		now = nil // a file that is not YAML now has no value to keep, so a Hidden sent is refused below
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
		style := old.Style & (yaml.DoubleQuotedStyle | yaml.SingleQuotedStyle)
		if style == 0 && strings.ContainsAny(old.Value, ",[]{}") {
			style = yaml.SingleQuotedStyle // a bare comma or bracket would end the value inside {braces}
		}
		spans = append(spans, span{from, to, quote(old.Value, style)})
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
			err = fmt.Errorf("line %d: %s would not read back as the value it keeps; write its value", sent.Line, key.Name)
		}
	}
	if err != nil {
		return nil, refusedAt(path, err)
	}
	return out, nil
}
