// Package actor is who runs this process, the one name every event and log record carries (G-STACK-20):
// NW_ACTOR when the shell sets it (an agent sets its name once), else the git user (user.name), else the user the system knows.
// It is read once per process, so a long-running server names the same actor on everything it sends.
package actor

import (
	"bytes"
	"context"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/runner"
)

// Variable is the org-wide variable that names the actor, the same for every product (G-STACK-20).
const Variable = "NW_ACTOR"

// Where the name was read, as contracts event/v2's actorsource says.
const (
	FromEnv = "env"
	FromGit = "git"
	FromOS  = "os"
)

// maxName is the longest name an event takes (contracts event/v2), so a long NW_ACTOR or git name is cut, not refused.
const maxName = 128

// gitWait bounds the git call, so a hanging git never holds a command up.
const gitWait = 2 * time.Second

// Actor is who runs this process and where the name was read.
type Actor struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

var who = sync.OnceValue(func() Actor { return resolve(os.LookupEnv, gitUser, OSUser) })

// Who is the actor of this process, read on the first call and kept.
func Who() Actor { return who() }

// resolve is the actor by the order G-STACK-20 gives: the variable, then git, then the system's user.
func resolve(env func(string) (string, bool), git, system func() string) Actor {
	if v, ok := env(Variable); ok && strings.TrimSpace(v) != "" {
		return Actor{Name: cut(v), Source: FromEnv}
	}
	if g := git(); g != "" {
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
