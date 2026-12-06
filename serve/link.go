package serve

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/problem"
)

// linkItem is one way into the server: its page, or its MCP door. An MCP door a license or a switch keeps closed gives no address and no token, only why.
type linkItem struct {
	Name   string      `json:"name"`
	URL    string      `json:"url,omitempty"`
	SignIn *linkSignIn `json:"signIn,omitempty"`
	Locked string      `json:"locked,omitempty"`
	Closed string      `json:"closed,omitempty"`
	// Unknown is set when the feature list could not be read, so mcp's state is not known.
	Unknown string      `json:"unknown,omitempty"`
	title   string      // the heading of its rows in the table
	rows    [][2]string // its rows in the table: a label and its value
}

type linkSignIn struct {
	How    string `json:"how"`
	Header string `json:"header,omitempty"`
}

// linkData is the answer of server link.
type linkData struct {
	Links []linkItem `json:"links"`
}

// Released is the answer as mankit/v1's link gives it before envelope/v3: the page's link alone.
func (d linkData) Released() any {
	out := struct {
		URL string `json:"url"`
	}{}
	// The first page is the command's own server's.
	for _, l := range d.Links {
		if l.Name == "page" {
			out.URL = l.URL
			break
		}
	}
	return out
}

const unencrypted = "--base must be https, or http on this machine only (127.0.0.1, localhost, ::1): the token would travel unencrypted"

func (a App) linkCommand(open func(*cobra.Command) (Site, error)) *cobra.Command {
	c := &cobra.Command{
		Use:   "link [addr]",
		Short: "Print the links into a server: its page and its MCP door",
		Long: `Print every way into the server on addr (` + a.Addr + ` by default), each with its own sign-in:
its page, and its MCP door at /mcp for an assistant elsewhere, such as a custom
connector in Claude. ` + "`mcp --help`" + ` has the steps for the connector.

The page's link carries this machine's token once: the server swaps it for a
cookie and takes it out of the address, so the page never holds it. The MCP
door takes the token as the request header Authorization: Bearer <token>, and
the connector's sign-in is "No sign in". While a license or a switch keeps the
feature mcp closed, the MCP door says so and gives no token.

--base starts every link with another address than addr's, for a server that
people reach through a proxy, a tunnel or a host's own name, such as
https://board.example.com; the server answers to that name only when serve
was given it with --host. It must be https, or http on this machine only, as
a token never travels unencrypted. Anyone who has a link can change data.`,
		Args: cobra.MaximumNArgs(1),
	}
	out := a.printing(c)
	var base string
	c.Flags().StringVar(&base, "base", "", "the scheme and host every link starts with, such as https://board.example.com (default: http:// and addr)")
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := out.check(); err != nil {
			return err
		}
		addr := a.Addr
		if len(args) == 1 {
			addr = args[0]
		}
		start, err := startOf(addr, base)
		if err != nil {
			return err
		}
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		token, err := a.readToken(dir)
		if err != nil {
			return err
		}
		links := a.links(cmd, open, []string{start}, token)
		return out.print(cmd.OutOrStdout(), "", LinkKind, linkData{Links: links}, func(w io.Writer) { printLinks(w, links) })
	}
	return c
}

// links is the answer of server link and server token renew: the page and the MCP door of the server at each start, in the order given, so the first of each name is the command's own server.
func (a App) links(cmd *cobra.Command, open func(*cobra.Command) (Site, error), starts []string, token string) []linkItem {
	// The page's link needs nothing but the token: an app whose site cannot be opened still gives it, and the MCP door says it cannot tell.
	var list *features.List
	site, openErr := open(cmd)
	if openErr == nil {
		list = site.Features
	}
	var links []linkItem
	for _, start := range starts {
		links = append(links, pageItem(start, token))
		door, err := a.mcpLink(list, start, token)
		if openErr != nil {
			err = openErr
		}
		if err != nil {
			door = unknownItem(err)
		}
		if door != nil {
			links = append(links, *door)
		}
	}
	return links
}

// printLinks draws links as a table: each link's heading, then its rows.
func printLinks(w io.Writer, links []linkItem) {
	for _, l := range links {
		fmt.Fprintln(w, l.title)
		for _, row := range l.rows {
			fmt.Fprintf(w, "  %-17s%s\n", row[0], row[1])
		}
	}
}

// unknownItem is the MCP door when the feature list could not be read: it gives no address and no token, only that it cannot tell, and why in a line.
func unknownItem(err error) *linkItem {
	why, _, _ := strings.Cut(err.Error(), "\n")
	return &linkItem{Name: "mcp", title: "MCP", Unknown: "feature_list_unreadable", rows: [][2]string{{"Unknown:", fmt.Sprintf("the feature list could not be read (%s)", why)}}}
}

// startOf is what every link to the server at addr starts with: base when given, else http:// and addr.
// A start that would send the token unencrypted is refused, so no command prints a link that does: https, or http to this machine alone.
func startOf(addr, base string) (string, error) {
	start := "http://" + atLoopback(addr)[0]
	if base != "" {
		b, err := baseOf(base)
		if err != nil {
			return "", err
		}
		start = b
	}
	if !secureBase(start) {
		return "", linkRefused()
	}
	return start, nil
}

// openHint is what a terminal's "open" line says for the server at addr: its page link, or, for an address that would send the token unencrypted, why it shows none and the command that gives a link.
func (a App) openHint(addr, token string) string {
	if start, err := startOf(addr, ""); err == nil {
		return linkAt(start, token)
	}
	return a.noLink(addr)
}

// noLink says why the server at addr gets no link, as its address would send the token unencrypted, and which command gives one.
func (a App) noLink(addr string) string {
	return "no link is shown: the token would travel unencrypted to " + addr + "; `" + a.command() + " server link --base https://<address>` prints one"
}

// linkCommandFor is the command that prints the link of the server at addr, for a log line or a table: with addr for this machine's own, with --base for another.
func (a App) linkCommandFor(addr string) string {
	if _, err := startOf(addr, ""); err != nil {
		return "`" + a.command() + " server link --base https://<address>`"
	}
	return "`" + a.command() + " server link " + addr + "`"
}

// pageItem is the page's link at start, which carries the token once.
func pageItem(start, token string) linkItem {
	url := linkAt(start, token)
	return linkItem{Name: "page", URL: url, SignIn: &linkSignIn{How: "link"}, title: "Page", rows: [][2]string{{"URL:", url}, {"Sign in:", "the token is in the link"}}}
}

// mcpLink is the MCP door among the links of a server at start: its address and the header that signs in, or why the feature mcp is closed, which gives neither; nil when the app has no feature list, so no door.
func (a App) mcpLink(list *features.List, start, token string) (*linkItem, error) {
	if list == nil {
		return nil, nil
	}
	door := &linkItem{Name: "mcp", title: "MCP"}
	err := a.mcpOpen(list)
	var p *problem.Problem
	switch {
	case err == nil:
		header := "Authorization: Bearer " + token
		door.URL, door.SignIn = start+mcpPath, &linkSignIn{How: "header", Header: header}
		door.rows = [][2]string{{"URL:", door.URL}, {"Request header:", header}, {"Sign in:", `none (choose "No sign in" in the connector)`}}
	case errors.As(err, &p) && p.Reason == features.ReasonLocked:
		door.Locked = features.ReasonLocked
		why := "needs the enterprise feature mcp (license or trial)"
		if lock, lerr := list.LockedBy(features.MCP.ID); lerr == nil && lock != "" && lock != features.License {
			why = "locked by " + lock + ": no switch opens the feature mcp"
		}
		door.rows = [][2]string{{"Locked:", why}}
	case errors.As(err, &p) && p.Reason == features.ReasonEnvOff:
		door.Closed = "feature_off"
		door.rows = [][2]string{{"Closed:", fmt.Sprintf("switched off on this machine (%s=%s)", a.FeatureOffVariable(features.MCP.ID), features.OffValue)}}
	case errors.As(err, &p) && p.Type == problem.TypeRefused:
		door.Closed = "feature_off"
		door.rows = [][2]string{{"Closed:", fmt.Sprintf("switched off: `%s feature enable %s` switches it on", a.command(), features.MCP.ID)}}
	default:
		return nil, err
	}
	return door, nil
}

// linkRefused is the refusal of a link that would send the token unencrypted: no link and no token, type refused, as any command refuses.
func linkRefused() error { return problem.Fail(problem.TypeRefused, "", unencrypted) }
