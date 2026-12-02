package serve_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/prefs"
	settingscli "go.naywee.com/mankit/v5/settings/cli"
	"go.naywee.com/mankit/v5/store/queue"
	"go.naywee.com/mankit/v5/usercmd"
	usercli "go.naywee.com/mankit/v5/usercmd/cli"
)

// Every old form v4 kept for one release is gone in v5 (G-STACK-5): each is a usage mistake, exit 2, naming the word no command has, and runs nothing.
func TestTheRemovedOldFormsAreUnknownCommands(t *testing.T) {
	machine(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	for _, words := range [][]string{
		{"servers"}, {"servers", "stop"}, {"servers", "link"}, {"servers", "token", "renew"},
		{"get", "config"}, {"set", "config", "theme", "nord"}, {"get", "confirm"}, {"get", "locations"},
		{"commands"}, {"commands", "path"}, {"commands", "init"}, {"commands", "check"}, {"commands", "edit"},
		{"config", "queue"}, {"config", "queue", "wait", "45s"}, {"config", "queue", "wait", "default"},
	} {
		t.Run(strings.Join(words, " "), func(t *testing.T) {
			r := root(nil)
			settingscli.AddTo(r, nil, func() string { return config })
			if err := prefs.AddTo(r, prefs.Options{App: "designer", Config: func() string { return config }, Types: []ask.Type{ask.Delete},
				Asker: prefs.Asker{Config: func() string { return config }}}); err != nil {
				t.Fatal(err)
			}
			r.AddCommand(usercli.CommandAt("designer", func() string { return config }, nil, usercmd.Spec{}, func() map[string][]string { return nil }),
				queue.Command(app, func() string { return config }, func(*cobra.Command, ask.Action) error { return nil }))
			helpout.Apply(r, helpout.Info{What: "a test app"})
			var out, errOut bytes.Buffer
			r.SetOut(&out)
			r.SetErr(&errOut)
			r.SetArgs(words)
			code, err := helpout.Execute(context.Background(), r)
			if code != 2 || err != nil || !strings.Contains(errOut.String(), "unknown command") || out.Len() != 0 {
				t.Fatalf("code %d, err %v, stdout %q, stderr %q", code, err, out.String(), errOut.String())
			}
		})
	}
}
