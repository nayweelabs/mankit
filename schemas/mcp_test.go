package schemas_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/schemas"
	"go.naywee.com/mankit/v5/serve"
)

// The schema check tool takes the text to check, as its -f is marked TextFlag: listing the tools runs no command, so the app's mcp runs in this process.
func TestTheCheckToolTakesAText(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	door := configDoor(t)
	routes, err := schemas.DocumentRoutes(app, door, files, commands)
	if err != nil {
		t.Fatal(err)
	}
	list := features.New(nil, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }})
	open := func(*cobra.Command) (serve.Site, error) {
		return serve.Site{Name: "atlas", Routes: routes, Features: list}, nil
	}
	cmds, err := app.Commands(open, func(*cobra.Command, ask.Action) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	schema, err := schemas.DocumentCommand(app, door, files, commands)
	if err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: app.Command, SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(append(cmds, schema)...)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	root.SetIn(inR)
	root.SetOut(outW)
	root.SetArgs([]string{"mcp"})
	done := make(chan error, 1)
	go func() {
		err := root.ExecuteContext(ctx)
		// mcp ended: its pipes close, so the client never waits on a door that is gone.
		inR.Close()
		outW.Close()
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		inW.Close()
		outR.Close()
	})
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		cancel()
		t.Fatalf("%v; mcp: %v", err, <-done)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name != "schema_check" {
			continue
		}
		b, _ := json.Marshal(tool.InputSchema)
		var in struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(b, &in); err != nil {
			t.Fatal(err)
		}
		if in.Properties["text"]["type"] != "string" || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("schema check takes no text, or changes data: %s %+v", b, tool.Annotations)
		}
		return
	}
	t.Fatal("no schema_check tool")
}
