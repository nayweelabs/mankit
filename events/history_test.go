package events_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/store"
)

// lots keeps every segment, however old or big.
var lots = retention.Limits{Age: 3650 * 24 * time.Hour, Size: 1 << 40}

// syncBuffer is a log two goroutines may write at once.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// record starts the shop's event history in dir, as the server at server, and gives what stops it, which waits until it is written.
func (s *shop) record(t *testing.T, dir, server string, lim retention.Limits, log io.Writer) (stop func()) {
	t.Helper()
	data, err := store.Served(store.App{ID: "shop", Version: "1.0.0", Log: io.Discard, Unlogged: true}, dir, func(store.Key) string { return dir })
	if err != nil {
		t.Fatal(err)
	}
	var rec serve.Recorder
	for _, p := range s.list.Parts() {
		if r, ok := p.Part.(serve.Recorder); ok {
			rec = r
		}
	}
	if rec == nil {
		t.Fatal("events is no serve.Recorder")
	}
	if log == nil {
		log = io.Discard
	}
	unrecord := rec.Record(serve.Recording{Data: data, Limits: lim, Server: server, Log: slog.New(slog.NewTextHandler(log, nil))})
	var once sync.Once
	done := func() { once.Do(func() { unrecord(); data.Close() }) }
	t.Cleanup(done)
	return done
}

// segments are the names of the history's segments in dir, events/<day>/<name>, oldest name first.
func segments(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	days, _ := os.ReadDir(filepath.Join(dir, "events"))
	for _, d := range days {
		files, _ := os.ReadDir(filepath.Join(dir, "events", d.Name()))
		for _, f := range files {
			if strings.HasSuffix(f.Name(), ".jsonl") && !strings.HasPrefix(f.Name(), ".") {
				out = append(out, filepath.Join("events", d.Name(), f.Name()))
			}
		}
	}
	slices.Sort(out)
	return out
}

// recordedIDs are the ids of every event line of every segment in dir, gapped ones too, the segments in the order written, checking each line is a CloudEvent.
func recordedIDs(t *testing.T, dir string) []string {
	t.Helper()
	type written struct {
		at  time.Time
		ids []string
	}
	var all []written
	for _, name := range segments(t, dir) {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(bytes.NewReader(body))
		sc.Buffer(nil, 1<<20)
		sc.Scan()
		var h struct {
			First, Last, Server string
			Count               int
			Time                time.Time
		}
		if err := json.Unmarshal(sc.Bytes(), &h); err != nil || h.First == "" || h.Last == "" || h.Time.IsZero() {
			t.Fatalf("%s: header %s: %v", name, sc.Bytes(), err)
		}
		w := written{at: h.Time}
		for sc.Scan() {
			var e events.Event
			if err := json.Unmarshal(sc.Bytes(), &e); err != nil || e.ID == "" || e.SpecVersion != "1.0" {
				t.Fatalf("%s: line %s: %v", name, sc.Bytes(), err)
			}
			w.ids = append(w.ids, e.ID)
		}
		all = append(all, w)
	}
	slices.SortStableFunc(all, func(a, b written) int { return a.at.Compare(b.at) })
	var ids []string
	for _, w := range all {
		ids = append(ids, w.ids...)
	}
	return ids
}

// plant writes a segment of another server, its header time at, its events padding enough to weigh size bytes.
func plant(t *testing.T, dir, run string, at time.Time, size int) string {
	t.Helper()
	name := filepath.Join("events", at.UTC().Format("2006-01-02"), run+"-1.jsonl")
	head := fmt.Sprintf(`{"first":"%s-1","last":"%s-1","count":1,"time":%q,"server":"elsewhere:1"}`+"\n", run, run, at.UTC().Format(time.RFC3339Nano))
	line := fmt.Sprintf(`{"specversion":"1.0","id":"%s-1","pad":"%s"}`+"\n", run, strings.Repeat("x", max(0, size-len(head)-60)))
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(head+line), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

// eventually waits until ok, or fails with what.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

func TestAResumeAfterARestartHasNoGap(t *testing.T) {
	dir := t.TempDir()
	before := serving(t, true)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := before.open(t, "")
	before.add(t, "item-1")
	before.add(t, "item-2")
	before.add(t, "item-3")
	sent := live.ids(t, 3)
	stop()

	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	after.add(t, "item-4")
	st := after.open(t, sent[0])
	got := st.ids(t, 3)
	if !slices.Equal(got[:2], sent[1:]) || !strings.HasSuffix(got[2], "-1") || strings.Contains(got[2], "-gap-") {
		t.Fatalf("after the restart, ids %v; want %v then the new run's first, with no gap", got, sent[1:])
	}
	after.add(t, "item-5")
	if e, _ := st.next(t); e.Subject != "item-5" {
		t.Fatalf("event %+v, want the new one", e)
	}
}

func TestAResumeOutOfTheRingIsReadFromDisk(t *testing.T) {
	t.Cleanup(events.Segments(2, 10*time.Millisecond))
	dir := t.TempDir()
	s := serving(t, true, keep(2))
	s.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := s.open(t, "")
	for i := 1; i <= 6; i++ {
		s.add(t, fmt.Sprintf("item-%d", i))
	}
	sent := live.ids(t, 6)
	eventually(t, "the events are not all written", func() bool { return len(recordedIDs(t, dir)) == 6 })
	st := s.open(t, sent[0])
	if got := st.ids(t, 5); !slices.Equal(got, sent[1:]) {
		t.Fatalf("ids %v, want %v with no gap", got, sent[1:])
	}
}

func TestAResumeFromAnotherServersHistoryGetsAGap(t *testing.T) {
	dir := t.TempDir()
	one := serving(t, true)
	stop := one.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := one.open(t, "")
	one.add(t, "item-1")
	one.add(t, "item-2")
	sent := live.ids(t, 2)
	stop()

	other := serving(t, true)
	other.record(t, dir, "127.0.0.1:7002", lots, nil)
	gap, _ := other.open(t, sent[0]).next(t)
	if gap.Type != "shop."+events.Gapped {
		t.Fatalf("event %+v, want the gapped event", gap)
	}
}

func TestAHoleInTheHistoryIsMarkedAndAResumeAcrossItGetsAGap(t *testing.T) {
	dir := t.TempDir()
	before := serving(t, true)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := before.open(t, "")
	before.add(t, "item-1")
	first := live.ids(t, 1)
	// Off, a change goes by unmade, then on again: a hole.
	if err := before.list.Set(events.Feature.ID, false); err != nil {
		t.Fatal(err)
	}
	before.add(t, "item-2")
	if err := before.list.Set(events.Feature.ID, true); err != nil {
		t.Fatal(err)
	}
	live = before.open(t, "")
	before.add(t, "item-3")
	third := live.ids(t, 1)
	stop()

	ids := recordedIDs(t, dir)
	marker := slices.IndexFunc(ids, func(id string) bool { return strings.Contains(id, "-gap-") })
	if len(ids) != 3 || ids[0] != first[0] || marker != 1 || ids[2] != third[0] || !strings.HasPrefix(ids[1], strings.Split(third[0], "-")[0]+"-0-gap-") {
		t.Fatalf("history %v, want %s, a gapped event before its run's first, %s", ids, first[0], third[0])
	}

	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	gap, _ := after.open(t, first[0]).next(t)
	if gap.Type != "shop."+events.Gapped {
		t.Fatalf("resuming across the hole gave %+v, want the gapped event", gap)
	}
}

func TestACrashMidWriteLeavesAReadableHistory(t *testing.T) {
	dir := t.TempDir()
	before := serving(t, true)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := before.open(t, "")
	before.add(t, "item-1")
	before.add(t, "item-2")
	sent := live.ids(t, 2)
	stop()
	// A crash while the store wrote a segment leaves its temp file; one cut short, written outside the store, is no segment to trust.
	day := filepath.Dir(segments(t, dir)[0])
	if err := os.WriteFile(filepath.Join(dir, day, ".x.jsonl.~disk-123"), []byte(`{"first":"x-1","la`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, day, "ffffffffffffffff-1.jsonl"), []byte(`{"first":"ffffffffffffffff-1","last":"fff`), 0o600); err != nil {
		t.Fatal(err)
	}

	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	st := after.open(t, sent[0])
	if e, _ := st.next(t); e.ID != sent[1] {
		t.Fatalf("event %+v, want %s with no gap", e, sent[1])
	}
}

func TestTwoServersWritingAndCleaningOneFolderLoseNothing(t *testing.T) {
	t.Cleanup(events.Segments(3, 5*time.Millisecond))
	dir := t.TempDir()
	old := plant(t, dir, "0000000000000001", time.Now().Add(-48*time.Hour), 100)
	lim := retention.Limits{Age: 24 * time.Hour, Size: 1 << 30}
	// The two servers' writers and cleaners run at once while the changes come to both in turn.
	var shops []*shop
	var lives []*stream
	var stops []func()
	for _, server := range []string{"127.0.0.1:7001", "127.0.0.1:7002"} {
		s := serving(t, true)
		stops = append(stops, s.record(t, dir, server, lim, nil))
		shops, lives = append(shops, s), append(lives, s.open(t, ""))
	}
	for n := range 20 {
		for _, s := range shops {
			s.add(t, fmt.Sprintf("item-%d", n))
		}
	}
	sent := make([][]string, len(shops))
	for i, live := range lives {
		sent[i] = live.ids(t, 20)
	}
	var wg sync.WaitGroup
	for _, stop := range stops {
		wg.Go(stop)
	}
	wg.Wait()
	got := recordedIDs(t, dir)
	for _, ids := range sent {
		for _, id := range ids {
			if !slices.Contains(got, id) {
				t.Fatalf("%s is not in the history %v", id, got)
			}
		}
	}
	if slices.Contains(segments(t, dir), old) {
		t.Fatalf("%s is older than the limit and still kept", old)
	}
}

func TestTheHistoryIsCleanedByAgeThenSizeOldestFirst(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	tooOld := plant(t, dir, "0000000000000001", now.Add(-72*time.Hour), 1000)
	oldest := plant(t, dir, "0000000000000002", now.Add(-3*time.Hour), 1000)
	middle := plant(t, dir, "0000000000000003", now.Add(-2*time.Hour), 1000)
	newest := plant(t, dir, "0000000000000004", now.Add(-time.Hour), 1000)
	s := serving(t, true)
	s.record(t, dir, "127.0.0.1:7001", retention.Limits{Age: 48 * time.Hour, Size: 2500}, nil)
	eventually(t, "the history is not cleaned", func() bool {
		got := segments(t, dir)
		return !slices.Contains(got, tooOld) && !slices.Contains(got, oldest)
	})
	if got := segments(t, dir); slices.Contains(got, tooOld) || slices.Contains(got, oldest) || !slices.Contains(got, middle) || !slices.Contains(got, newest) {
		t.Fatalf("kept %v, want %s and %s", got, middle, newest)
	}
}

func TestTheSegmentBeingWrittenIsNeverCleaned(t *testing.T) {
	t.Cleanup(events.Segments(1, 5*time.Millisecond))
	dir := t.TempDir()
	other := plant(t, dir, "0000000000000001", time.Now().Add(-time.Hour), 100)
	s := serving(t, true)
	s.record(t, dir, "127.0.0.1:7001", retention.Limits{Age: 24 * time.Hour, Size: 1}, nil)
	live := s.open(t, "")
	s.add(t, "item-1")
	eventually(t, "the first segment is not written, or "+other+" is over the size and still kept", func() bool {
		return !slices.Contains(segments(t, dir), other) && len(recordedIDs(t, dir)) == 1
	})
	s.add(t, "item-2")
	sent := live.ids(t, 2)
	// Each segment is over the size; only the one written last is kept.
	eventually(t, "the history is not only the segment being written", func() bool { return slices.Equal(recordedIDs(t, dir), sent[1:]) })
}

func TestASegmentThatCannotBeWrittenIsSaidOnceAndTheStreamGoesOn(t *testing.T) {
	t.Cleanup(events.Segments(1, 5*time.Millisecond))
	dir := t.TempDir()
	log := &syncBuffer{}
	s := serving(t, true)
	stop := s.record(t, dir, "127.0.0.1:7001", lots, log)
	// The history's folders take no new file: no segment can be written, as on a full disk.
	writable(t, dir, false)
	live := s.open(t, "")
	s.add(t, "item-1")
	eventually(t, "a failed write is not said", func() bool { return strings.Contains(log.String(), "cannot be written to the event history") })
	// Every later write fails as well, the last as the server stops.
	s.add(t, "item-2")
	s.add(t, "item-3")
	if got := live.ids(t, 3); len(got) != 3 {
		t.Fatalf("the stream got %v", got)
	}
	stop()
	if n := strings.Count(log.String(), "cannot be written to the event history"); n != 1 {
		t.Fatalf("said %d times, want once:\n%s", n, log)
	}
}

// replayed are the ids a stream sends before its Replayed comment, gapped ones too, read as sent.
func (st *stream) replayed(t *testing.T) []string {
	t.Helper()
	var ids []string
	for {
		line, err := st.r.ReadString('\n')
		if err != nil {
			t.Fatalf("the stream ended: %v", err)
		}
		switch line = strings.TrimSuffix(line, "\n"); {
		case line == ": "+events.Replayed:
			return ids
		case strings.HasPrefix(line, "id: "):
			ids = append(ids, strings.TrimPrefix(line, "id: "))
		}
	}
}

// marks are the history's closed marks in dir.
func marks(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, name := range segments(t, dir) {
		if strings.HasSuffix(name, "-closed.jsonl") {
			out = append(out, name)
		}
	}
	return out
}

func remove(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// A run left with no closed mark, as after a crash, or whose last events were never written, is not crossed: the next server's stream gives the gapped event, though it has no Source.
func TestACrashLostTailGetsAGap(t *testing.T) {
	t.Cleanup(events.Segments(1, 5*time.Millisecond))
	dir := t.TempDir()
	before := serving(t, true)
	stop := before.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := before.open(t, "")
	for i := 1; i <= 3; i++ {
		before.add(t, fmt.Sprintf("item-%d", i))
	}
	sent := live.ids(t, 3)
	eventually(t, "the events are not all written", func() bool { return len(recordedIDs(t, dir)) == 3 })
	stop()
	// The crash: the closed mark was never written, and neither was the last segment.
	last := slices.IndexFunc(segments(t, dir), func(name string) bool { return strings.HasSuffix(name, "/"+sent[2]+".jsonl") })
	if len(marks(t, dir)) != 1 || last < 0 {
		t.Fatalf("segments %v, want one closed mark and %s's", segments(t, dir), sent[2])
	}
	remove(t, dir, append(marks(t, dir), segments(t, dir)[last])...)

	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	after.add(t, "item-4")
	for _, from := range sent[1:] {
		if got := after.open(t, from).replayed(t); len(got) == 0 || !strings.Contains(got[0], "-gap-") {
			t.Fatalf("resuming from %s after the crash gave %v, want the gapped event first", from, got)
		}
	}
}

// A resume crosses every run of the server since its own, an empty one too, each closed where its disk ends.
func TestAResumeCrossesThroughSeveralRunsWithNoGap(t *testing.T) {
	dir := t.TempDir()
	var sent []string
	for _, n := range []int{2, 1, 0} {
		s := serving(t, true)
		stop := s.record(t, dir, "127.0.0.1:7001", lots, nil)
		live := s.open(t, "")
		for i := range n {
			s.add(t, fmt.Sprintf("item-%d", i))
		}
		sent = append(sent, live.ids(t, n)...)
		stop()
	}
	if got := len(marks(t, dir)); got != 3 {
		t.Fatalf("%d closed marks, want 3: %v", got, segments(t, dir))
	}
	now := serving(t, true)
	now.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := now.open(t, "")
	now.add(t, "item-9")
	newest := live.ids(t, 1)
	got := now.open(t, sent[0]).replayed(t)
	if want := append(slices.Clone(sent[1:]), newest...); !slices.Equal(got, want) {
		t.Fatalf("resuming from %s through four runs gave %v, want %v with no gap", sent[0], got, want)
	}
}

// A run that began and wrote nothing before a crash still stands between the runs around it.
func TestARunThatCrashedEmptyStillBreaksTheCrossing(t *testing.T) {
	dir := t.TempDir()
	first := serving(t, true)
	stop := first.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := first.open(t, "")
	first.add(t, "item-1")
	first.add(t, "item-2")
	sent := live.ids(t, 2)
	stop()
	closed := marks(t, dir)
	empty := serving(t, true)
	empty.record(t, dir, "127.0.0.1:7001", lots, nil)()
	// The crash: the empty run's closed mark was never written.
	for _, m := range marks(t, dir) {
		if !slices.Contains(closed, m) {
			remove(t, dir, m)
		}
	}
	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	after.add(t, "item-3")
	if got := after.open(t, sent[0]).replayed(t); len(got) == 0 || !strings.Contains(got[0], "-gap-") {
		t.Fatalf("resuming across the crashed run gave %v, want the gapped event first", got)
	}
}

// A run that stopped with a hole still open, its Source never started so its changes went by unrecorded, closes with the hole, and a resume across it gets the gapped event.
func TestAHoleLeftOpenAtStopGetsAGap(t *testing.T) {
	dir := t.TempDir()
	first := serving(t, true)
	stop := first.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := first.open(t, "")
	first.add(t, "item-1")
	first.add(t, "item-2")
	sent := live.ids(t, 2)
	stop()
	watching := serving(t, true, func(c *events.Config) {
		c.Source = func(ctx context.Context, _ func(events.Found)) { <-ctx.Done() }
	})
	watching.record(t, dir, "127.0.0.1:7001", lots, nil)()
	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	after.add(t, "item-3")
	if got := after.open(t, sent[0]).replayed(t); len(got) == 0 || !strings.Contains(got[0], "-gap-") {
		t.Fatalf("resuming across the run with a hole gave %v, want the gapped event first", got)
	}
}

// A resume read while segments are written gets every event once, in order, whether it finds one on disk or still pending.
func TestAResumeRacingAFlushLosesAndRepeatsNothing(t *testing.T) {
	t.Cleanup(events.Segments(1, time.Millisecond))
	dir := t.TempDir()
	s := serving(t, true, keep(2))
	s.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := s.open(t, "")
	var sent []string
	for i := 1; i <= 30; i++ {
		s.add(t, fmt.Sprintf("item-%d", i))
		sent = append(sent, live.ids(t, 1)...)
		if i < 4 {
			continue
		}
		st := s.open(t, sent[0])
		if got := st.replayed(t); !slices.Equal(got, sent[1:]) {
			t.Fatalf("resume %d gave %v, want %v", i, got, sent[1:])
		}
		st.stop()
	}
}

// A resume reads at most 2000 events from disk, counted from the headers; one further back gets the gapped event, and the page reads back through the history.
func TestAResumeFromDiskGivesAtMostTwoThousandEvents(t *testing.T) {
	dir := t.TempDir()
	const run, server, n = "00000000000000aa", "127.0.0.1:7001", 2001
	at := time.Now().UTC()
	day := filepath.Join(dir, "events", at.Format("2006-01-02"))
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	fmt.Fprintf(&body, `{"first":"%s-1","last":"%s-%d","count":%d,"time":%q,"server":%q}`+"\n", run, run, n, n, at.Format(time.RFC3339Nano), server)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&body, `{"specversion":"1.0","id":"%s-%d"}`+"\n", run, i)
	}
	closed := fmt.Sprintf(`{"first":"%s-%d","last":"%s-%d","count":0,"time":%q,"server":%q,"mark":"closed"}`+"\n", run, n, run, n, at.Format(time.RFC3339Nano), server)
	for name, text := range map[string]string{run + "-1.jsonl": body.String(), fmt.Sprintf("%s-%d-closed.jsonl", run, n): closed} {
		if err := os.WriteFile(filepath.Join(day, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := serving(t, true)
	s.record(t, dir, server, lots, nil)
	live := s.open(t, "")
	s.add(t, "item-1")
	newest := live.ids(t, 1)
	got := s.open(t, run+"-1").replayed(t)
	if len(got) != n || got[0] != run+"-2" || got[n-2] != fmt.Sprintf("%s-%d", run, n) || got[n-1] != newest[0] {
		t.Fatalf("resuming 2000 back gave %d events, %v...; want %s-2 to %s-%d, then %s", len(got), got[:min(3, len(got))], run, run, n, newest[0])
	}
	if got := s.open(t, run+"-0-gap-00000000").replayed(t); len(got) == 0 || !strings.Contains(got[0], "-gap-") || len(got) > 2 {
		t.Fatalf("resuming 2001 back gave %d events %v, want the gapped event, then what is kept", len(got), got[:min(3, len(got))])
	}
}

// A segment whose header cannot be read is weighed by when it was written, so it goes by age, not at once.
func TestABrokenSegmentIsCleanedByWhenItWasWritten(t *testing.T) {
	dir := t.TempDir()
	day := filepath.Join(dir, "events", time.Now().UTC().Format("2006-01-02"))
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(day, "ffffffffffffffff-1.jsonl")
	if err := os.WriteFile(name, []byte(`{"first":"ffffffffffffffff-1","newer":`), 0o600); err != nil {
		t.Fatal(err)
	}
	lim := retention.Limits{Age: 24 * time.Hour, Size: 1 << 30}
	s := serving(t, true)
	stop := s.record(t, dir, "127.0.0.1:7001", lim, nil)
	eventually(t, "the run's open mark is not written", func() bool { return len(segments(t, dir)) == 2 })
	stop()
	if _, err := os.Stat(name); err != nil {
		t.Fatalf("a broken segment written just now was cleaned: %v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(name, old, old); err != nil {
		t.Fatal(err)
	}
	serving(t, true).record(t, dir, "127.0.0.1:7001", lim, nil)
	eventually(t, "a broken segment older than the limit is kept", func() bool {
		_, err := os.Stat(name)
		return os.IsNotExist(err)
	})
}

// writable makes the history's folders in dir refuse new files, or take them again.
func writable(t *testing.T, dir string, ok bool) {
	t.Helper()
	mode := os.FileMode(0o500)
	if ok {
		mode = 0o700
	}
	err := filepath.WalkDir(filepath.Join(dir, "events"), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		return os.Chmod(path, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Cleanup(func() { writable(t, dir, true) })
	}
}

// A run whose open mark cannot be written as it begins says so before the server serves, tries it again, and a later resume does not cross past it silently.
func TestARunWhoseOpenMarkCannotBeWrittenIsSaidAndNotCrossedSilently(t *testing.T) {
	dir := t.TempDir()
	first := serving(t, true)
	stop := first.record(t, dir, "127.0.0.1:7001", lots, nil)
	live := first.open(t, "")
	first.add(t, "item-1")
	first.add(t, "item-2")
	sent := live.ids(t, 2)
	stop()

	writable(t, dir, false)
	log := &syncBuffer{}
	unopened := serving(t, true)
	stop = unopened.record(t, dir, "127.0.0.1:7001", lots, log)
	if !strings.Contains(log.String(), "open mark could not be written") {
		t.Fatalf("Record returned before the failed open mark was said:\n%s", log)
	}
	writable(t, dir, true)
	live = unopened.open(t, "")
	unopened.add(t, "item-3")
	missed := live.ids(t, 1)
	stop()
	opens := 0
	for _, name := range segments(t, dir) {
		if strings.HasSuffix(name, "-0-open.jsonl") {
			opens++
		}
	}
	if opens != 2 {
		t.Fatalf("%d open marks, want 2, the second tried again: %v", opens, segments(t, dir))
	}

	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	live = after.open(t, "")
	after.add(t, "item-4")
	newest := live.ids(t, 1)
	got := after.open(t, sent[1]).replayed(t)
	if want := append(missed, newest...); !slices.Equal(got, want) {
		t.Fatalf("resuming from %s past the run whose open mark failed gave %v, want %v", sent[1], got, want)
	}
}

// Events pending while a write waits its turn are capped: past the cap the oldest are dropped, a hole opens, and a resume across them gets the gapped event.
func TestPendingPastTheCapDropsTheOldestAndOpensAHole(t *testing.T) {
	t.Cleanup(events.Segments(1, 5*time.Millisecond))
	t.Cleanup(events.Pending(3))
	dir := t.TempDir()
	s := serving(t, true, keep(2))
	stop := s.record(t, dir, "127.0.0.1:7001", lots, nil)
	// Another holder takes the data folder's turn, so the history's next write waits.
	other, err := store.Served(store.App{ID: "shop", Version: "1.0.0", Log: io.Discard, Unlogged: true}, dir, func(store.Key) string { return dir })
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	held, release := make(chan struct{}), make(chan struct{})
	holding := make(chan error, 1)
	go func() {
		holding <- other.Change(context.Background(), "hold", "hold the turn", func(store.Tx) error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	live := s.open(t, "")
	for i := 1; i <= 8; i++ {
		s.add(t, fmt.Sprintf("item-%d", i))
	}
	sent := live.ids(t, 8)
	close(release)
	if err := <-holding; err != nil {
		t.Fatal(err)
	}
	stop()
	ids := recordedIDs(t, dir)
	kept := 0
	for _, id := range ids {
		if !strings.Contains(id, "-gap-") {
			kept++
		}
	}
	if kept > 4 || !slices.ContainsFunc(ids, func(id string) bool { return strings.Contains(id, "-gap-") }) {
		t.Fatalf("recorded %v, want at most the one write under way and 3 pending, after a hole", ids)
	}
	if !slices.Equal(ids[len(ids)-3:], sent[5:]) {
		t.Fatalf("recorded %v, want it to end with the newest %v", ids, sent[5:])
	}

	after := serving(t, true)
	after.record(t, dir, "127.0.0.1:7001", lots, nil)
	after.add(t, "item-9")
	if got := after.open(t, sent[0]).replayed(t); len(got) == 0 || !strings.Contains(got[0], "-gap-") {
		t.Fatalf("resuming across the dropped events gave %v, want the gapped event first", got)
	}
}
