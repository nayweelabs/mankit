package licenses_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/licenses"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// keys is a signer held in the test, as nw-license's would hold its keys.
type keys map[string]ed25519.PrivateKey

func (k keys) Sign(id string, message []byte) ([]byte, error) {
	p, ok := k[id]
	if !ok {
		return nil, errors.New("no such key")
	}
	return ed25519.Sign(p, message), nil
}

// signer is a signer with a prod key and a dev key, and the trust of a release and of a dev build in them.
func signer(t *testing.T) (keys, licenses.Trust, licenses.Trust) {
	t.Helper()
	prodPub, prod, _ := ed25519.GenerateKey(rand.Reader)
	devPub, dev, _ := ed25519.GenerateKey(rand.Reader)
	k := keys{"test-2026": prod, "dev-2026": dev}
	trust := func(release bool) licenses.Trust {
		return licenses.Trust{Release: release, Prod: map[string]ed25519.PublicKey{"test-2026": prodPub}, Dev: map[string]ed25519.PublicKey{"dev-2026": devPub}}
	}
	return k, trust(true), trust(false)
}

func day(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

// license is a license for designer's publishing-events until a day (ADR-L10).
var license = licenses.License{ID: "acme-2026", Kind: licenses.KindLicense, For: "Acme Ltd", Products: map[string][]string{"designer": {"publishing-events"}}, Issued: day("2026-11-06"), Until: day("2027-11-06"), KeyID: "test-2026"}

// perpetual is a license that never ends and opens designer's publishing-events and sync in Designer 1 (ADR-L10).
var perpetual = licenses.License{ID: "acme-perpetual", Kind: licenses.KindLicense, For: "Acme Ltd", Products: map[string][]string{"designer": {"publishing-events", "sync"}}, Lines: map[string][]int{"designer": {1}}, Issued: day("2026-11-06"), KeyID: "test-2026"}

// oldTrial is the payload of a trial key of the retired form a dev build wrote before the trial became a rule (ADR-L9).
const oldTrial = `{"id":"designer-1-trial","kind":"trial","for":"Designer 1","lines":{"designer":[1]},"issued":"2026-11-23","days":14,"keyId":"test-2026"}`

// oldAPIVersion and oldOrg are the form mankit v4 read for one release and an org license of it, as nw-license signed them before (ADR-L8).
const (
	oldAPIVersion = "elderlygate/mankit/license/v1"
	oldOrg        = `{"id":"acme-2026","kind":"org","for":"Acme Ltd","products":{"designer":["publishing-events"]},"issued":"2026-11-06","until":"2027-11-06","keyId":"test-2026"}`
)

// signAs is a license file of the form apiVersion holding body as it is, signed by k with the key test-2026, as no Sign of today writes it.
func signAs(t *testing.T, k keys, apiVersion, body string) []byte {
	t.Helper()
	var p struct{ ID string }
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	sig, _ := k.Sign("test-2026", []byte(body))
	raw, err := json.Marshal(map[string]any{"apiVersion": apiVersion, "kind": licenses.FileKind, "metadata": map[string]any{"id": p.ID}, "spec": map[string]any{"payload": []byte(body), "signature": sig}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sign(t *testing.T, k keys, l licenses.License) []byte {
	t.Helper()
	raw, err := licenses.Sign(l, k)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func reason(err error) string {
	var p *problem.Problem
	if errors.As(err, &p) && p.Type == problem.TypeRefused {
		return p.Reason
	}
	return ""
}

func TestASignedLicenseVerifiesAsSigned(t *testing.T) {
	k, release, _ := signer(t)
	got, err := licenses.Verify(sign(t, k, license), release)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != licenses.KindLicense || got.For != "Acme Ltd" || !got.Names("designer", "publishing-events") || !got.Until.Equal(license.Until) || got.KeyID != "test-2026" {
		t.Fatalf("license = %+v", got)
	}
	got, err = licenses.Verify(sign(t, k, perpetual), release)
	if err != nil || !got.Until.IsZero() || len(got.Lines["designer"]) != 1 || got.Lines["designer"][0] != 1 || got.Days() != 0 {
		t.Fatalf("a license that never ends = %+v, %v", got, err)
	}
}

// A file of the form v4 read for one release, and a trial key, are no license: each is refused as unreadable, and opens nothing (ADR-L8, L9).
func TestAnOldFileOrATrialKeyIsUnreadable(t *testing.T) {
	k, release, _ := signer(t)
	for name, raw := range map[string][]byte{
		"an old org license": signAs(t, k, oldAPIVersion, oldOrg),
		"a trial key":        signAs(t, k, licenses.FileAPIVersion, oldTrial),
	} {
		if _, err := licenses.Verify(raw, release); reason(err) != licenses.ReasonUnreadable {
			t.Errorf("%s: err = %v, want unreadable", name, err)
		}
	}
	_, err := licenses.Verify(signAs(t, k, oldAPIVersion, oldOrg), release)
	if want := "a license of the old form " + oldAPIVersion + ", which mankit v5 no longer reads; ask for a new license file"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("an old org license: err = %v, want %q", err, want)
	}
}

// A signing key pasted where a license goes, as `nw-licenser key list` prints its public key or as its key files keep it, is refused as unreadable with words that say what it is and how to make a license; other text stays "not a license file".
func TestASigningKeySaysWhatItIs(t *testing.T) {
	_, release, _ := signer(t)
	pub, private, _ := ed25519.GenerateKey(rand.Reader)
	b64 := base64.StdEncoding.EncodeToString(pub)
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	pubDer, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	const then = ", not a license. Make a license with `nw-licenser license create <file> --product <app> …` and paste that file's text."
	for name, tc := range map[string]struct{ raw, want string }{
		"a public key as key list prints it": {b64, "This is a signing key's public key" + then},
		"its .pub file":                      {b64 + "\n", "This is a signing key's public key" + then},
		"its key list row":                   {"dev-2026\t" + b64 + "\tfile\n", "This is a signing key's public key" + then},
		"a PEM public key":                   {string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDer})), "This is a signing key's public key" + then},
		"its .pem file":                      {string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "This is a signing key's private key" + then},
		"garbage":                            {"garbage", "it is not a license file"},
		"base64 of another length":           {base64.StdEncoding.EncodeToString([]byte("not thirty-two bytes")), "it is not a license file"},
		"two lines each with a key":          {b64 + "\n" + b64, "it is not a license file"},
	} {
		_, err := licenses.Verify([]byte(tc.raw), release)
		var p *problem.Problem
		if reason(err) != licenses.ReasonUnreadable || !errors.As(err, &p) || p.Detail != tc.want {
			t.Errorf("%s: err = %v, want unreadable %q", name, err, tc.want)
		}
	}
	// An app's checker names the app in the command.
	_, err = checker(t, release, "2026-11-19").Check([]byte(b64), false)
	if want := "--product designer …"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Check: err = %v, want it to name %q", err, want)
	}
}

// oldPayload is a license payload of the forms before license/v4 (mankit/v3 license-payload): each product a list of feature ids.
const oldPayload = `{"id":"acme-2026","kind":"license","for":"Acme Ltd","products":{"designer":["publishing-events"]},"issued":"2026-11-06","until":"2027-11-06","keyId":"test-2026"}`

// A license signed before license/v4, in naywee/mankit/license/v3 or the released elderlygate/mankit/license/v2, is read as before and opens the features it names: an issued license is never rewritten.
func TestALicenseOfAnOlderFormIsReadForGood(t *testing.T) {
	k, release, _ := signer(t)
	events := features.Feature{ID: "publishing-events", Tier: features.Enterprise}
	for form, schema := range map[string]string{licenses.FileAPIVersion: "mankit/v4/license-file.schema.json", "elderlygate/mankit/license/v2": "mankit/v3/license-file.schema.json"} {
		raw := signAs(t, k, form, oldPayload)
		if err := contracts.Validate(schema, raw); err != nil {
			t.Fatalf("not a %s file: %v\n%s", form, err, raw)
		}
		got, err := licenses.Verify(raw, release)
		if err != nil || got.ID != license.ID || !got.Opens("designer", events) || len(got.Tiers) != 0 || !got.Until.Equal(license.Until) {
			t.Fatalf("a %s file = %+v, %v", form, got, err)
		}
		other := edit(t, raw, func(f map[string]any) { f["apiVersion"] = "naywee/mankit/license/v9" })
		if _, err := licenses.Verify(other, release); reason(err) != licenses.ReasonUnreadable {
			t.Fatalf("a license of a form mankit does not know: err = %v, want unreadable", err)
		}
	}
}

// tiered is a license/v4 license naming acme-app's tier, and an extra feature when extra is given (ADR-L2).
func tiered(tier features.Tier, extra ...string) licenses.License {
	l := licenses.License{ID: "acme-tier", Kind: licenses.KindLicense, For: "Ada Lovelace", Tiers: map[string]features.Tier{"acme-app": tier}, Issued: day("2026-12-01"), Until: day("2027-12-01"), KeyID: "test-2026"}
	if len(extra) > 0 {
		l.Products = map[string][]string{"acme-app": extra}
	}
	return l
}

// A tier opens every lockable feature of its tier and below in its product, and nothing in another; a feature named beside it opens too, and a free one needs no license (ADR-L2).
func TestATierOpensEveryFeatureAtOrBelowIt(t *testing.T) {
	k, release, _ := signer(t)
	free := features.Feature{ID: "edit"}
	export := features.Feature{ID: "export", Tier: features.Pro}
	sync := features.Feature{ID: "sync", Tier: features.Enterprise}
	for _, tc := range []struct {
		name  string
		l     licenses.License
		opens map[string][]features.Feature // by product, the features it opens; the rest of edit, export and sync it does not
	}{
		{"tier enterprise", tiered(features.Enterprise), map[string][]features.Feature{"acme-app": {export, sync}}},
		{"tier pro", tiered(features.Pro), map[string][]features.Feature{"acme-app": {export}}},
		{"tier pro and sync", tiered(features.Pro, "sync"), map[string][]features.Feature{"acme-app": {export, sync}}},
	} {
		got, err := licenses.Verify(sign(t, k, tc.l), release)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, product := range []string{"acme-app", "other-app"} {
			for _, f := range []features.Feature{free, export, sync} {
				want := slices.ContainsFunc(tc.opens[product], func(o features.Feature) bool { return o.ID == f.ID })
				if got.Opens(product, f) != want {
					t.Errorf("%s: Opens(%s, %s) = %t, want %t", tc.name, product, f.ID, !want, want)
				}
			}
		}
	}
}

// edit is the license file raw with change made to it as JSON, as someone with a text editor would.
func edit(t *testing.T, raw []byte, change func(f map[string]any)) []byte {
	t.Helper()
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	change(f)
	out, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The signature covers the payload's bytes as stored: a change to one byte of what it holds is refused.
func TestAChangedLicenseIsRefusedForItsSignature(t *testing.T) {
	k, release, _ := signer(t)
	raw := edit(t, sign(t, k, license), func(f map[string]any) {
		spec := f["spec"].(map[string]any)
		body, _ := base64.StdEncoding.DecodeString(spec["payload"].(string))
		spec["payload"] = base64.StdEncoding.EncodeToString(bytes.Replace(body, []byte("2027-11-06"), []byte("2099-11-06"), 1))
	})
	if _, err := licenses.Verify(raw, release); reason(err) != licenses.ReasonSignature {
		t.Fatalf("err = %v, want refused for its signature", err)
	}
}

// The file's id names it only while it is the signed one (ADR-S15).
func TestAFileWhoseIdIsNotTheSignedOneIsRefused(t *testing.T) {
	k, release, _ := signer(t)
	raw := edit(t, sign(t, k, license), func(f map[string]any) { f["metadata"] = map[string]any{"id": "other"} })
	if _, err := licenses.Verify(raw, release); reason(err) != licenses.ReasonIDMismatch {
		t.Fatalf("err = %v, want refused for its id", err)
	}
}

// A release takes prod keys only, a dev build dev keys only (ADR-L5); a key neither trusts is untrusted (ADR-L6).
func TestEachBuildTakesItsOwnKeysOnly(t *testing.T) {
	k, release, dev := signer(t)
	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	k["other"] = stranger
	devLicense := license
	devLicense.KeyID = "dev-2026"
	unknown := license
	unknown.KeyID = "other"
	for name, c := range map[string]struct {
		l     licenses.License
		trust licenses.Trust
		want  string
	}{
		"a dev key on a release": {devLicense, release, licenses.ReasonOtherBuild},
		"a prod key on dev":      {license, dev, licenses.ReasonOtherBuild},
		"a key nobody trusts":    {unknown, release, licenses.ReasonUntrustedKey},
		"a dev key on dev":       {devLicense, dev, ""},
	} {
		if _, err := licenses.Verify(sign(t, k, c.l), c.trust); reason(err) != c.want || (c.want == "" && err != nil) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}

func TestWhatIsNoLicenseFileIsUnreadable(t *testing.T) {
	k, release, _ := signer(t)
	payload := base64.StdEncoding.EncodeToString([]byte(`{"kind":"license"}`))
	other := edit(t, sign(t, k, license), func(f map[string]any) { f["apiVersion"] = "elderlygate/mankit/license/v3" })
	for _, raw := range []string{"", "not json", `{"payload":"","signature":""}`, `{"payload":"` + payload + `","signature":"AA==","more":1}`, string(other)} {
		if _, err := licenses.Verify([]byte(raw), release); reason(err) != licenses.ReasonUnreadable {
			t.Errorf("%q: err = %v, want unreadable", raw, err)
		}
	}
}

// counted is a signer that counts what it is asked to sign, so a test sees Sign refuse before it reaches a key.
type counted struct {
	keys
	asked int
}

func (c *counted) Sign(id string, message []byte) ([]byte, error) {
	c.asked++
	return c.keys.Sign(id, message)
}

// Check and Sign refuse the same licenses, one table for both: Sign refuses each before it asks its signer, and takes what Check takes.
func TestCheckRefusesExactlyWhatSignRefuses(t *testing.T) {
	k, _, _ := signer(t)
	lic := func(change func(*licenses.License)) licenses.License {
		l := license
		l.Products = map[string][]string{"designer": {"publishing-events"}}
		change(&l)
		return l
	}
	for _, tc := range []struct {
		name  string
		l     licenses.License
		taken bool
	}{
		{"a license until a day", license, true},
		{"a license that names lines", perpetual, true},
		{"a one-day license", lic(func(l *licenses.License) { l.Until = l.Issued }), true},
		{"a trial", lic(func(l *licenses.License) { l.Kind = "trial" }), false},
		{"an unknown kind", lic(func(l *licenses.License) { l.Kind = "site" }), false},
		{"an old org kind", lic(func(l *licenses.License) { l.Kind = "org" }), false},
		{"no id", lic(func(l *licenses.License) { l.ID = "" }), false},
		{"an id with a space", lic(func(l *licenses.License) { l.ID = "acme 2026" }), false},
		{"nobody named", lic(func(l *licenses.License) { l.For = "  " }), false},
		{"no key", lic(func(l *licenses.License) { l.KeyID = "" }), false},
		{"a last day before its first", lic(func(l *licenses.License) { l.Until = day("2026-01-01") }), false},
		{"a license naming no product", lic(func(l *licenses.License) { l.Products = nil }), false},
		{"a product with no id", lic(func(l *licenses.License) { l.Products = map[string][]string{"": {"publishing-events"}} }), false},
		{"a product naming no feature", lic(func(l *licenses.License) { l.Products = map[string][]string{"designer": {}} }), false},
		{"a product naming an empty feature", lic(func(l *licenses.License) { l.Products = map[string][]string{"designer": {"publishing-events", ""}} }), false},
		{"a product naming a feature twice", lic(func(l *licenses.License) {
			l.Products = map[string][]string{"designer": {"publishing-events", "publishing-events"}}
		}), false},
		{"a product naming a tier", tiered(features.Enterprise), true},
		{"a product naming a tier and a feature", tiered(features.Pro, "sync"), true},
		{"a product naming the tier free", tiered(features.Free), false},
		{"a product naming a tier there is not", tiered("gold"), false},
		{"a product naming neither a tier nor a feature", tiered(""), false},
		{"a tier and a feature list with none", lic(func(l *licenses.License) {
			l.Tiers = map[string]features.Tier{"designer": features.Pro}
			l.Products["designer"] = []string{}
		}), false},
		{"lines of a product named by its tier", lic(func(l *licenses.License) {
			l.Until, l.Tiers, l.Lines = time.Time{}, map[string]features.Tier{"kanban": features.Pro}, map[string][]int{"designer": {1}, "kanban": {2}}
		}), true},
		{"a license with neither until nor lines", lic(func(l *licenses.License) { l.Until = time.Time{} }), false},
		{"a license with both until and lines", lic(func(l *licenses.License) { l.Lines = map[string][]int{"designer": {1}} }), false},
		{"lines of another product", lic(func(l *licenses.License) { l.Until, l.Lines = time.Time{}, map[string][]int{"kanban": {1}} }), false},
		{"lines of fewer products", lic(func(l *licenses.License) {
			l.Until, l.Products, l.Lines = time.Time{}, map[string][]string{"designer": {"publishing-events"}, "kanban": {"sync"}}, map[string][]int{"designer": {1}}
		}), false},
		{"a line below 1", lic(func(l *licenses.License) { l.Until, l.Lines = time.Time{}, map[string][]int{"designer": {0}} }), false},
		{"a line twice", lic(func(l *licenses.License) { l.Until, l.Lines = time.Time{}, map[string][]int{"designer": {1, 1}} }), false},
		{"a product naming no line", lic(func(l *licenses.License) { l.Until, l.Lines = time.Time{}, map[string][]int{"designer": {}} }), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &counted{keys: k}
			checkErr := tc.l.Check()
			_, signErr := licenses.Sign(tc.l, s)
			if tc.taken {
				if checkErr != nil || signErr != nil {
					t.Fatalf("check = %v, sign = %v; want both taken", checkErr, signErr)
				}
				return
			}
			if !errors.Is(checkErr, licenses.ErrNotTaken) || !errors.Is(signErr, licenses.ErrNotTaken) {
				t.Fatalf("check = %v, sign = %v; want both ErrNotTaken", checkErr, signErr)
			}
			if s.asked != 0 {
				t.Fatalf("Sign asked its signer %d times for a license Check refuses", s.asked)
			}
		})
	}
}

func TestAKeyThatIsNoEd25519KeyIsAnErrorNotAPanic(t *testing.T) {
	k, release, _ := signer(t)
	release.Prod["test-2026"] = ed25519.PublicKey("short")
	if _, err := licenses.Verify(sign(t, k, license), release); err == nil {
		t.Fatal("verified with a malformed key")
	}
}

// A signed file meets contracts mankit/v5 license-file and its payload mankit/v5 license-payload, the home of what each field means.
func TestASignedFileMeetsItsSchema(t *testing.T) {
	k, _, _ := signer(t)
	for _, l := range []licenses.License{license, perpetual, tiered(features.Pro, "sync")} {
		raw := sign(t, k, l)
		if err := contracts.Validate("mankit/v5/license-file.schema.json", raw); err != nil {
			t.Fatalf("%s file: %v\n%s", l.ID, err, raw)
		}
		var f struct{ Spec struct{ Payload []byte } }
		if err := json.Unmarshal(raw, &f); err != nil {
			t.Fatal(err)
		}
		if err := contracts.Validate("mankit/v5/license-payload.schema.json", f.Spec.Payload); err != nil {
			t.Fatalf("%s payload: %v\n%s", l.ID, err, f.Spec.Payload)
		}
	}
}

// A field a newer nw-license adds to the spec or the signed payload is passed over, and the signature still covers the payload's every byte (ADR-S15, CT-RULE-4).
func TestANewerFileWithFieldsItDoesNotKnowIsTaken(t *testing.T) {
	k, release, _ := signer(t)
	body := []byte(`{"id":"acme-2026","kind":"license","for":"Acme Ltd","products":{"designer":["publishing-events"]},"issued":"2026-11-06","until":"2027-11-06","keyId":"test-2026","note":"issued for testing"}`)
	sig, _ := k.Sign("test-2026", body)
	raw, _ := json.Marshal(map[string]any{
		"apiVersion": licenses.FileAPIVersion, "kind": licenses.FileKind, "metadata": map[string]any{"id": "acme-2026"},
		"spec": map[string]any{"payload": body, "signature": sig, "note": "from a newer nw-license"},
	})
	got, err := licenses.Verify(raw, release)
	if err != nil || got.ID != "acme-2026" || !got.Names("designer", "publishing-events") {
		t.Fatalf("license = %+v, %v", got, err)
	}
	changed := edit(t, raw, func(f map[string]any) {
		spec := f["spec"].(map[string]any)
		spec["payload"] = base64.StdEncoding.EncodeToString(bytes.Replace(body, []byte(`"note":"issued for testing"`), []byte(`"note":"issued for testinG"`), 1))
	})
	if _, err := licenses.Verify(changed, release); reason(err) != licenses.ReasonSignature {
		t.Fatalf("a changed unknown field: err = %v, want refused for its signature", err)
	}
}

// The released forms of license show answer each feature without its variable (mankit/v3 license-show); the answer it was made from keeps it.
func TestShowReleasedLeavesOutEachVariable(t *testing.T) {
	s := licenses.Show{Features: []licenses.FeatureRow{{State: features.State{Feature: features.Feature{ID: "sync"}, By: features.Env, Variable: "NW_DESIGNER_FEATURE_SYNC_OFF"}}}}
	released := s.Released().(licenses.Show)
	if released.Features[0].Variable != "" || s.Features[0].Variable == "" {
		t.Fatalf("released %+v, from %+v", released.Features, s.Features)
	}
}

// license show of an app with a pro feature counts it and meets mankit/v5 license-show on a contract that declares it; an app without one meets mankit/v4 with no count,
// as v4 has no pro (an app with a pro feature answers its v4 contract without it, TestAnOlderContractShowsNoProFeature); the released forms leave the count out.
func TestShowCountsAProFeatureOnEnvelopeV3(t *testing.T) {
	org(t)
	_, release, _ := signer(t)
	store := features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	c := checkerOf(t, "acme-app", release, "2026-11-19", 1)
	s, err := c.Show(features.New(tiered, store, c.Closer(tiered)))
	if err != nil {
		t.Fatal(err)
	}
	if s.Counts != (licenses.Counts{Free: 2, Pro: 1, Enterprise: 2, On: 2, Locked: 3}) {
		t.Fatalf("counts = %+v", s.Counts)
	}
	noPro := []features.Feature{tiered[0], tiered[2]}
	older, err := c.Show(features.New(noPro, store, c.Closer(noPro)))
	if err != nil {
		t.Fatal(err)
	}
	app := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate", Envelope: "v2"}, {Version: "v2", Org: "naywee", Envelope: "v3"}, {Version: "v3", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	for _, tc := range []struct {
		contract, schema string
		show             licenses.Show
	}{{"v3", "mankit/v5/license-show.schema.json", s}, {"v2", "mankit/v4/license-show.schema.json", older}} {
		var out bytes.Buffer
		if err := serve.Encode(&out, app.Answer("", tc.contract, licenses.ShowKind, tc.show)); err != nil {
			t.Fatal(err)
		}
		if err := contracts.Validate(tc.schema, out.Bytes()); err != nil {
			t.Fatalf("contract %s: not %s: %v\n%s", tc.contract, tc.schema, err, out.Bytes())
		}
		if tc.contract == "v2" && strings.Contains(out.String(), `"pro":`) {
			t.Fatalf("contract %s answers pro: %s", tc.contract, out.Bytes())
		}
	}
	released, err := json.Marshal(s.Released())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(released), `"pro":`) || !strings.Contains(string(released), `"enterprise":2`) {
		t.Fatalf("released = %s, want counts without pro", released)
	}
}

// An app with a pro feature answers license show in a contract on mankit/v4 without the pro feature, its counts without it too, meeting mankit/v4 license-show; its mankit/v5 contract shows it.
func TestAnOlderContractShowsNoProFeature(t *testing.T) {
	org(t)
	_, release, _ := signer(t)
	store := features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}
	tiered := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	c := checkerOf(t, "acme-app", release, "2026-11-19", 1)
	s, err := c.Show(features.New(tiered, store, c.Closer(tiered)))
	if err != nil {
		t.Fatal(err)
	}
	app := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v2", Org: "naywee", Envelope: "v3"}, {Version: "v3", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	for _, tc := range []struct {
		contract, schema string
		export           bool
	}{{"v2", "mankit/v4/license-show.schema.json", false}, {"v3", "mankit/v5/license-show.schema.json", true}} {
		var out bytes.Buffer
		if err := serve.Encode(&out, app.Answer("", tc.contract, licenses.ShowKind, s)); err != nil {
			t.Fatal(err)
		}
		if err := contracts.Validate(tc.schema, out.Bytes()); err != nil {
			t.Fatalf("contract %s: not %s: %v\n%s", tc.contract, tc.schema, err, out.Bytes())
		}
		var e struct {
			Data struct {
				Counts   struct{ Locked int }
				Features []struct{ ID string }
			}
		}
		if err := json.Unmarshal(out.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if got := slices.ContainsFunc(e.Data.Features, func(f struct{ ID string }) bool { return f.ID == "export" }); got != tc.export {
			t.Fatalf("contract %s shows export: %v\n%s", tc.contract, got, out.Bytes())
		}
		// Export, sync and mankit's own mcp are locked with no license; a contract without export counts the two left.
		if want := map[bool]int{true: 3, false: 2}[tc.export]; e.Data.Counts.Locked != want {
			t.Fatalf("contract %s: locked %d, want %d\n%s", tc.contract, e.Data.Counts.Locked, want, out.Bytes())
		}
	}
}

// license list, show <id> and show name what a license opens per product, its tier among it, on a contract on mankit/v5; a contract on mankit/v4 answers as before, without it.
func TestTheLicenseRowsNameTheTierOnMankitV5(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, appFile(t, "acme-app", "acme-tier"), sign(t, k, tiered(features.Enterprise, "export")))
	c := checkerOf(t, "acme-app", release, "2026-12-02", 1)
	tiers := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "sync", Title: "Sync", Covers: "copies", Tier: features.Enterprise}}
	s, err := c.Show(features.New(tiers, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, c.Closer(tiers)))
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.List()
	if err != nil {
		t.Fatal(err)
	}
	one, err := c.License("acme-tier")
	if err != nil {
		t.Fatal(err)
	}
	app := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v2", Org: "naywee", Envelope: "v3"}, {Version: "v3", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	for _, contract := range []string{"v2", "v3"} {
		set := map[string]string{"v2": "mankit/v4/", "v3": "mankit/v5/"}[contract]
		for _, tc := range []struct {
			kind, schema string
			data         any
		}{{licenses.ShowKind, "license-show", s}, {licenses.ListKind, "license-list", l}, {licenses.LicenseKind, "license", one}} {
			var out bytes.Buffer
			if err := serve.Encode(&out, app.Answer("", contract, tc.kind, tc.data)); err != nil {
				t.Fatal(err)
			}
			if err := contracts.Validate(set+tc.schema+".schema.json", out.Bytes()); err != nil {
				t.Fatalf("contract %s %s: %v\n%s", contract, tc.kind, err, out.Bytes())
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, out.Bytes()); err != nil {
				t.Fatal(err)
			}
			named := strings.Contains(compact.String(), `"products":{"acme-app":{"tier":"enterprise","features":["export"]}}`)
			if named != (contract == "v3") {
				t.Fatalf("contract %s %s names the products: %t\n%s", contract, tc.kind, named, out.Bytes())
			}
		}
	}
}

// license show, list and show <id> on a contract on mankit/v6 answer as on mankit/v5, the pro feature, its counts and the products kept, meeting mankit/v5, as mankit/v6 holds only ConfigList.
func TestTheLicenseAnswersOnMankitV6AreV5s(t *testing.T) {
	org(t)
	k, release, _ := signer(t)
	put(t, appFile(t, "acme-app", "acme-tier"), sign(t, k, tiered(features.Enterprise, "export")))
	c := checkerOf(t, "acme-app", release, "2026-12-02", 1)
	pro := []features.Feature{{ID: "edit", Title: "Edit", Covers: "changes"}, {ID: "export", Title: "Export", Covers: "files", Tier: features.Pro}}
	s, err := c.Show(features.New(pro, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }}, c.Closer(pro)))
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.List()
	if err != nil {
		t.Fatal(err)
	}
	one, err := c.License("acme-tier")
	if err != nil {
		t.Fatal(err)
	}
	app := serve.App{ID: "acme-app", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v3", Org: "naywee", Envelope: "v3", Mankit: "v5"}, {Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v6"}}}
	data := func(contract, kind string, v any) []byte {
		var out bytes.Buffer
		if err := serve.Encode(&out, app.Answer("", contract, kind, v)); err != nil {
			t.Fatal(err)
		}
		var e struct{ Data json.RawMessage }
		if err := json.Unmarshal(out.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		if contract == "v4" {
			if err := contracts.Validate("mankit/v5/"+map[string]string{licenses.ShowKind: "license-show", licenses.ListKind: "license-list", licenses.LicenseKind: "license"}[kind]+".schema.json", out.Bytes()); err != nil {
				t.Fatalf("contract v4 %s: %v\n%s", kind, err, out.Bytes())
			}
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, e.Data); err != nil {
			t.Fatal(err)
		}
		return compact.Bytes()
	}
	for _, tc := range []struct {
		kind, kept string
		v          any
	}{{licenses.ShowKind, `"pro":1`, s}, {licenses.ListKind, `"products":{"acme-app":`, l}, {licenses.LicenseKind, `"products":{"acme-app":`, one}} {
		v5, v6 := data("v3", tc.kind, tc.v), data("v4", tc.kind, tc.v)
		if !bytes.Equal(v5, v6) || !strings.Contains(string(v6), tc.kept) {
			t.Fatalf("%s on mankit/v6 = %s, want v5's %s with %s", tc.kind, v6, v5, tc.kept)
		}
	}
}
