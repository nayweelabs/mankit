package actor

import (
	"context"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func named(n string) func() string { return func() string { return n } }

func TestTheVariableWinsOverGitAndTheSystem(t *testing.T) {
	got := resolve("acme", env(map[string]string{Variable: " builder-ada "}), named("Ada Example"), named("ada"))
	if got != (Actor{Name: "builder-ada", Source: FromEnv}) {
		t.Fatalf("got %+v", got)
	}
}

func TestGitNamesTheActorWithoutTheVariable(t *testing.T) {
	got := resolve("acme", env(map[string]string{Variable: "  "}), named("Ada Example"), named("ada"))
	if got != (Actor{Name: "Ada Example", Source: FromGit}) {
		t.Fatalf("got %+v", got)
	}
}

func TestTheSystemUserIsTheLastWord(t *testing.T) {
	got := resolve("acme", env(nil), named(""), named("ada"))
	if got != (Actor{Name: "ada", Source: FromOS}) {
		t.Fatalf("got %+v", got)
	}
}

func TestALongNameIsCutOnARune(t *testing.T) {
	got := resolve("acme", env(map[string]string{Variable: strings.Repeat("é", 100)}), named(""), named(""))
	if len(got.Name) > maxName || !strings.HasPrefix(strings.Repeat("é", 100), got.Name) || got.Name == "" {
		t.Fatalf("got %d bytes: %q", len(got.Name), got.Name)
	}
}

func TestWhoIsTheSameOnEveryCall(t *testing.T) {
	if a, b := Who(), Who(); a != b || a.Name == "" {
		t.Fatalf("got %+v then %+v", a, b)
	}
}

func TestAHeaderNamesTheActorOfARequest(t *testing.T) {
	if _, ok := Header("  "); ok {
		t.Fatal("a blank header names an actor")
	}
	got, ok := Header(" carol ")
	if !ok || got != (Actor{Name: "carol", Source: FromHeader}) {
		t.Fatalf("got %+v, %v", got, ok)
	}
}

func TestTheContextsActorWinsOverTheProcesss(t *testing.T) {
	carol := Actor{Name: "carol", Source: FromHeader}
	if got := Of(With(context.Background(), carol)); got != carol {
		t.Fatalf("got %+v", got)
	}
	if got := Of(context.Background()); got != Who() {
		t.Fatalf("without one, got %+v, want %+v", got, Who())
	}
}

// A header holding a control character names no actor, so none reaches a log line or an event; the request keeps the actor it has otherwise.
func TestAHeaderWithAControlCharacterNamesNone(t *testing.T) {
	for _, value := range []string{"carol\nmallory", "carol\r", "\x1b[31mcarol", "car\x00ol", "carol\u0085", "carol\tlee"} {
		if got, ok := Header(value); ok {
			t.Errorf("Header(%q) = %+v, want none", value, got)
		}
	}
}

// A name with a control or format character, from the variable or git, is passed over as the header's is, so the next source names the actor.
func TestEveryNameFollowsOneRule(t *testing.T) {
	for _, bad := range []string{"ada\x1b]52;c;aGk=\x07", "ada\nlee", "ada\u202eeve", "a\u200bda", "ada\ufeff"} {
		if Name(bad) {
			t.Errorf("Name(%q) is true", bad)
		}
		if got := resolve("acme", env(map[string]string{Variable: bad}), named(bad), named("ada")); got != (Actor{Name: "ada", Source: FromOS}) {
			t.Errorf("%q: got %+v", bad, got)
		}
		if _, ok := Header(bad); ok {
			t.Errorf("Header(%q) names an actor", bad)
		}
	}
	if !Name("Ada Lovelace-Byron") || !Name("éva") {
		t.Error("an ordinary name is refused")
	}
}

// The app's SourceVariable only lowers trust: it turns env into header, and no other value, nor another app's variable, changes the source.
func TestTheSourceVariableMarksANameAsAHeaders(t *testing.T) {
	if got := SourceVariable("acme-app.x"); got != "NW_ACME_APP_X_ACTOR_SOURCE" {
		t.Errorf("SourceVariable = %s", got)
	}
	for source, want := range map[string]string{FromHeader: FromHeader, FromGit: FromEnv, "admin": FromEnv, "": FromEnv} {
		got := resolve("acme", env(map[string]string{Variable: "dana", SourceVariable("acme"): source}), named(""), named(""))
		if got != (Actor{Name: "dana", Source: want}) {
			t.Errorf("%s=%q: got %+v, want source %s", SourceVariable("acme"), source, got, want)
		}
	}
	if got := resolve("acme", env(map[string]string{Variable: "dana", SourceVariable("other"): FromHeader}), named(""), named("")); got.Source != FromEnv {
		t.Errorf("another app's variable: got %+v", got)
	}
	if got := resolve("acme", env(map[string]string{SourceVariable("acme"): FromHeader}), named("Ada Example"), named("")); got != (Actor{Name: "Ada Example", Source: FromGit}) {
		t.Errorf("without NW_ACTOR, got %+v", got)
	}
}
