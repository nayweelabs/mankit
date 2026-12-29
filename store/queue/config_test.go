package queue_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/ask"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/settings"
	engine "go.naywee.com/mankit/v5/store/internal/queue"
	"go.naywee.com/mankit/v5/store/queue"
)

// configRun runs `queue` words, the thing an app mounts at its root, against the config.yaml at path.
func configRun(t *testing.T, path string, words ...string) (string, error) {
	t.Helper()
	app := serve.App{ID: "designer", Version: "5.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate"}}}
	root := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	asked := func(c *cobra.Command, a ask.Action) error {
		if f := c.Flags().Lookup("yes"); f == nil || f.Value.String() != "true" {
			t.Fatalf("%v asked without --yes", words)
		}
		return nil
	}
	root.AddCommand(queue.Command(app, func() string { return path }, asked))
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs(append([]string{"queue"}, words...))
	err := root.Execute()
	return out.String(), err
}

func TestQueueShowsBothSettingsAndTheirDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	out, err := configRun(t, path, "show", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v1/queue-settings.schema.json", []byte(out)); err != nil {
		t.Fatalf("not a QueueSettings answer: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"value": "30s"`) || !strings.Contains(out, `"value": "2m0s"`) || strings.Contains(out, `"set": true`) {
		t.Fatalf("not the defaults:\n%s", out)
	}
	table, err := configRun(t, path, "show")
	if err != nil || !strings.Contains(table, "queue.wait") || !strings.Contains(table, "queue.limit") {
		t.Fatalf("table %q, %v", table, err)
	}
}

func TestQueueSetsAWaitAndPutsTheDefaultBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("# mine\ntheme: dark\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := configRun(t, path, "set", "wait", "45s", "--yes"); err != nil {
		t.Fatal(err)
	}
	wait, limit, err := queue.Waits(path)
	// The set wrote the config in full (G-CODE-9), so limit is in the file with its default.
	if err != nil || wait != "45s" || limit != engine.DefaultLimit.String() {
		t.Fatalf("waits %q %q, %v", wait, limit, err)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "# mine") || !strings.Contains(string(raw), "theme: dark") {
		t.Fatalf("the rest of the file was not kept:\n%s", raw)
	}
	out, err := configRun(t, path, "show", "-o", "json")
	if err != nil || !strings.Contains(out, `"value": "45s"`) {
		t.Fatalf("%s, %v", out, err)
	}
	if _, err := configRun(t, path, "unset", "wait", "--yes"); err != nil {
		t.Fatal(err)
	}
	if wait, _, _ := queue.Waits(path); wait != "" {
		t.Fatalf("wait %q after unset", wait)
	}
}

// A value the queue would refuse is never written, and is refused with ADR-S21's reasons: no duration, nothing, or one under a second or not in whole seconds.
func TestQueueRefusesWhatTheQueueWouldRefuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for value, reason := range map[string]string{"1ms": "out_of_range", "1500ms": "out_of_range", "soon": "wrong_type", "": "empty"} {
		_, err := configRun(t, path, "set", "limit", value, "--yes")
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != reason || !strings.Contains(p.Detail, "queue.limit") {
			t.Fatalf("%q: got %v, want refused %s", value, err, reason)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a refused value was written")
	}
}

// A value is written as d.String() gives it, the form the contract's pattern takes.
func TestQueueWritesTheCanonicalForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if _, err := configRun(t, path, "set", "wait", "+45s", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := configRun(t, path, "set", "limit", "120s", "--yes"); err != nil {
		t.Fatal(err)
	}
	if wait, limit, err := queue.Waits(path); err != nil || wait != "45s" || limit != "2m0s" {
		t.Fatalf("waits %q %q, %v", wait, limit, err)
	}
	out, err := configRun(t, path, "show", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if err := contracts.Validate("mankit/v1/queue-settings.schema.json", []byte(out)); err != nil {
		t.Fatalf("not a QueueSettings answer: %v\n%s", err, out)
	}
}

// A value edited by hand that the queue would refuse is reported, never passed on.
func TestAHandEditedValueTheQueueRefusesIsReported(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("queue.wait: 1500ms\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, words := range [][]string{{"show", "-o", "json"}, {"show"}} {
		_, err := configRun(t, path, words...)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Type != problem.TypeFailed || p.Reason != serve.ReasonConfigUnreadable || !strings.Contains(p.Detail, "queue.wait") {
			t.Fatalf("%v: got %v", words, err)
		}
	}
	if _, _, err := queue.Waits(path); err == nil {
		t.Fatal("Waits passed on a value the queue refuses")
	}
}

// A change the user does not confirm writes nothing.
func TestQueueWritesNothingWithoutAYes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	app := serve.App{ID: "designer", Version: "5.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "elderlygate"}}}
	root := &cobra.Command{Use: "e-designer", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(queue.Command(app, func() string { return path }, func(*cobra.Command, ask.Action) error {
		return problem.Fail(problem.TypeRefused, serve.ReasonUnconfirmed, "nothing was changed")
	}))
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"queue", "set", "wait", "45s"})
	if err := root.Execute(); err == nil {
		t.Fatal("a change without its yes was made")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a change without its yes was written")
	}
}

func TestTheWaitAndLimitComeFromTheAppsSettingsRows(t *testing.T) {
	wait, limit, err := queue.Settings("45s", "5m")
	if err != nil || wait != 45*time.Second || limit != 5*time.Minute {
		t.Fatalf("got wait %s limit %s, %v; want 45s and 5m", wait, limit, err)
	}
	if wait, limit, err := queue.Settings("", ""); err != nil || wait != 0 || limit != 0 {
		t.Fatalf("empty rows gave waits %s %s, %v; want zero, the store's defaults", wait, limit, err)
	}
	for _, k := range []settings.Key{queue.WaitKey, queue.LimitKey} {
		if k.Help == "" || !strings.HasPrefix(k.Name, "queue.") {
			t.Errorf("%+v needs a queue. name and a purpose line", k)
		}
	}
	if queue.WaitKey.Default != engine.DefaultWait.String() || queue.LimitKey.Default != engine.DefaultLimit.String() {
		t.Errorf("the rows' defaults %s, %s are not the queue's", queue.WaitKey.Default, queue.LimitKey.Default)
	}
}

func TestAWaitOrLimitThatIsNoDurationOrTooShortIsRefusedNamingTheRow(t *testing.T) {
	for _, c := range []struct{ wait, limit, row string }{
		{"soon", "", "queue.wait"},
		{"", "-1m", "queue.limit"},
		{"1ms", "", "queue.wait"},
		{"", "0s", "queue.limit"},
	} {
		_, _, err := queue.Settings(c.wait, c.limit)
		var p *problem.Problem
		if !errors.As(err, &p) || p.Reason != serve.ReasonConfigUnreadable || !strings.Contains(err.Error(), c.row) {
			t.Errorf("%q %q: got %v, want %s naming %s", c.wait, c.limit, err, serve.ReasonConfigUnreadable, c.row)
		}
	}
}

// default is no duration: unset puts the default back, and set says so.
func TestQueueSetRefusesDefaultAndNamesUnset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	_, err := configRun(t, path, "set", "wait", "default", "--yes")
	var p *problem.Problem
	if !errors.As(err, &p) || p.Type != problem.TypeRefused || p.Reason != "wrong_type" || !strings.Contains(p.Detail, "queue unset wait") {
		t.Fatalf("got %v", err)
	}
	if _, err := configRun(t, path, "set", "nap", "45s", "--yes"); !errors.As(err, &p) || p.Reason != "unknown_key" {
		t.Fatalf("an unknown setting: %v", err)
	}
}

// The queue's keys refuse in every writer what Duration refuses, so a whole config checked with settings.CheckText says it at its line.
func TestTheQueueKeysRefuseWhatDurationRefuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acme", "config.yaml")
	if err := settings.CheckText(path, []byte("queue.wait: 45s\nqueue.limit: 3m\n"), []settings.Key{queue.WaitKey, queue.LimitKey}); err != nil {
		t.Fatal(err)
	}
	if err := settings.CheckText(path, []byte("queue.wait: 45s\nqueue.limit: 1ms\n"), []settings.Key{queue.WaitKey, queue.LimitKey}); err == nil || !strings.Contains(err.Error(), "line 2: queue.limit is \"1ms\"") {
		t.Fatalf("1ms: %v", err)
	}
}

// queue set over the app's config door is refused, type refused, where the door's schema refuses the file it would write, and writes nothing.
func TestQueueSetOverADoorIsCheckedByItsSchema(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	const bad = "theme: Nord Bad\n"
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	app := serve.App{ID: "example", Version: "1.0.0", Contracts: []serve.Contract{{Version: "v1", Org: "example"}}}
	root := &cobra.Command{Use: "example", SilenceUsage: true, SilenceErrors: true}
	door := settings.Door{Path: func() string { return path }, Schema: "mankit/v3/app-config.schema.json"}
	root.AddCommand(queue.CommandDoor(app, door, func(*cobra.Command, ask.Action) error { return nil }))
	root.SetOut(&bytes.Buffer{})
	root.SetArgs([]string{"queue", "set", "wait", "45s"})
	if err := root.Execute(); !problem.Is(err, problem.TypeRefused) {
		t.Fatalf("set = %v, want refused", err)
	}
	if b, _ := os.ReadFile(path); string(b) != bad {
		t.Fatalf("file:\n%s", b)
	}
}

func TestEveryValueTheQueueWritesIsInTheContractsForm(t *testing.T) {
	for _, in := range []string{"1s", "45s", "1000ms", "90s", "2m", "1.5m", "1h30m", "3600s", queue.WaitKey.Default, queue.LimitKey.Default} {
		d, err := queue.Duration(queue.WaitKey, in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if _, err := settings.Duration(queue.WaitKey, d.String()); err != nil {
			t.Errorf("%s is written as %s, which settings.Duration refuses: %v", in, d, err)
		}
	}
}

// The deprecated consts, kept for v5, are the defaults the queue reads from the mankit/v7 schema, so they cannot drift apart.
func TestTheDeprecatedDefaultsAreTheSchemas(t *testing.T) {
	if queue.DefaultWait != engine.DefaultWait || queue.DefaultLimit != engine.DefaultLimit {
		t.Fatalf("the consts are %s and %s; the schema gives %s and %s", queue.DefaultWait, queue.DefaultLimit, engine.DefaultWait, engine.DefaultLimit)
	}
}
