package configwrite

import (
	"path/filepath"
	"strings"
	"testing"

	"go.naywee.com/mankit/v5/internal/configdoc"
)

// acme is the path of the config.yaml of the app acme, which names mankit's own schema as its own.
var acme = filepath.Join("config", "acme", "config.yaml")

// A full write never gives a key twice: not one the file already holds twice, which still reads as its first, nor one it holds in the nested form, split at any of its dots, nor in a file of more than one document.
func TestAFullWriteNeverGivesAKeyTwice(t *testing.T) {
	for name, c := range map[string]struct{ text, key string }{
		"twice on disk":          {"queue.wait: 30s\nqueue.wait: 40s\nfeatures:\n  off: &kept\n    - history\n", "queue.wait"},
		"twice on disk, nested":  {"features:\n  off: [history]\n  off: [export]\n", "features"},
		"nested form":            {"queue:\n  wait: 40s\n", "queue.wait"},
		"nested form in spec":    {"apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  queue:\n    wait: 40s\n", "queue.wait"},
		"mixed form":             {"notify.toast:\n  place: center\n", "notify.toast.place"},
		"mixed form in spec":     {"apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  notify:\n    toast.place: center\n", "notify.toast.place"},
		"more than one document": {"queue.wait: 30s\nqueue.wait: 40s\nfeatures:\n  off: &kept\n    - history\n---\nqueue.limit: 3m\n", "queue.wait"},
	} {
		t.Run(name, func(t *testing.T) {
			out := []byte(c.text + "# edited\n")
			got, err := Full(configdoc.MankitSchema, acme, []byte(c.text), out)
			if err != nil {
				t.Fatalf("the full write failed: %v", err)
			}
			if n, was := lines(string(got), c.key), lines(c.text, c.key); n != was {
				t.Fatalf("%s is written %d times, was %d:\n%s", c.key, n, was, got)
			}
		})
	}
}

// lines is how many lines of text write key, dots and all.
func lines(text, key string) int {
	n := 0
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), key+":") {
			n++
		}
	}
	return n
}

// A patch refuses a key the file holds nested or in a mixed form, to be changed by hand: a flat key beside it would write it twice.
func TestAPatchRefusesAKeyWrittenNested(t *testing.T) {
	for name, text := range map[string]string{
		"nested":        "queue:\n  wait: 40s\n",
		"mixed":         "retention:\n  logs.days: 90\n",
		"mixed in spec": "apiVersion: naywee/acme/config/v1\nkind: Config\nmetadata:\n  id: acme\nspec:\n  retention.logs:\n    days: 90\n",
	} {
		t.Run(name, func(t *testing.T) {
			key := "retention.logs.days"
			if strings.HasPrefix(text, "queue") {
				key = "queue.wait"
			}
			for _, value := range []string{"60s", ""} {
				if _, err := Patch([]byte(text), key, value, false); err == nil || !strings.Contains(err.Error(), key+" is written nested; "+errByHand) {
					t.Fatalf("%s=%q: %v", key, value, err)
				}
			}
		})
	}
}
