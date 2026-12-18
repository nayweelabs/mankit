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
	got := resolve(env(map[string]string{Variable: " builder-ada "}), named("Ada Example"), named("ada"))
	if got != (Actor{Name: "builder-ada", Source: FromEnv}) {
		t.Fatalf("got %+v", got)
	}
}

func TestGitNamesTheActorWithoutTheVariable(t *testing.T) {
	got := resolve(env(map[string]string{Variable: "  "}), named("Ada Example"), named("ada"))
	if got != (Actor{Name: "Ada Example", Source: FromGit}) {
		t.Fatalf("got %+v", got)
	}
}

func TestTheSystemUserIsTheLastWord(t *testing.T) {
	got := resolve(env(nil), named(""), named("ada"))
	if got != (Actor{Name: "ada", Source: FromOS}) {
		t.Fatalf("got %+v", got)
	}
}

func TestALongNameIsCutOnARune(t *testing.T) {
	got := resolve(env(map[string]string{Variable: strings.Repeat("é", 100)}), named(""), named(""))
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
