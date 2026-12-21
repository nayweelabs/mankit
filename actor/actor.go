// Package actor is who does a thing, the one name every change, event and log record carries (G-STACK-20):
// NW_ACTOR when the shell sets it (an agent sets its name once), else the git user (user.name), else the user the system knows.
// Who is read once per process, so a long-running server names the same actor on everything it sends;
// a request a server serves for someone else carries that one's name in its context (With, Of), from the NW-Actor header.
package actor

import (
	"bytes"
	"context"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"go.naywee.com/mankit/v5/runner"
)

// Variable is the org-wide variable that names the actor, the same for every product (G-STACK-20).
const Variable = "NW_ACTOR"

// Where the name was read, as contracts event/v2's actorsource says.
const (
	FromEnv = "env"
	FromGit = "git"
	FromOS  = "os"
	// FromHeader is a name a signed-in request gave in the NW-Actor header.
	FromHeader = "header"
)

// HeaderName is the request header a client names its actor in; a server takes it only from a request that passed its token guard.
// Every client of a server holds the same token, so the name is a claim: who did what, for attribution, never who may do it.
const HeaderName = "NW-Actor"

// SourceVariable is the app's variable that, set to FromHeader, marks NW_ACTOR as a name a request gave, so a command a server runs for it (/mcp, the same app) records it as header, not env:
// NW_{APP}_ACTOR_SOURCE, the app id in capitals with '.' and '-' as '_', as settings.Variable names every app variable (G-STACK-20).
// It is honoured from anywhere, as it only ever lowers how much the name is trusted; any other value is ignored.
func SourceVariable(app string) string {
	return "NW_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(app)) + "_ACTOR_SOURCE"
}

// app is the id of the app this process runs (SetApp), "" until it is set.
var app atomic.Value

// SetApp names the app this process runs, so Who reads its SourceVariable; serve's App.Commands calls it as the app's commands are built, before any runs.
func SetApp(id string) { app.Store(id) }

// maxName is the longest name an event takes (contracts event/v2), so a long NW_ACTOR or git name is cut, not refused.
const maxName = 128

// gitWait bounds the git call, so a hanging git never holds a command up.
const gitWait = 2 * time.Second

// Actor is who runs this process and where the name was read.
type Actor struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

var who = sync.OnceValue(func() Actor {
	id, _ := app.Load().(string)
	return resolve(id, os.LookupEnv, gitUser, OSUser)
})

// Who is the actor of this process, read on the first call and kept.
func Who() Actor { return who() }

// resolve is the actor of the app id by the order G-STACK-20 gives: the variable, then git, then the system's user; a name that is no Name is passed over.
func resolve(id string, env func(string) (string, bool), git, system func() string) Actor {
	if v, ok := env(Variable); ok && Name(v) {
		if s, _ := env(SourceVariable(id)); id != "" && s == FromHeader {
			return Actor{Name: cut(v), Source: FromHeader}
		}
		return Actor{Name: cut(v), Source: FromEnv}
	}
	if g := git(); Name(g) {
		return Actor{Name: cut(g), Source: FromGit}
	}
	return Actor{Name: cut(system()), Source: FromOS}
}

// cut trims a name and keeps at most maxName bytes of it, on a rune boundary.
func cut(name string) string {
	name = strings.TrimSpace(name)
	if len(name) <= maxName {
		return name
	}
	end := maxName
	for end > 0 && !utf8Start(name[end]) {
		end--
	}
	return name[:end]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// Name says whether name may name an actor, from the header, NW_ACTOR or git alike: not blank, and no control character, which no log line or event may carry,
// nor a format character such as a bidi override or a zero-width space, which would let one name look like another.
func Name(name string) bool {
	return strings.TrimSpace(name) != "" && !strings.ContainsFunc(name, func(r rune) bool { return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) })
}

// Header is the actor a request names in its NW-Actor header, cut as a name is; false when it names none, or no Name.
func Header(value string) (Actor, bool) {
	if !Name(value) {
		return Actor{}, false
	}
	return Actor{Name: cut(value), Source: FromHeader}, true
}

type ctxKey struct{}

// With is ctx carrying who, so a change made in it is that actor's, not the process's.
func With(ctx context.Context, who Actor) context.Context {
	return context.WithValue(ctx, ctxKey{}, who)
}

// Of is the actor ctx carries, else who runs this process.
func Of(ctx context.Context) Actor {
	if ctx != nil {
		if who, ok := ctx.Value(ctxKey{}).(Actor); ok {
			return who
		}
	}
	return Who()
}

// gitUser is git's user.name as seen from the working folder, empty when git is missing or names none.
func gitUser() string {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	var out bytes.Buffer
	p, err := runner.Local{}.Start(ctx, runner.Spec{Program: "git", Args: []string{"config", "--get", "user.name"}, Stdout: &out})
	if err != nil || p.Wait() != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// OSUser is this user by the name the system knows them by, else by their number.
func OSUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "uid " + strconv.Itoa(os.Getuid())
}
