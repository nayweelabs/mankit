package helpout

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// things is a root with the thing server, whose verbs list and stop print what they were given, server token renew, and config get.
func things() *cobra.Command { return thingsLaidOut(true) }

// thingsLaidOut is things, with the layout applied when layout is true.
func thingsLaidOut(layout bool) *cobra.Command {
	root := sample(false)
	echo := func(c *cobra.Command, args []string) {
		all, _ := c.Flags().GetBool("all")
		c.Printf("%s %v all=%v\n", c.CommandPath(), args, all)
	}
	server := &cobra.Command{Use: "server", Short: "The servers this app runs"}
	list := &cobra.Command{Use: "list", Short: "List the servers", Run: echo}
	list.Flags().Bool("all", false, "every one")
	stop := &cobra.Command{Use: "stop [addr]", Short: "Stop a server", Run: echo}
	token := &cobra.Command{Use: "token", Short: "The token"}
	token.AddCommand(&cobra.Command{Use: "renew", Short: "Renew the token", Run: echo})
	server.AddCommand(list, stop, token)
	config := &cobra.Command{Use: "config", Short: "The settings"}
	config.AddCommand(&cobra.Command{Use: "get <key>", Short: "Show a setting", Run: echo})
	root.AddCommand(server, config)
	if layout {
		Apply(root, info)
	}
	return root
}

func TestAThingsHelpIsTheLayoutAtEveryLevel(t *testing.T) {
	const server = `demo server: The servers this app runs

Commands:
  help    Help about server
  list    List the servers
  stop    Stop a server
  token   The token

More: https://github.com/example/demo
`
	const token = `demo server token: The token

Commands:
  help    Help about token
  renew   Renew the token

More: https://github.com/example/demo
`
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"server", "help"}, server},
		{[]string{"server", "--help"}, server},
		{[]string{"help", "server"}, server},
		{[]string{"server"}, server},
		{[]string{"server", "token", "help"}, token},
		{[]string{"help", "server", "token"}, token},
	} {
		out, errOut, code, err := execute(things(), c.args...)
		if out != c.want || errOut != "" || code != 0 || err != nil {
			t.Errorf("%v: code %d, err %v, stderr %q, stdout:\n%s\nwant:\n%s", c.args, code, err, errOut, out, c.want)
		}
	}
	// A verb's own help stays cobra's.
	out, _, _, _ := execute(things(), "server", "stop", "--help")
	if !strings.Contains(out, "Usage:\n  demo server stop [addr]") {
		t.Errorf("server stop --help:\n%s", out)
	}
}
