package queue_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/diagnose"
	"go.naywee.com/mankit/v5/helpout"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	settingscli "go.naywee.com/mankit/v5/settings/cli"
	"go.naywee.com/mankit/v5/store/queue"
)

// appConfig is the config.yaml of the app x, in a folder named by its id, so its variables are NW_X_<KEY> (G-STACK-20).
func appConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if text != "" {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

// NW_X_QUEUE_WAIT and NW_X_QUEUE_LIMIT set the wait and limit the store takes, as queue.Waits and queue.Settings give them to store.App.
func TestTheQueueVariablesSetTheWaitAndLimitTheStoreUses(t *testing.T) {
	path := appConfig(t, "")
	t.Setenv("NW_X_QUEUE_WAIT", "45s")
	t.Setenv("NW_X_QUEUE_LIMIT", "3m")
	wait, limit, err := queue.Waits(path)
	if err != nil || wait != "45s" || limit != "3m0s" {
		t.Fatalf("waits %q %q, %v", wait, limit, err)
	}
	waitFor, limitTo, err := queue.Settings(wait, limit)
	if err != nil || waitFor != 45*time.Second || limitTo != 3*time.Minute {
		t.Fatalf("settings %v %v, %v", waitFor, limitTo, err)
	}
}

// A variable beats config.yaml, for the store and for `queue show`; a key it does not set keeps the file's value.
func TestAQueueVariableBeatsTheFile(t *testing.T) {
	path := appConfig(t, "queue.wait: 20s\nqueue.limit: 4m0s\n")
	t.Setenv("NW_X_QUEUE_WAIT", "50s")
	wait, limit, err := queue.Waits(path)
	if err != nil || wait != "50s" || limit != "4m0s" {
		t.Fatalf("waits %q %q, %v", wait, limit, err)
	}
	out, err := configRun(t, path, "show", "-o", "json")
	if err != nil || !strings.Contains(out, `"value": "50s"`) || !strings.Contains(out, `"value": "4m0s"`) {
		t.Fatalf("%s, %v", out, err)
	}
}

// A variable the queue would refuse is refused as a hand-edited file value is: the app's config cannot be read, naming the key.
func TestABadQueueVariableIsRefused(t *testing.T) {
	path := appConfig(t, "")
	for _, value := range []string{"1500ms", "soon"} {
		t.Setenv("NW_X_QUEUE_LIMIT", value)
		_, _, err := queue.Waits(path)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeFailed || p.Reason != serve.ReasonConfigUnreadable || !strings.Contains(p.Detail, "queue.limit") {
			t.Fatalf("%q: got %v", value, err)
		}
	}
}

// The queue keys are Loaded, so the root help names NW_X_QUEUE_WAIT and NW_X_QUEUE_LIMIT.
func TestTheRootHelpListsTheQueueVariables(t *testing.T) {
	diagnose.Use(diagnose.App{ID: "x", Keys: settings.Keys("nw-x", queue.WaitKey, queue.LimitKey)})
	t.Cleanup(func() { diagnose.Use(diagnose.App{}) })
	root := &cobra.Command{Use: "nw-x", Run: func(*cobra.Command, []string) {}}
	root.AddCommand(&cobra.Command{Use: "open", Short: "Open x", Run: func(*cobra.Command, []string) {}})
	helpout.Apply(root, helpout.Info{What: "a sample app"})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--help"})
	if _, err := helpout.Execute(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	help := out.String()
	for _, want := range []string{"NW_X_QUEUE_WAIT", "NW_X_QUEUE_LIMIT"} {
		if !strings.Contains(help, want) {
			t.Errorf("%s is not in the help:\n%s", want, help)
		}
	}
}

// `config list` names the environment as the source of a queue key its variable sets.
func TestConfigListNamesTheEnvironmentForAQueueVariable(t *testing.T) {
	path := appConfig(t, "queue.wait: 20s\n")
	t.Setenv("NW_X_QUEUE_WAIT", "50s")
	app := serve.App{ID: "x", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v4", Org: "naywee", Envelope: "v3", Mankit: "v5"}}}
	root := &cobra.Command{Use: "nw-x", SilenceUsage: true, SilenceErrors: true}
	settingscli.AddTo(root, app, settings.Keys("nw-x", queue.WaitKey, queue.LimitKey), func() string { return path })
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"config", "list", "-o", "json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Data struct {
			Rows []struct {
				Key, Source string
				Value       *string
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got := map[string]string{}
	for _, r := range answer.Data.Rows {
		if r.Value != nil {
			got[r.Key] = *r.Value + " " + r.Source
		}
	}
	if got["queue.wait"] != "50s environment" || got["queue.limit"] != "2m0s default" {
		t.Fatalf("rows %v", got)
	}
}

// Under NW_X_QUEUE_WAIT, `queue set` still writes the file, and its answer shows the variable's value, the one in use.
func TestQueueSetUnderAVariableWritesTheFileAndShowsTheVariable(t *testing.T) {
	path := appConfig(t, "")
	t.Setenv("NW_X_QUEUE_WAIT", "50s")
	out, err := configRun(t, path, "set", "wait", "45s", "--yes", "-o", "json")
	if err != nil || !strings.Contains(out, `"value": "50s"`) {
		t.Fatalf("%s, %v", out, err)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "queue.wait: 45s") {
		t.Fatalf("the file was not written:\n%s", raw)
	}
}

// Under NW_X_QUEUE_WAIT, `queue unset` still takes the row out of the file, and its answer shows the variable's value, the one in use.
func TestQueueUnsetUnderAVariableWritesTheFileAndShowsTheVariable(t *testing.T) {
	path := appConfig(t, "queue.wait: 20s\n")
	t.Setenv("NW_X_QUEUE_WAIT", "50s")
	out, err := configRun(t, path, "unset", "wait", "--yes", "-o", "json")
	if err != nil || !strings.Contains(out, `"value": "50s"`) {
		t.Fatalf("%s, %v", out, err)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "queue.wait") {
		t.Fatalf("the row is still in the file:\n%s", raw)
	}
}
