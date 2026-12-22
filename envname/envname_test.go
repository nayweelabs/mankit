package envname

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func fake(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestTheNewNameWorksWithoutANotice(t *testing.T) {
	var w bytes.Buffer
	v, ok := LookupIn(fake(map[string]string{"NW_SHOP_DIR": "/a"}), &w, "NW_SHOP_DIR", "SHOP_DIR")
	if !ok || v != "/a" || w.Len() != 0 {
		t.Fatalf("got %q, %v, notice %q", v, ok, w.String())
	}
}

func TestTheOldNameWorksWithANoticeNamingTheNewOne(t *testing.T) {
	var w bytes.Buffer
	v, ok := LookupIn(fake(map[string]string{"SHOP_DIR": "/b"}), &w, "NW_SHOP_DIR", "SHOP_DIR")
	if !ok || v != "/b" {
		t.Fatalf("got %q, %v", v, ok)
	}
	if n := w.String(); strings.Count(n, "\n") != 1 || !strings.Contains(n, "SHOP_DIR") || !strings.Contains(n, "NW_SHOP_DIR") {
		t.Fatalf("notice %q, want one line naming both", n)
	}
}

func TestTheNewNameWinsWhenBothAreSet(t *testing.T) {
	var w bytes.Buffer
	v, _ := LookupIn(fake(map[string]string{"NW_SHOP_DIR": "/a", "SHOP_DIR": "/b"}), &w, "NW_SHOP_DIR", "SHOP_DIR")
	if v != "/a" || w.Len() != 0 {
		t.Fatalf("got %q, notice %q", v, w.String())
	}
}

func TestAnEmptyNewNameStillWins(t *testing.T) {
	v, ok := LookupIn(fake(map[string]string{"NW_SHOP_DIR": "", "SHOP_DIR": "/b"}), &bytes.Buffer{}, "NW_SHOP_DIR", "SHOP_DIR")
	if !ok || v != "" {
		t.Fatalf("got %q, %v", v, ok)
	}
}

func TestNeitherSetIsNotFound(t *testing.T) {
	var w bytes.Buffer
	if _, ok := LookupIn(fake(nil), &w, "NW_SHOP_DIR", "SHOP_DIR"); ok || w.Len() != 0 {
		t.Fatalf("found %v, notice %q", ok, w.String())
	}
}

func TestLookupReadsTheProcessEnvironment(t *testing.T) {
	t.Setenv("SHOP_DIR_OLD_T", "/b")
	if v, ok := Lookup("NW_SHOP_DIR_NEW_T", "SHOP_DIR_OLD_T"); !ok || v != "/b" {
		t.Fatalf("got %q, %v", v, ok)
	}
	t.Setenv("NW_SHOP_DIR_NEW_T", "/a")
	if v, _ := Lookup("NW_SHOP_DIR_NEW_T", "SHOP_DIR_OLD_T"); v != "/a" {
		t.Fatalf("got %q, want the new one", v)
	}
}

func TestTheNoticePrintsOnceAcrossCallsEvenAfterTheNewNameWasSet(t *testing.T) {
	var w bytes.Buffer
	old := stderr
	stderr = &w
	t.Cleanup(func() { stderr = old })
	const newName, oldName = "NW_SHOP_ONCE_T", "SHOP_ONCE_T"
	noticed.Delete(oldName)

	if _, ok := Lookup(newName, oldName); ok || w.Len() != 0 {
		t.Fatalf("neither set: found %v, notice %q", ok, w.String())
	}
	t.Setenv(newName, "/a")
	t.Setenv(oldName, "/b")
	if v, _ := Lookup(newName, oldName); v != "/a" || w.Len() != 0 {
		t.Fatalf("new set: got %q, notice %q", v, w.String())
	}
	os.Unsetenv(newName)
	for i := 0; i < 3; i++ {
		if v, ok := Lookup(newName, oldName); !ok || v != "/b" {
			t.Fatalf("old name: got %q, %v", v, ok)
		}
	}
	if n := w.String(); strings.Count(n, "\n") != 1 || !strings.Contains(n, newName) {
		t.Fatalf("notice %q, want exactly one line naming %s", n, newName)
	}
}

func TestNameIsInCapitalsWithUnderscores(t *testing.T) {
	if got := Name("acme-app.x", "actor.source"); got != "NW_ACME_APP_X_ACTOR_SOURCE" {
		t.Errorf("Name = %s", got)
	}
}
