package serve_test

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.naywee.com/contracts/v2"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/historypage"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// The kept log a page at a time: GET /api/logs/history (contracts mankit/v5 log-history), gated as the log stream is.

// logPage asks GET /api/logs/history with query, with the token when signed, and gives its status and body.
func logPage(t *testing.T, addr, query string, signed bool) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+serve.LogsHistoryPath+query, nil)
	if signed {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

// historyAnswer is a history page as the test reads it.
type historyAnswer struct {
	Items        []map[string]any `json:"items"`
	Next         string           `json:"next"`
	OldestKeptAt string           `json:"oldestKeptAt"`
}

// readPage asks for a page, checks it is one by the contract and gives it.
func readPage(t *testing.T, addr, query string) historyAnswer {
	t.Helper()
	status, body := logPage(t, addr, query, true)
	if status != http.StatusOK {
		t.Fatalf("%s: status %d\n%s", query, status, body)
	}
	if err := contracts.Validate("mankit/v5/log-history.schema.json", body); err != nil {
		t.Fatalf("%s: not a contracts log history: %v\n%s", query, err, body)
	}
	var p historyAnswer
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// sampleKeys is the top-level keys of a contracts sample.
func sampleKeys(t *testing.T, name string) []string {
	t.Helper()
	raw, err := contracts.FS.ReadFile("mankit/v5/samples/" + name)
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(doc))
}

func TestTheLogHistoryPagesBackThroughEveryKeptFileByTheContract(t *testing.T) {
	at := time.Now().Add(-time.Hour).UTC()
	var older, newer []string
	for i := range 3 {
		older = append(older, logRecord(at.Add(time.Duration(i)*time.Second), "older "+strconv.Itoa(i), "INFO", 9))
		newer = append(newer, logRecord(at.Add(time.Minute+time.Duration(i)*time.Second), "newer "+strconv.Itoa(i), "WARN", 13))
	}
	addr, path := logServer(t, consoleList(false), true, append([]string{"a line that is no record"}, newer...)...)
	if err := os.WriteFile(path+".1", []byte(strings.Join(older, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	all := append(slices.Clone(older), newer...)
	var bodies []string
	query, pages := "?limit=2", 0
	for {
		p := readPage(t, addr, query)
		pages++
		if p.OldestKeptAt != at.Format(time.RFC3339Nano) {
			t.Fatalf("oldestKeptAt %q, want the first record's %s", p.OldestKeptAt, at.Format(time.RFC3339Nano))
		}
		for _, it := range p.Items {
			bodies = append(bodies, it["body"].(string))
		}
		if p.Next == "" {
			break
		}
		if !regexp.MustCompile(`^[0-9a-f]{12}:[0-9]+$`).MatchString(p.Next) || len(p.Items) != 2 {
			t.Fatalf("next %q after %d items, want a full page and a place <generation>:<offset>", p.Next, len(p.Items))
		}
		if pages > len(all) {
			t.Fatal("the pages never end")
		}
		query = "?limit=2&before=" + url.QueryEscape(p.Next)
	}
	var want []string
	for i := len(all) - 1; i >= 0; i-- {
		var r map[string]any
		_ = json.Unmarshal([]byte(all[i]), &r)
		want = append(want, r["body"].(string))
	}
	if !slices.Equal(bodies, want) {
		t.Fatalf("pages gave %q, want every record newest first %q", bodies, want)
	}
	// A page with older records left holds what the sample holds.
	_, body := logPage(t, addr, "?limit=1", true)
	got := map[string]any{}
	_ = json.Unmarshal(body, &got)
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, sampleKeys(t, "log-history.json")) {
		t.Fatalf("keys %q, want the sample's %q", keys, sampleKeys(t, "log-history.json"))
	}
}

func TestTheLogHistoryFiltersOnTheServer(t *testing.T) {
	at := time.Now().Add(-time.Hour).UTC()
	lines := []string{
		logRecord(at, "served the board", "INFO", 9),
		logRecord(at.Add(time.Minute), "a feature cannot run", "WARN", 13),
		logRecord(at.Add(2*time.Minute), "served the list", "INFO", 9),
		logRecord(at.Add(3*time.Minute), "failed to write", "ERROR", 17),
	}
	addr, _ := logServer(t, consoleList(false), true, lines...)
	bodies := func(query string) []string {
		var out []string
		for _, it := range readPage(t, addr, query).Items {
			out = append(out, it["body"].(string))
		}
		return out
	}
	for query, want := range map[string][]string{
		"?level=warn":  {"failed to write", "a feature cannot run"},
		"?text=SERVED": {"served the list", "served the board"},
		"?since=" + url.QueryEscape(at.Add(time.Minute).Format(time.RFC3339)) + "&until=" + url.QueryEscape(at.Add(3*time.Minute).Format(time.RFC3339)): {"served the list", "a feature cannot run"},
		"?text=nothing": nil,
	} {
		if got := bodies(query); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
	// A place no kept file holds, as after the log rotated past it, gives an empty page.
	if p := readPage(t, addr, "?before=000000000000:1"); len(p.Items) != 0 || p.Next != "" {
		t.Errorf("a place not kept: %+v", p)
	}
}

func TestTheLogHistoryRefusesAQueryItDoesNotTake(t *testing.T) {
	addr, _ := logServer(t, consoleList(false), true, logRecord(time.Now(), "serving", "INFO", 9))
	for _, query := range []string{"?limit=0", "?limit=" + strconv.Itoa(historypage.MaxLimit+1), "?limit=some", "?before=nowhere", "?level=loud", "?since=yesterday", "?until=tomorrow"} {
		status, body := logPage(t, addr, query, true)
		var env serve.Envelope
		if err := json.Unmarshal(body, &env); err != nil || status != http.StatusBadRequest || !strings.Contains(envJSON(env), serve.ReasonBadHistoryQuery) {
			t.Errorf("%s: status %d, %s", query, status, body)
		}
	}
}

// Like the stream: the token's, a detached server's alone, and closed with streaming-logs at every door.
func TestTheLogHistoryIsGatedAsTheLogStream(t *testing.T) {
	record := logRecord(time.Now(), "serving", "INFO", 9)
	addr, _ := logServer(t, consoleList(false), true, record)
	if status, _ := logPage(t, addr, "", false); status != http.StatusUnauthorized {
		t.Errorf("without the token: status %d, want 401", status)
	}
	foreground, _ := logServer(t, consoleList(false), false)
	if status, _ := logPage(t, foreground, "", true); status != http.StatusNotFound {
		t.Errorf("foreground: status %d, want 404", status)
	}
	name := consoleApp.FeatureOffVariable(features.StreamingLogs.ID)
	t.Setenv(name, features.OffValue)
	all := []features.Feature{serve.Console}
	list := features.New(all, features.Store{Off: func() ([]string, error) { return nil, nil }, Keep: func(string, bool) error { return nil }},
		features.EnvOff(all, consoleApp.FeatureOffVariable))
	off, _ := logServer(t, list, true, record)
	status, body := logPage(t, off, "", true)
	var env serve.Envelope
	if err := json.Unmarshal(body, &env); err != nil || status != http.StatusNotFound || len(env.Errors) != 1 || env.Errors[0].Type != problem.TypeNotFound ||
		env.Errors[0].Reason != features.ReasonEnvOff || !strings.Contains(env.Errors[0].Detail, name) {
		t.Fatalf("switched off: status %d, %s", status, body)
	}
}

// With ?since or ?until, a record whose time cannot be read is not on the page; without either it is.
func TestTheLogHistoryLeavesOutAnUnreadableTimeWhenTimed(t *testing.T) {
	addr, _ := logServer(t, consoleList(false), true, logRecord(time.Now(), "on time", "INFO", 9), `{"timestamp":"yesterday","severityText":"INFO","severityNumber":9,"body":"no time"}`)
	bodies := func(query string) []string {
		var out []string
		for _, it := range readPage(t, addr, query).Items {
			out = append(out, it["body"].(string))
		}
		return out
	}
	if got := bodies("?since=1h"); !slices.Equal(got, []string{"on time"}) {
		t.Errorf("?since: %q", got)
	}
	if got := bodies("?until=" + url.QueryEscape(time.Now().Add(time.Hour).Format(time.RFC3339))); !slices.Equal(got, []string{"on time"}) {
		t.Errorf("?until: %q", got)
	}
	// Untimed, the page is as before: the record is sent as the log has it.
	if _, body := logPage(t, addr, "", true); !strings.Contains(string(body), `"no time"`) {
		t.Errorf("untimed: %s", body)
	}
}

// The file itself gone, as between a rotation's rename and the new file, is no error: the page holds the files rotated from it.
func TestTheLogHistoryReadsOnWhenTheFileIsGone(t *testing.T) {
	addr, path := logServer(t, consoleList(false), true, logRecord(time.Now(), "rotated away", "INFO", 9))
	if err := os.WriteFile(path+".1", []byte(logRecord(time.Now().Add(-time.Minute), "rotated before", "INFO", 9)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if p := readPage(t, addr, ""); len(p.Items) != 1 || p.Items[0]["body"] != "rotated before" {
		t.Fatalf("page %+v, want the rotated file's record", p)
	}
}

// Pages read while the server writes each answer, and a walk back from the newest gives each record once, newest first.
func TestTheLogHistoryPagesWhileRecordsAreWritten(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	addr, path := logServer(t, consoleList(false), true, logRecord(at, "record 0", "INFO", 9))
	wrote := make(chan error, 1)
	go func() {
		defer close(wrote)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			wrote <- err
			return
		}
		defer f.Close()
		for i := 1; i <= 2000; i++ {
			if _, err := f.WriteString(logRecord(at.Add(time.Duration(i)*time.Millisecond), "record "+strconv.Itoa(i), "INFO", 9) + "\n"); err != nil {
				wrote <- err
				return
			}
		}
	}()
	for walking := true; walking; {
		select {
		case err := <-wrote:
			if err != nil {
				t.Fatal(err)
			}
			walking = false
		default:
		}
		seen := map[string]bool{}
		query := "?limit=500"
		for {
			p := readPage(t, addr, query)
			for _, it := range p.Items {
				body := it["body"].(string)
				if seen[body] {
					t.Fatalf("%q twice in one walk", body)
				}
				seen[body] = true
			}
			if p.Next == "" {
				break
			}
			query = "?limit=500&before=" + url.QueryEscape(p.Next)
		}
		if !seen["record 0"] {
			t.Fatal("the walk did not reach the first record")
		}
	}
}
