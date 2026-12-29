// Package licenses is what unlocks an app's pro and enterprise features: Ed25519-signed license files, checked offline (ADR-L1) against the keys the app's build trusts (ADR-L5, L6), one active per app (ADR-L8), and the trial, a rule with no signature (ADR-L9); nw-license signs with Sign, every app checks with a Checker.
package licenses

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/configdoc"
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

// License is what a license file says, all of it signed; contracts mankit/v5 license-payload says what each field means, license-file the file around it.
// What it opens per product is Products, the feature ids it names, and Tiers, the tier it names, either or both (ADR-L2, L8); a license/v3 or v2 file names no tier.
type License struct {
	ID       string
	Kind     Kind
	For      string
	Products map[string][]string
	Tiers    map[string]features.Tier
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

// Opens reports whether the license opens the feature f of the product id: it names f, or f is lockable and the product's tier is at or above f's, the tier taken from the app's feature list (ADR-L2).
func (l License) Opens(product string, f features.Feature) bool {
	return l.Names(product, f.ID) || f.Lockable() && l.Tiers[product].AtLeast(f.Tier)
}

// Product is what a license opens in one product, as a license/v4 file signs it and a license row on mankit/v5 shows it (contracts mankit/v5 license-payload product).
type Product struct {
	Tier     features.Tier `json:"tier,omitempty" yaml:"tier,omitempty"`
	Features []string      `json:"features,omitempty" yaml:"features,omitempty"`
}

// String is what p opens as a table shows it: its tier, then its features, joined by " + ", as "pro + export".
func (p Product) String() string {
	words := slices.Clone(p.Features)
	if p.Tier != "" {
		words = append([]string{string(p.Tier)}, words...)
	}
	return strings.Join(words, " + ")
}

// opened is what the license opens per product it names, the one home of joining Products and Tiers.
func (l License) opened() map[string]Product {
	out := map[string]Product{}
	for product, ids := range l.Products {
		out[product] = Product{Tier: l.Tiers[product], Features: ids}
	}
	for product, tier := range l.Tiers {
		out[product] = Product{Tier: tier, Features: l.Products[product]}
	}
	return out
}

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

// fileSchema is the license file's schema, read through the shared reader (G-CODE-9).
const fileSchema = "mankit/v7/license-file.schema.json"

// file is a license file on disk (contracts mankit/v5 license-file, and mankit/v4 for the forms before it).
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

// The license file's forms and kind (ADR-S15, contracts apiversion/v2 forms.yaml): Sign writes FileForm; Verify reads it, FileAPIVersion, the form Sign wrote before it, and the released form before that (forms.ReleasedLicense).
const (
	FileForm = forms.License
	// FileAPIVersion is the license file's form before FileForm.
	//
	// Deprecated: it is the earlier form license/v3 that Verify still reads; use FileForm for what Sign writes.
	FileAPIVersion = forms.PreviousLicense
	FileKind       = "License"
)

// payload is what is signed; each product is a Product in a FileForm file (mankit/v5 license-payload) and a list of feature ids in an older one (mankit/v3 license-payload).
type payload struct {
	ID       string                     `json:"id"`
	Kind     Kind                       `json:"kind"`
	For      string                     `json:"for"`
	Products map[string]json.RawMessage `json:"products,omitempty"`
	Lines    map[string][]int           `json:"lines,omitempty"`
	Issued   string                     `json:"issued"`
	Until    string                     `json:"until,omitempty"`
	KeyID    string                     `json:"keyId"`
}

// open reads the products of p, a payload of a file in apiVersion, into the feature ids and the tiers they name; an entry that names neither stays in products, empty, so Check refuses it.
func (p payload) open(apiVersion string) (products map[string][]string, tiers map[string]features.Tier, err error) {
	for product, raw := range p.Products {
		var o Product
		if apiVersion == FileForm {
			err = decode(raw, &o, false)
		} else {
			err = decode(raw, &o.Features, false)
		}
		if err != nil {
			return nil, nil, err
		}
		if o.Tier != "" {
			tiers = add(tiers, product, o.Tier)
		}
		if o.Features != nil || o.Tier == "" {
			products = add(products, product, o.Features)
		}
	}
	return products, tiers, nil
}

// add is m with v at k, made when m is nil.
func add[V any](m map[string]V, k string, v V) map[string]V {
	if m == nil {
		m = map[string]V{}
	}
	m[k] = v
	return m
}

const day = "2006-01-02"

// Sign is the license file of l in FileForm, signed by s with the key l.KeyID; a license Check refuses is refused before anything is signed.
func Sign(l License, s Signer) ([]byte, error) {
	if err := l.Check(); err != nil {
		return nil, err
	}
	p := payload{ID: l.ID, Kind: l.Kind, For: l.For, Products: map[string]json.RawMessage{}, Lines: l.Lines, Issued: l.Issued.UTC().Format(day), KeyID: l.KeyID}
	for product, o := range l.opened() {
		raw, err := json.Marshal(o)
		if err != nil {
			return nil, err
		}
		p.Products[product] = raw
	}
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
	f := file{APIVersion: FileForm, Kind: FileKind}
	f.Metadata.ID, f.Spec.Payload, f.Spec.Signature = l.ID, body, sig
	out, err := json.MarshalIndent(f, "", "  ")
	return append(out, '\n'), err
}

// Verify is the license raw holds once its signature over the payload's stored bytes checks against a key t trusts for this build; otherwise a Problem refused with the reason why.
func Verify(raw []byte, t Trust) (License, error) {
	return verify(raw, t, "<app>")
}

// verify is Verify, its refusal of a signing key naming app in the command that makes a license instead.
func verify(raw []byte, t Trust, app string) (License, error) {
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
	if err := decode(raw, &head, false); err == nil && head.APIVersion == forms.RefusedLicense {
		return License{}, refused(ReasonUnreadable, fmt.Sprintf("it is a license of the old form %s, which mankit v5 no longer reads; ask for a new license file", forms.RefusedLicense))
	}
	if err := decode(configdoc.Fill(fileSchema, raw), &head, true); err != nil || !forms.Reads(FileForm, head.APIVersion) || head.Kind != FileKind || decode(head.Spec, &f.Spec, false) != nil || len(f.Spec.Payload) == 0 || len(f.Spec.Signature) == 0 {
		if what := keyText(raw); what != "" {
			return License{}, refused(ReasonUnreadable, fmt.Sprintf("This is a signing key's %s, not a license. Make a license with `nw-licenser license create <file> --product %s …` and paste that file's text.", what, app))
		}
		return License{}, refused(ReasonUnreadable, "it is not a license file")
	}
	f.Metadata.ID = head.Metadata.ID
	var p payload
	var products map[string][]string
	var tiers map[string]features.Tier
	err := decode(f.Spec.Payload, &p, false)
	if err == nil {
		products, tiers, err = p.open(head.APIVersion)
	}
	if err != nil {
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
	l := License{ID: p.ID, Kind: p.Kind, For: p.For, Products: products, Tiers: tiers, Lines: p.Lines, Issued: issued, Until: until, KeyID: p.KeyID}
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

// Check refuses, with ErrNotTaken, a license Sign would not write: anything contracts mankit/v5 license-payload refuses, any kind but KindLicense, or a license whose lines name other products than its products (ADR-L10); it needs no signer, so a tool checks a license before it reads a key.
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
	opened := l.opened()
	switch {
	case len(opened) == 0:
		return fmt.Errorf("%w: a license names its products", ErrNotTaken)
	case l.Until.IsZero() == (len(l.Lines) == 0):
		return fmt.Errorf("%w: a license runs until a day or names the lines it opens, one of the two (ADR-L10)", ErrNotTaken)
	}
	if err := checkProducts(opened, l.Products); err != nil {
		return err
	}
	for product := range l.Lines {
		if _, ok := opened[product]; !ok || len(l.Lines) != len(opened) {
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

// checkProducts refuses a product without an id, one that names no tier and no feature, one with a tier that is not pro or enterprise (a license never names free), and one whose features, when it names them (a key of products), are none, an empty one or one twice.
func checkProducts(opened map[string]Product, products map[string][]string) error {
	for product, o := range opened {
		_, named := products[product]
		ids := o.Features
		switch {
		case product == "":
			return fmt.Errorf("%w: a product has no id", ErrNotTaken)
		case o.Tier == "" && !named:
			return fmt.Errorf("%w: the product %q names no tier or feature", ErrNotTaken, product)
		case o.Tier != "" && !o.Tier.AtLeast(features.Pro):
			return fmt.Errorf("%w: the product %q names the tier %q, not pro or enterprise", ErrNotTaken, product, o.Tier)
		case named && (len(ids) == 0 || slices.Contains(ids, "") || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != len(ids)):
			return fmt.Errorf("%w: the product %q names an empty feature list, an empty feature or one twice", ErrNotTaken, product)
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

// keyText is what kind of signing key raw is, as nw-licenser shows or keeps one: "public key" for an Ed25519 public key in base64 (`key list`, or its .pub file), alone or in its `key list` row, "private key" for a PEM file holding one (its .pem), "public key" for a PEM public key; "" when raw is none of them.
func keyText(raw []byte) string {
	text := bytes.TrimSpace(raw)
	if block, _ := pem.Decode(text); block != nil {
		switch {
		case strings.Contains(block.Type, "PRIVATE KEY"):
			return "private key"
		case block.Type == "PUBLIC KEY":
			return "public key"
		}
		return ""
	}
	if bytes.ContainsAny(text, "\n") {
		return ""
	}
	for _, field := range strings.Fields(string(text)) {
		if b, err := base64.StdEncoding.DecodeString(field); err == nil && len(b) == ed25519.PublicKeySize {
			return "public key"
		}
	}
	return ""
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
