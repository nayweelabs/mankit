// Package licenses is what unlocks an app's enterprise features: Ed25519-signed license files, checked offline (ADR-L1) against the keys the app's build trusts (ADR-L5, L6), one active per app (ADR-L8), and the trial, a rule with no signature (ADR-L9); nw-license signs with Sign, every app checks with a Checker.
package licenses

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.naywee.com/mankit/v5/internal/forms"
	"go.naywee.com/mankit/v5/problem"
)

// Kind is the kind a license file's payload names; contracts mankit/v3 license-payload says what it means. There is one, KindLicense (ADR-L8).
type Kind string

// KindLicense is the one kind of license (ADR-L8).
const KindLicense Kind = "license"

// The reasons a license file is refused, Problem reasons of type refused (contracts problem/v2).
const (
	ReasonSignature    = "signature"
	ReasonUntrustedKey = "untrusted_key"
	ReasonOtherBuild   = "other_build"
	ReasonUnreadable   = "unreadable"
	ReasonWrongPlace   = "wrong_place"
	ReasonIDMismatch   = "id_mismatch"
)

// License is what a license file says, all of it signed; contracts mankit/v3 license-payload says what each field means, license-file the file around it.
type License struct {
	ID       string
	Kind     Kind
	For      string
	Products map[string][]string
	Lines    map[string][]int
	Issued   time.Time
	Until    time.Time // zero when the payload has none
	KeyID    string
}

// Started is when and on which install the app's trial started, as its trial note says (contracts mankit/v4 trial-started, ADR-L9).
type Started struct {
	Day      time.Time
	Binary   string
	FileTime time.Time
}

// Days is how many days the license runs, its first and last day included, issued to until; 0 for a license that never ends.
func (l License) Days() int {
	if l.Until.IsZero() {
		return 0
	}
	return daysBetween(l.Issued, l.Until) + 1
}

// Names reports whether the license names the feature id of the product id.
func (l License) Names(product, id string) bool { return slices.Contains(l.Products[product], id) }

// Signer signs message with the key id, as nw-license's signer does; the private key never leaves it.
type Signer interface {
	Sign(id string, message []byte) ([]byte, error)
}

// Trust is the keys the app's build trusts by key id, and whether its own build is a release: a release takes Prod keys only, every other build Dev keys only (ADR-L5).
type Trust struct {
	Release bool
	Prod    map[string]ed25519.PublicKey
	Dev     map[string]ed25519.PublicKey
}

// check refuses keys that are not Ed25519 public keys, or an id both builds name; its caller says where they came from.
func (t Trust) check() error {
	for id, k := range t.Prod {
		if _, both := t.Dev[id]; both {
			return fmt.Errorf("the key id %s is both a prod and a dev key", id)
		}
		if len(k) != ed25519.PublicKeySize {
			return fmt.Errorf("the prod key %s is not an Ed25519 public key", id)
		}
	}
	for id, k := range t.Dev {
		if len(k) != ed25519.PublicKeySize {
			return fmt.Errorf("the dev key %s is not an Ed25519 public key", id)
		}
	}
	return nil
}

// file is a license file on disk (contracts mankit/v4 license-file).
type file struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		ID string `json:"id"`
	} `json:"metadata"`
	Spec struct {
		Payload   []byte `json:"payload"`
		Signature []byte `json:"signature"`
	} `json:"spec"`
}

// The license file's form and kind (ADR-S15, contracts apiversion/v2 forms.yaml): Sign writes FileAPIVersion; Verify reads it and the released form before it (forms.ReleasedLicense).
const (
	FileAPIVersion = forms.License
	FileKind       = "License"
)

// oldFileAPIVersion is the form mankit v4 still read; Verify refuses it, saying so, so its holder asks for a new file.
const oldFileAPIVersion = "elderlygate/mankit/license/v1"

// payload is what is signed.
type payload struct {
	ID       string              `json:"id"`
	Kind     Kind                `json:"kind"`
	For      string              `json:"for"`
	Products map[string][]string `json:"products,omitempty"`
	Lines    map[string][]int    `json:"lines,omitempty"`
	Issued   string              `json:"issued"`
	Until    string              `json:"until,omitempty"`
	KeyID    string              `json:"keyId"`
}

const day = "2006-01-02"

// Sign is the license file of l in FileAPIVersion, signed by s with the key l.KeyID; a license Check refuses is refused before anything is signed.
func Sign(l License, s Signer) ([]byte, error) {
	if err := l.Check(); err != nil {
		return nil, err
	}
	p := payload{ID: l.ID, Kind: l.Kind, For: l.For, Products: l.Products, Lines: l.Lines, Issued: l.Issued.UTC().Format(day), KeyID: l.KeyID}
	if !l.Until.IsZero() {
		p.Until = l.Until.UTC().Format(day)
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	sig, err := s.Sign(l.KeyID, body)
	if err != nil {
		return nil, fmt.Errorf("licenses: the key %s did not sign: %w", l.KeyID, err)
	}
	if len(sig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("licenses: the key %s gave no Ed25519 signature", l.KeyID)
	}
	f := file{APIVersion: FileAPIVersion, Kind: FileKind}
	f.Metadata.ID, f.Spec.Payload, f.Spec.Signature = l.ID, body, sig
	out, err := json.MarshalIndent(f, "", "  ")
	return append(out, '\n'), err
}

// Verify is the license raw holds once its signature over the payload's stored bytes checks against a key t trusts for this build; otherwise a Problem refused with the reason why.
func Verify(raw []byte, t Trust) (License, error) {
	if err := t.check(); err != nil {
		return License{}, err
	}
	// The spec and the payload take fields a newer nw-license adds, as one license serves several app versions (ADR-S15, CT-RULE-4).
	var f file
	var head struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Metadata   struct {
			ID string `json:"id"`
		} `json:"metadata"`
		Spec json.RawMessage `json:"spec"`
	}
	if err := decode(raw, &head, false); err == nil && head.APIVersion == oldFileAPIVersion {
		return License{}, refused(ReasonUnreadable, fmt.Sprintf("it is a license of the old form %s, which mankit v5 no longer reads; ask for a new license file", oldFileAPIVersion))
	}
	if err := decode(raw, &head, true); err != nil || !forms.Reads(FileAPIVersion, head.APIVersion) || head.Kind != FileKind || decode(head.Spec, &f.Spec, false) != nil || len(f.Spec.Payload) == 0 || len(f.Spec.Signature) == 0 {
		return License{}, refused(ReasonUnreadable, "it is not a license file")
	}
	f.Metadata.ID = head.Metadata.ID
	var p payload
	if err := decode(f.Spec.Payload, &p, false); err != nil {
		return License{}, refused(ReasonUnreadable, "its license cannot be read")
	}
	key, err := t.key(p.KeyID)
	if err != nil {
		return License{}, err
	}
	if !ed25519.Verify(key, f.Spec.Payload, f.Spec.Signature) {
		return License{}, refused(ReasonSignature, fmt.Sprintf("its signature does not match what it holds (key %s)", p.KeyID))
	}
	if f.Metadata.ID != p.ID {
		return License{}, refused(ReasonIDMismatch, fmt.Sprintf("its id %q is not the signed id %q", f.Metadata.ID, p.ID))
	}
	issued, ierr := time.Parse(day, p.Issued)
	var until time.Time
	var uerr error
	if p.Until != "" {
		until, uerr = time.Parse(day, p.Until)
	}
	if ierr != nil || uerr != nil {
		return License{}, refused(ReasonUnreadable, "its days are not dates")
	}
	l := License{ID: p.ID, Kind: p.Kind, For: p.For, Products: p.Products, Lines: p.Lines, Issued: issued, Until: until, KeyID: p.KeyID}
	if err := l.Check(); err != nil {
		return License{}, refused(ReasonUnreadable, err.Error())
	}
	return l, nil
}

// key is the public key id names for this build, or why the license is refused: a key of the other build (ADR-L5) or one this build does not trust (ADR-L6).
func (t Trust) key(id string) (ed25519.PublicKey, error) {
	this, other, build := t.Dev, t.Prod, "a dev build"
	if t.Release {
		this, other, build = t.Prod, t.Dev, "a release"
	}
	if k, ok := this[id]; ok {
		return k, nil
	}
	if _, ok := other[id]; ok {
		return nil, refused(ReasonOtherBuild, fmt.Sprintf("it is signed with the key %s of the other build, which %s does not take", id, build))
	}
	return nil, refused(ReasonUntrustedKey, fmt.Sprintf("it is signed with the key %q, which this build does not trust", id))
}

// ErrNotTaken is the code of every error Check gives: the license says something no app takes.
var ErrNotTaken = errors.New("licenses: no app takes this license")

// Check refuses, with ErrNotTaken, a license Sign would not write: anything contracts mankit/v3 license-payload refuses, any kind but KindLicense, or a license whose lines name other products than its products (ADR-L10); it needs no signer, so a tool checks a license before it reads a key.
func (l License) Check() error {
	if l.Kind != KindLicense {
		return fmt.Errorf("%w: the kind %q is not %s", ErrNotTaken, l.Kind, KindLicense)
	}
	if err := l.checkCommon(); err != nil {
		return err
	}
	if err := checkLines(l.Lines); err != nil {
		return err
	}
	switch {
	case len(l.Products) == 0:
		return fmt.Errorf("%w: a license names its products", ErrNotTaken)
	case l.Until.IsZero() == (len(l.Lines) == 0):
		return fmt.Errorf("%w: a license runs until a day or names the lines it opens, one of the two (ADR-L10)", ErrNotTaken)
	}
	if err := checkFeatures(l.Products); err != nil {
		return err
	}
	for product := range l.Lines {
		if _, ok := l.Products[product]; !ok || len(l.Lines) != len(l.Products) {
			return fmt.Errorf("%w: its lines name other products than its products (ADR-L10)", ErrNotTaken)
		}
	}
	return nil
}

// checkCommon refuses what no license takes: no id or one with a space, nobody named, no key, or a last day before its first.
func (l License) checkCommon() error {
	switch {
	case l.ID == "" || strings.ContainsFunc(l.ID, unicode.IsSpace):
		return fmt.Errorf("%w: its id %q is empty or holds a space", ErrNotTaken, l.ID)
	case strings.TrimSpace(l.For) == "":
		return fmt.Errorf("%w: it names nobody it is for", ErrNotTaken)
	case l.KeyID == "":
		return fmt.Errorf("%w: it names no key", ErrNotTaken)
	case !l.Until.IsZero() && date(l.Until).Before(date(l.Issued)):
		return fmt.Errorf("%w: its last day %s is before its first %s", ErrNotTaken, l.Until.Format(day), l.Issued.Format(day))
	}
	return nil
}

// checkFeatures refuses a product without an id, or one that names no feature, an empty one or one twice.
func checkFeatures(products map[string][]string) error {
	for product, ids := range products {
		if product == "" || len(ids) == 0 || slices.Contains(ids, "") || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids) {
			return fmt.Errorf("%w: the product %q names no feature, an empty one or one twice", ErrNotTaken, product)
		}
	}
	return nil
}

// checkLines refuses a product without an id, or one that names no line, one below 1 or one twice.
func checkLines(lines map[string][]int) error {
	for product, ns := range lines {
		if product == "" || len(ns) == 0 || slices.Min(append([]int{1}, ns...)) < 1 || len(slices.Compact(slices.Sorted(slices.Values(ns)))) != len(ns) {
			return fmt.Errorf("%w: the product %q names no line, one below 1 or one twice", ErrNotTaken, product)
		}
	}
	return nil
}

// decode decodes raw into v, refusing anything after it, and a field v does not have when closed.
func decode(raw []byte, v any, closed bool) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if closed {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return fmt.Errorf("more after the license")
	}
	return nil
}

func refused(reason, detail string) *problem.Problem {
	return problem.Fail(problem.TypeRefused, reason, detail)
}

// daysBetween is how many days from a to b, both taken as UTC dates.
func daysBetween(a, b time.Time) int {
	return int(date(b).Sub(date(a)).Hours() / 24)
}

func date(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
