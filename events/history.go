package events

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/serve"
	"go.naywee.com/mankit/v5/store"
)

// The event history (ADR-E10): a server's broker writes its events through the store into the app's data folder, as segments written whole once and never changed,
// events/<UTC day>/<run>-<first seq>.jsonl: a first line, the segment's header, then one CloudEvent a line, scrubbed as a stream sends it.
// No index is kept: a resume finds an id by listing the segments, as every name holds its run and first seq and every header its last id, time and server.
// A hole, where events were not made (the Source stopped, the feature off, a change skipped) or a segment could not be written, is a gapped event line before the first event after it,
// its id <run>-<seq before the hole>-gap-<mark> as a stream's gapped event; a hole at a run's start, seq 0, means changes went by unrecorded, so a resume across it gets the gapped event as today.
// Each run of a server writes two marks, segments that hold no event: <run>-0-open.jsonl as it begins, so a run that wrote nothing else still stands between the runs around it, and <run>-<last seq>-closed.jsonl
// once it stopped with everything before it written, with any hole still open. Every header names the run before it on this server (prev), and a resume crosses from one run into the next only through a closed mark
// that ends where the disk ends, so a crash or a lost tail gets the gapped event, never a silent gap.

// HistoryFolder is the thing, the first key step, every segment is kept under in the data folder, so the history is the folder <data folder>/events that `location list` names; each write and delete takes its turn in the change queue (ADR-S14).
const HistoryFolder store.Key = "events"

// segmentEvents is how many events wait before a segment is written at once; segmentEvery how long at most. Vars only so a test can shorten them.
var (
	segmentEvents = 256
	segmentEvery  = time.Second
	// historyCleanEvery is how often the history is cleaned besides at the start and after each segment written.
	historyCleanEvery = time.Hour
	// historyStopWait is how long a stop waits at most for a write under way and what is still pending; a write cut short leaves a hole.
	historyStopWait = 5 * time.Second
)

// historyReplay is the most events a resume reads from disk, as many as a log stream's replay at most (serve.MaxLogReplay), counted from the segments' headers before any is read;
// a resume past it gets the gapped event, as past a hole, and the page reads further back through the history.
const historyReplay = 2000

// historyPending is the most events pending while a write waits its turn; past it the oldest are dropped and a hole opens before the next, so a resume across them gets the gapped event. A var only so a test can shorten it.
var historyPending = 4096

// headMax is the most of a segment read to find its header, its first line.
const headMax = 4096

// The kinds of mark, a segment that holds no event.
const (
	markOpen   = "open"   // the run began
	markClosed = "closed" // the run stopped at its Last, everything before it written
)

// header is a segment's first line: its first and last event's ids, how many events it holds, when it was written (just after its newest event), the server that wrote it and the run before its own on that server;
// for a mark, its kind, both ids <run>-<seq> at the mark, and whether a hole was still open as the run stopped.
type header struct {
	First  string    `json:"first"`
	Last   string    `json:"last"`
	Count  int       `json:"count"`
	Time   time.Time `json:"time"`
	Server string    `json:"server"`
	Prev   string    `json:"prev,omitempty"`
	Mark   string    `json:"mark,omitempty"`
	Hole   bool      `json:"hole,omitempty"`
}

// segment is one segment as the history weighs it, its header read once, as a segment never changes.
type segment struct {
	key store.Key
	header
	run         string
	first, last uint64
	size        int64
	broken      bool // its header cannot be read: it is weighed by when it was written, and no resume goes through it
}

// history is a broker's event history while its server records (Record).
type history struct {
	rec serve.Recording

	// Under the broker's mu: the events not yet written, oldest first; whether the next event comes after a hole; the run that began after a hole, so a resume does not cross into it;
	// the run of the newest batch, and the run before it on this server, which its segments name as prev.
	pending   []frame
	holed     bool
	afterHole string
	run, prev string

	// mu is held to drop written events from pending, and read while a resume reads the disk, so a resume sees each event on disk or still pending, never neither; never across a write.
	mu sync.RWMutex

	// Only the writer's goroutine: the newest id written and the newest segment written, which no clean deletes; whether a failed write was said; what writes wait with, ended historyStopWait after stop.
	last   string
	newest store.Key
	failed bool
	ctx    context.Context

	// Only Record, then the writer's goroutine: whether the run's open mark is on disk, and the run and the run before it the mark names; one not written as Record began is tried again before each flush.
	opened            bool
	openRun, openPrev string

	// The run and its last seq as stop detached the history, set before done is closed.
	end    string
	endSeq uint64

	// readSaid is whether a resume that could not read the disk was said, so it is said once.
	readSaid atomic.Bool

	seenMu sync.Mutex
	seen   map[store.Key]segment

	// every and events are segmentEvery and segmentEvents as Record began.
	every  time.Duration
	events int

	wake chan struct{}
	// ready is closed once the run before this one is known, which a resume waits for.
	ready chan struct{}
	done  chan struct{}
	gone  chan struct{}
}

// Record keeps the broker's events on disk with rec until stop (serve.Recorder): a segment about once a second or every 256 events, and a clean at the start, after each segment and hourly.
// A second Record while one runs changes nothing.
func (b *broker) Record(rec serve.Recording) (stop func()) {
	if rec.Data == nil {
		return func() {}
	}
	if rec.Log == nil {
		rec.Log = slog.New(slog.NewTextHandler(b.log, nil))
	}
	h := &history{rec: rec, seen: map[store.Key]segment{}, every: segmentEvery, events: segmentEvents, wake: make(chan struct{}, 1), ready: make(chan struct{}), done: make(chan struct{}), gone: make(chan struct{})}
	b.mu.Lock()
	if b.hist != nil {
		b.mu.Unlock()
		return func() {}
	}
	// A Source looks only while a stream is open, so what changed before the first stream is not known: the run begins after a hole.
	if b.cfg.Source != nil {
		h.holed, h.afterHole = true, b.run
	}
	h.run = b.run
	b.hist = h
	b.mu.Unlock()
	// The open mark is written before the server serves, and waits its whole turn, so a run that serves stands on disk between the runs around it.
	h.ctx = context.Background()
	b.begin(h)
	go b.keepHistory(h)
	var once sync.Once
	return func() {
		once.Do(func() {
			// Detached first, so no event is pended after the last write, and the run's end is where it stands now.
			b.mu.Lock()
			b.hist = nil
			h.end, h.endSeq = b.run, b.seq
			b.mu.Unlock()
			close(h.done)
			<-h.gone
		})
	}
}

// keepHistory writes the pending events, the run's open mark first if Record could not, and cleans the history, one at a time, until done, when it writes what is still pending and the run's closed mark.
func (b *broker) keepHistory(h *history) {
	defer close(h.gone)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.ctx = ctx
	go func() {
		<-h.done
		wait := time.NewTimer(historyStopWait)
		defer wait.Stop()
		select {
		case <-wait.C:
			cancel()
		case <-h.gone:
		}
	}()
	h.clean()
	every := time.NewTicker(h.every)
	defer every.Stop()
	hourly := time.NewTicker(historyCleanEvery)
	defer hourly.Stop()
	for {
		select {
		case <-h.done:
			b.flush(h)
			b.close(h)
			return
		case <-every.C:
			if b.flush(h) {
				h.clean()
			}
		case <-h.wake:
			if b.flush(h) {
				h.clean()
			}
		case <-hourly.C:
			h.clean()
		}
	}
}

// pend keeps f for the next segment, marked as coming after a hole when one is open, and wakes the writer once enough wait; called under the broker's lock.
func (h *history) pend(f frame) {
	if h.holed {
		f.holeBefore, h.holed = true, false
	}
	h.pending = append(h.pending, f)
	if len(h.pending) > historyPending {
		h.pending = h.pending[1:]
		h.pending[0].holeBefore = true
	}
	if len(h.pending) >= h.events {
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}
}

// hole opens a hole before the next event: run begins after events went by unrecorded; called under the broker's lock.
func (h *history) hole(run string) {
	h.holed, h.afterHole = true, run
}

// begin finds the run before this one on this server and writes the run's open mark.
func (b *broker) begin(h *history) {
	segs, err := h.segments()
	prev := ""
	if err == nil {
		prev = h.before(segs, h.run)
	}
	b.mu.Lock()
	h.prev = prev
	b.mu.Unlock()
	close(h.ready)
	h.openRun, h.openPrev = h.run, prev
	// Until it is written, a run after this one may not know this one came between, so it is said loudly.
	if !h.open() {
		h.rec.Log.Warn("the run's open mark could not be written; it is tried again before each write, and until it is on disk a resume from an earlier run may miss this run's events", "run", h.openRun)
	}
}

// open writes the run's open mark and says whether it is on disk.
func (h *history) open() bool {
	h.opened = h.mark(h.openRun, 0, markOpen, h.openPrev, false)
	return h.opened
}

// before is the run that came before run on this server: the one its segments already name, as when a stopped broker records again, else the one run of this server's that no other names as before it;
// none when there is not exactly one, so no resume crosses into run.
func (h *history) before(segs []segment, run string) string {
	runs, named := map[string]bool{}, map[string]bool{}
	for _, s := range segs {
		if s.broken || s.Server != h.rec.Server {
			continue
		}
		if s.run == run {
			return s.Prev
		}
		runs[s.run], named[s.Prev] = true, true
	}
	tip := ""
	for r := range runs {
		if !named[r] {
			if tip != "" {
				return ""
			}
			tip = r
		}
	}
	return tip
}

// close writes the closed mark of the run stop detached at its last seq, with the hole still open, if any.
func (b *broker) close(h *history) {
	b.mu.Lock()
	prev := h.prev
	if h.end != h.run {
		prev = h.run
	}
	hole := h.holed
	b.mu.Unlock()
	h.mark(h.end, h.endSeq, markClosed, prev, hole)
}

// mark writes run's mark of kind at seq.
func (h *history) mark(run string, seq uint64, kind, prev string, hole bool) bool {
	now := time.Now().UTC()
	id := run + "-" + strconv.FormatUint(seq, 10)
	line, _ := json.Marshal(header{First: id, Last: id, Time: now, Server: h.rec.Server, Prev: prev, Mark: kind, Hole: hole})
	return h.put(dayKey(now, id+"-"+kind), append(line, '\n'))
}

// put writes a segment whole, once, and says whether it was written; one that cannot be written is said once in the log, and once when they are written again.
func (h *history) put(key store.Key, body []byte) bool {
	err := h.rec.Data.Change(h.ctx, HistoryFolder, "keep events", func(tx store.Tx) error {
		return tx.Put(key, body, store.Absent())
	})
	if err != nil {
		if !h.failed {
			h.failed = true
			h.rec.Log.Warn("events cannot be written to the event history; streams still get them, and a resume past them gets the gapped event", "problem", problem.Fail(problem.TypeFailed, serve.ReasonRetentionFailed, err.Error()))
		}
		return false
	}
	if h.failed {
		h.failed = false
		h.rec.Log.Info("events are written to the event history again")
	}
	h.newest = key
	h.remember(segmentFrom(key, body, int64(len(body)), time.Now()))
	return true
}

// flush writes the events pending as it begins, a segment per run and at most segmentEvents a segment, and says whether one was written.
// No lock is held while a segment is written; its events leave pending only once it is, so a resume finds each on disk or pending. A segment that cannot be written leaves its events in the ring for the streams, and the next segment starts after a hole.
func (b *broker) flush(h *history) bool {
	if !h.opened {
		h.open()
	}
	wrote := false
	b.mu.Lock()
	left := len(h.pending)
	b.mu.Unlock()
	for left > 0 {
		b.mu.Lock()
		batch := h.pending
		if len(batch) == 0 {
			b.mu.Unlock()
			break
		}
		run := runOf(batch[0].id)
		n := min(len(batch), h.events, left)
		if i := slices.IndexFunc(batch[:n], func(f frame) bool { return runOf(f.id) != run }); i > 0 {
			n = i
		}
		batch = slices.Clone(batch[:n])
		if run != h.run {
			h.prev, h.run = h.run, run
		}
		prev := h.prev
		b.mu.Unlock()
		left -= n

		key, body := b.segmentOf(h, run, prev, batch)
		ok := h.put(key, body)

		h.mu.Lock()
		b.mu.Lock()
		// Only flush and pend take from pending, both from its start: pend may have dropped some of the batch, never what came after it.
		if len(h.pending) > 0 {
			if i := slices.IndexFunc(batch, func(f frame) bool { return f.id == h.pending[0].id }); i >= 0 {
				h.pending = h.pending[n-i:]
			}
		}
		if !ok && len(h.pending) > 0 {
			h.pending[0].holeBefore = true
		} else if !ok {
			h.holed = true
		}
		b.mu.Unlock()
		h.mu.Unlock()
		if ok {
			h.last, wrote = batch[len(batch)-1].id, true
		}
	}
	return wrote
}

// dayKey is the key of the segment name, without .jsonl, in the day folder of at.
func dayKey(at time.Time, name string) store.Key {
	return HistoryFolder + store.Key("/"+at.Format("2006-01-02")+"/"+name+".jsonl")
}

// segmentOf is the key and body of the segment that holds batch, all of run, prev the run before it: the header, then each event, with a gapped event line before one that comes after a hole.
func (b *broker) segmentOf(h *history, run, prev string, batch []frame) (store.Key, []byte) {
	now := time.Now().UTC()
	hd := header{First: batch[0].id, Last: batch[len(batch)-1].id, Count: len(batch), Time: now, Server: h.rec.Server, Prev: prev}
	var body bytes.Buffer
	line, _ := json.Marshal(hd)
	body.Write(line)
	body.WriteByte('\n')
	last := h.last
	for _, f := range batch {
		if f.holeBefore {
			mark := make([]byte, 4)
			_, _ = rand.Read(mark)
			id := fmt.Sprintf("%s-%d-gap-%s", run, f.seq-1, hex.EncodeToString(mark))
			tp, ts := serve.Trace(nil)
			if _, text, err := b.event(tp, ts, b.source, id, b.cfg.Product+"."+Gapped, "stream", Gap{LastKnown: last}, b.actor); err == nil {
				body.Write(lineOf(text))
				body.WriteByte('\n')
			}
		}
		body.Write(lineOf(f.text))
		body.WriteByte('\n')
		last = f.id
	}
	return dayKey(now, batch[0].id), body.Bytes()
}

// lineOf is the CloudEvent of a stream frame, id: <id>\ndata: <event>\n\n.
func lineOf(text []byte) []byte {
	_, data, _ := bytes.Cut(text, []byte("\ndata: "))
	return bytes.TrimSuffix(data, []byte("\n\n"))
}

// frameOf is a history line as a stream frame.
func frameOf(id string, line []byte) []byte {
	return []byte("id: " + id + "\ndata: " + string(line) + "\n\n")
}

// runOf is the run of an event id, <run>-<seq>.
func runOf(id string) string {
	run, _, _ := strings.Cut(id, "-")
	return run
}

// place is the run and seq of an event id: <run>-<seq>, or <run>-<seq>-gap-<mark> for a gapped event.
func place(id string) (string, uint64, bool) {
	run, rest, ok := strings.Cut(id, "-")
	if !ok || run == "" {
		return "", 0, false
	}
	seq, _, _ := strings.Cut(rest, "-")
	n, err := strconv.ParseUint(seq, 10, 64)
	return run, n, err == nil
}

// segmentFrom is the segment at key, of size, written at written, from head, its start: broken, and weighed by when it was written, when its name or header cannot be read.
func segmentFrom(key store.Key, head []byte, size int64, written time.Time) segment {
	s := segment{key: key, size: size}
	first, _, whole := bytes.Cut(head, []byte("\n"))
	name := strings.TrimSuffix(string(key[strings.LastIndex(string(key), "/")+1:]), ".jsonl")
	run, seq, ok := place(name)
	if !whole || !ok || json.Unmarshal(first, &s.header) != nil || s.First != run+"-"+strconv.FormatUint(seq, 10) {
		return broken(s, written)
	}
	last := seq
	switch s.Mark {
	case "":
		lastRun, n, ok := place(s.Last)
		if !ok || lastRun != run || n < seq || name != s.First {
			return broken(s, written)
		}
		last = n
	case markOpen, markClosed:
		if s.Last != s.First || s.Count != 0 || name != s.First+"-"+s.Mark {
			return broken(s, written)
		}
	default:
		return broken(s, written)
	}
	s.run, s.first, s.last = run, seq, last
	return s
}

// broken is s whose header cannot be read, weighed by when it was written, so a segment a newer server wrote, or one cut short, is not deleted at once.
func broken(s segment, written time.Time) segment {
	s.header, s.broken = header{Time: written}, true
	return s
}

// remember keeps a segment's header read, so it is read once.
func (h *history) remember(s segment) {
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	h.seen[s.key] = s
}

// segments is every segment of the app's history, every server's: its name events/<day>/<name>.jsonl, each read once; one gone since it was listed is left out.
func (h *history) segments() ([]segment, error) {
	keys, err := h.rec.Data.List(HistoryFolder)
	if err != nil {
		return nil, err
	}
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	listed := map[store.Key]bool{}
	var out []segment
	for _, k := range keys {
		if !segmentKey(k) {
			continue
		}
		listed[k] = true
		s, ok := h.seen[k]
		if !ok {
			head, there, err := h.rec.Data.Head(k, headMax)
			if err != nil || !there {
				continue
			}
			s = segmentFrom(k, head.Body, head.Size, head.Written)
			h.seen[k] = s
		}
		out = append(out, s)
	}
	for k := range h.seen {
		if !listed[k] {
			delete(h.seen, k)
		}
	}
	return out, nil
}

// segmentKey says whether k, a key of the data folder, is a segment of the history, events/<day>/<name>.jsonl, never a hidden name such as a temporary file the store writes beside one: the files clean governs and HistoryUsed counts.
func segmentKey(k store.Key) bool {
	steps := strings.Split(string(k), "/")
	return len(steps) == 3 && steps[0] == string(HistoryFolder) && strings.HasSuffix(steps[2], ".jsonl") && !strings.HasPrefix(steps[2], ".")
}

// HistoryUsed is how many bytes the segments of the history in the data folder data use, the files clean governs (segmentKey); false when the history folder cannot be read whole, as one not made yet.
func HistoryUsed(data string) (int64, bool) { return historyUsed(os.DirFS(data)) }

// historyUsed is HistoryUsed of the data folder data; a segment or a day folder removed while it is counted, as a clean removes one, counts nothing.
func historyUsed(data fs.FS) (int64, bool) {
	var n int64
	root := string(HistoryFolder)
	err := fs.WalkDir(data, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.Type().IsRegular() || !segmentKey(store.Key(p)) {
			return nil
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		n += info.Size()
		return nil
	})
	return n, err == nil
}

// clean deletes the segments the limits no longer keep (retention.Clean): by age, by the time in its header, then by size, all the app's servers' together, oldest first, never the newest this server wrote.
// Each delete is a store change of its own; one already gone counts as deleted, so two servers cleaning at once do no harm. What cannot be deleted is said, and the next clean tries again.
func (h *history) clean() {
	segs, err := h.segments()
	if err != nil {
		h.rec.Log.Warn("the event history cannot be listed; the next clean tries again", "problem", problem.Fail(problem.TypeFailed, serve.ReasonRetentionFailed, err.Error()))
		return
	}
	files := make([]retention.File, 0, len(segs))
	for _, s := range segs {
		files = append(files, retention.File{Path: string(s.key), Size: s.size, Newest: s.Time, Open: s.key == h.newest})
	}
	deleted, err := retention.Clean(files, h.rec.Limits, time.Now(), func(p string) error {
		err := h.rec.Data.Change(h.ctx, HistoryFolder, "clean the event history", func(tx store.Tx) error {
			return tx.Remove(store.Key(p), store.Anything())
		})
		if err != nil {
			if _, there, gerr := h.rec.Data.Get(store.Key(p)); gerr == nil && !there {
				return fs.ErrNotExist
			}
		}
		return err
	})
	if len(deleted) > 0 {
		h.seenMu.Lock()
		for _, p := range deleted {
			delete(h.seen, store.Key(p))
		}
		h.seenMu.Unlock()
		h.rec.Log.Info("old event history deleted", "segments", len(deleted))
	}
	if err != nil {
		h.rec.Log.Warn("old event history cannot all be deleted; the next clean tries again", "problem", problem.Fail(problem.TypeFailed, serve.ReasonRetentionFailed, err.Error()))
	}
}

// recorded is what a resume found on disk: the events after the stream's id up to what the disk holds of run, the run as the disk was read, and next, the seq of run the stream needs next.
// crossed says the stream's id is of an older run, so the stream goes into run from its start.
type recorded struct {
	texts   [][]byte
	run     string
	next    uint64
	crossed bool
}

// errNotKept is a resume the history cannot give with no gap.
var errNotKept = errors.New("not kept with no gap")

// fromHistory finds the events after last on disk, through this server's runs since last's, oldest first, up to what the disk holds of cur, the current run, prev the run before it; called with h.mu held for reading.
// It gives errNotKept when they are not all kept: a run of another server or none, a segment cleaned or broken, a hole at a run's start, a run left with no closed mark where the disk ends, as after a crash,
// or more than historyReplay of them, counted from the headers before any segment is read.
func (b *broker) fromHistory(h *history, last, cur, prev string) (*recorded, error) {
	run, seq, ok := place(last)
	if !ok {
		return nil, errNotKept
	}
	segs, err := h.segments()
	if err != nil {
		return nil, err
	}
	byRun := map[string][]segment{}
	before := map[string]string{cur: prev}
	closed := map[string]segment{}
	for _, s := range segs {
		if s.broken || s.Server != h.rec.Server {
			continue
		}
		if s.run != cur {
			before[s.run] = s.Prev
		}
		switch s.Mark {
		case "":
			byRun[s.run] = append(byRun[s.run], s)
		case markClosed:
			// A broker stopped and recording again closes one run twice: the later mark is its end.
			if c, ok := closed[s.run]; !ok || s.last > c.last {
				closed[s.run] = s
			}
		}
	}
	// The runs from last's to cur, each the run before the next on this server.
	path := []string{cur}
	for r := cur; r != run; {
		p, ok := before[r]
		if !ok || p == "" || len(path) > len(before) {
			return nil, errNotKept
		}
		path = append(path, p)
		r = p
	}
	slices.Reverse(path)
	from := func(r string) uint64 {
		if r == run {
			return seq + 1
		}
		return 1
	}
	total := uint64(0)
	for _, r := range path {
		slices.SortFunc(byRun[r], func(a, b segment) int { return cmp.Compare(a.first, b.first) })
		for _, s := range byRun[r] {
			if s.last >= from(r) {
				total += s.last - max(s.first, from(r)) + 1
			}
		}
	}
	if total > historyReplay {
		return nil, errNotKept
	}
	out := &recorded{run: cur, crossed: run != cur}
	next := seq + 1
	for i, r := range path {
		next = from(r)
		for _, s := range byRun[r] {
			if s.last < next {
				continue
			}
			if s.first > next {
				return nil, errNotKept
			}
			item, there, err := h.rec.Data.Get(s.key)
			if err != nil || !there {
				return nil, errNotKept
			}
			lines := bytes.Split(bytes.TrimSuffix(item.Body, []byte("\n")), []byte("\n"))[1:]
			for _, line := range lines {
				var e struct {
					ID string `json:"id"`
				}
				if json.Unmarshal(line, &e) != nil {
					return nil, errNotKept
				}
				_, n, ok := place(e.ID)
				if !ok {
					return nil, errNotKept
				}
				if strings.Contains(e.ID, "-gap-") {
					// A hole at the start of a run the stream goes into: changes went by unrecorded.
					if n == 0 && r != run {
						return nil, errNotKept
					}
					continue
				}
				if n < next {
					continue
				}
				if n != next {
					return nil, errNotKept
				}
				out.texts = append(out.texts, frameOf(e.ID, line))
				next++
			}
		}
		// Into the next run only from a run that stopped where its disk ends, with no hole open.
		if i < len(path)-1 {
			if c, ok := closed[r]; !ok || c.Hole || c.last != next-1 {
				return nil, errNotKept
			}
		}
	}
	out.next = next
	return out, nil
}

// splice ends a resume from disk with what the broker holds of the current run, pending and kept, up to its newest event, and says whether nothing is missing; called under the broker's lock.
func (b *broker) splice(o *recorded) ([][]byte, bool) {
	if b.hist == nil || b.run != o.run || o.next > b.seq+1 || o.crossed && b.hist.afterHole == b.run {
		return nil, false
	}
	held := map[uint64][]byte{}
	for _, f := range b.hist.pending {
		if runOf(f.id) == b.run {
			held[f.seq] = f.text
		}
	}
	for _, f := range b.kept {
		held[f.seq] = f.text
	}
	texts := o.texts
	for n := o.next; n <= b.seq; n++ {
		text, ok := held[n]
		if !ok {
			return nil, false
		}
		texts = append(texts, text)
	}
	return texts, true
}
