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
	"slices"
	"strconv"
	"strings"
	"sync"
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

// historyFolder is the thing, the first key step, every segment is kept under in the data folder; each write and delete takes its turn in the change queue (ADR-S14).
const historyFolder store.Key = "events"

// segmentEvents is how many events wait before a segment is written at once; segmentEvery how long at most. Vars only so a test can shorten them.
var (
	segmentEvents = 256
	segmentEvery  = time.Second
	// historyCleanEvery is how often the history is cleaned besides at the start and after each segment written.
	historyCleanEvery = time.Hour
)

// header is a segment's first line: its first and last event's ids, how many events it holds, when it was written (just after its newest event) and the server that wrote it.
type header struct {
	First  string    `json:"first"`
	Last   string    `json:"last"`
	Count  int       `json:"count"`
	Time   time.Time `json:"time"`
	Server string    `json:"server"`
}

// segment is one segment as the history weighs it, its header read once, as a segment never changes.
type segment struct {
	key store.Key
	header
	run         string
	first, last uint64
	size        int64
	broken      bool // its header cannot be read: it is weighed as the oldest, and no resume goes through it
}

// history is a broker's event history while its server records (Record).
type history struct {
	rec serve.Recording

	// Under the broker's mu: the events not yet written, oldest first; whether the next event comes after a hole; the run that began after a hole, so a resume does not cross into it.
	pending   []frame
	holed     bool
	afterHole string

	// mu is held to write a segment and read while a resume reads the disk, so a resume sees each event on disk or still pending, never neither.
	mu sync.RWMutex

	// Only the writer's goroutine: the newest id written and the newest segment written, which no clean deletes; whether a failed write was said.
	last   string
	newest store.Key
	failed bool

	seenMu sync.Mutex
	seen   map[store.Key]segment

	// every and events are segmentEvery and segmentEvents as Record began.
	every  time.Duration
	events int

	wake chan struct{}
	done chan struct{}
	gone chan struct{}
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
	h := &history{rec: rec, seen: map[store.Key]segment{}, every: segmentEvery, events: segmentEvents, wake: make(chan struct{}, 1), done: make(chan struct{}), gone: make(chan struct{})}
	b.mu.Lock()
	if b.hist != nil {
		b.mu.Unlock()
		return func() {}
	}
	// A Source looks only while a stream is open, so what changed before the first stream is not known: the run begins after a hole.
	if b.cfg.Source != nil {
		h.holed, h.afterHole = true, b.run
	}
	b.hist = h
	b.mu.Unlock()
	go b.keepHistory(h)
	var once sync.Once
	return func() {
		once.Do(func() {
			close(h.done)
			<-h.gone
			b.mu.Lock()
			b.hist = nil
			b.mu.Unlock()
		})
	}
}

// keepHistory writes the pending events and cleans the history, one at a time, until done, when it writes what is still pending.
func (b *broker) keepHistory(h *history) {
	defer close(h.gone)
	h.clean()
	every := time.NewTicker(h.every)
	defer every.Stop()
	hourly := time.NewTicker(historyCleanEvery)
	defer hourly.Stop()
	for {
		select {
		case <-h.done:
			b.flush(h)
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

// flush writes every pending event, a segment per run and at most segmentEvents a segment, and says whether one was written.
// A segment that cannot be written is said once in the log; its events stay in the ring for the streams, and the next segment starts after a hole.
func (b *broker) flush(h *history) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	wrote := false
	for {
		b.mu.Lock()
		batch := h.pending
		if len(batch) == 0 {
			b.mu.Unlock()
			return wrote
		}
		run := runOf(batch[0].id)
		n := min(len(batch), h.events)
		if i := slices.IndexFunc(batch[:n], func(f frame) bool { return runOf(f.id) != run }); i > 0 {
			n = i
		}
		batch = slices.Clone(batch[:n])
		b.mu.Unlock()

		key, body := b.segmentOf(h, run, batch)
		err := h.rec.Data.Change(context.Background(), historyFolder, "keep events", func(tx store.Tx) error {
			return tx.Put(key, body, store.Absent())
		})

		b.mu.Lock()
		h.pending = h.pending[n:]
		if err != nil && len(h.pending) > 0 {
			h.pending[0].holeBefore = true
		} else if err != nil {
			h.holed = true
		}
		b.mu.Unlock()
		if err != nil {
			if !h.failed {
				h.failed = true
				h.rec.Log.Warn("events cannot be written to the event history; streams still get them, and a resume past them gets the gapped event", "problem", problem.Fail(problem.TypeFailed, serve.ReasonRetentionFailed, err.Error()))
			}
			continue
		}
		if h.failed {
			h.failed = false
			h.rec.Log.Info("events are written to the event history again")
		}
		h.last, h.newest, wrote = batch[len(batch)-1].id, key, true
		h.remember(segmentFrom(key, body))
	}
}

// segmentOf is the key and body of the segment that holds batch, all of run: the header, then each event, with a gapped event line before one that comes after a hole.
func (b *broker) segmentOf(h *history, run string, batch []frame) (store.Key, []byte) {
	now := time.Now().UTC()
	hd := header{First: batch[0].id, Last: batch[len(batch)-1].id, Count: len(batch), Time: now, Server: h.rec.Server}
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
			if text, err := b.event(nil, b.source, id, b.cfg.Product+"."+Gapped, "stream", Gap{LastKnown: last}, b.actor); err == nil {
				body.Write(lineOf(text))
				body.WriteByte('\n')
			}
		}
		body.Write(lineOf(f.text))
		body.WriteByte('\n')
		last = f.id
	}
	return historyFolder + store.Key("/"+now.Format("2006-01-02")+"/"+run+"-"+strconv.FormatUint(batch[0].seq, 10)+".jsonl"), body.Bytes()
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

// segmentFrom is the segment at key with body, broken when its name or header cannot be read.
func segmentFrom(key store.Key, body []byte) segment {
	s := segment{key: key, size: int64(len(body))}
	first, _, _ := bytes.Cut(body, []byte("\n"))
	name := string(key[strings.LastIndex(string(key), "/")+1:])
	run, seq, ok := place(strings.TrimSuffix(name, ".jsonl"))
	if !ok || json.Unmarshal(first, &s.header) != nil || s.First != run+"-"+strconv.FormatUint(seq, 10) {
		s.broken = true
		return s
	}
	lastRun, last, ok := place(s.Last)
	if !ok || lastRun != run || last < seq {
		s.broken = true
		return s
	}
	s.run, s.first, s.last = run, seq, last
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
	keys, err := h.rec.Data.List(historyFolder)
	if err != nil {
		return nil, err
	}
	h.seenMu.Lock()
	defer h.seenMu.Unlock()
	listed := map[store.Key]bool{}
	var out []segment
	for _, k := range keys {
		if steps := strings.Split(string(k), "/"); len(steps) != 3 || !strings.HasSuffix(steps[2], ".jsonl") {
			continue
		}
		listed[k] = true
		s, ok := h.seen[k]
		if !ok {
			item, there, err := h.rec.Data.Get(k)
			if err != nil || !there {
				continue
			}
			s = segmentFrom(k, item.Body)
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
		// A broken segment has no time, so it is the oldest and goes first.
		files = append(files, retention.File{Path: string(s.key), Size: s.size, Newest: s.Time, Open: s.key == h.newest})
	}
	deleted, err := retention.Clean(files, h.rec.Limits, time.Now(), func(p string) error {
		err := h.rec.Data.Change(context.Background(), historyFolder, "clean the event history", func(tx store.Tx) error {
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

// fromHistory finds the events after last on disk, through this server's runs since last's, oldest first, up to what the disk holds of cur, the current run; called with h.mu held for reading.
// It gives errNotKept when they are not all kept: a run of another server or none, a segment cleaned or broken, or a hole at a run's start.
func (b *broker) fromHistory(h *history, last, cur string) (*recorded, error) {
	run, seq, ok := place(last)
	if !ok {
		return nil, errNotKept
	}
	segs, err := h.segments()
	if err != nil {
		return nil, err
	}
	byRun := map[string][]segment{}
	newest := map[string]time.Time{}
	for _, s := range segs {
		if s.broken || s.Server != h.rec.Server {
			continue
		}
		byRun[s.run] = append(byRun[s.run], s)
		if s.Time.After(newest[s.run]) {
			newest[s.run] = s.Time
		}
	}
	path := []string{}
	if run != cur {
		if byRun[run] == nil {
			return nil, errNotKept
		}
		var runs []string
		for r := range byRun {
			if r != cur {
				runs = append(runs, r)
			}
		}
		slices.SortFunc(runs, func(a, b string) int {
			if c := newest[a].Compare(newest[b]); c != 0 {
				return c
			}
			return strings.Compare(a, b)
		})
		path = runs[slices.Index(runs, run):]
	}
	path = append(path, cur)
	out := &recorded{run: cur, crossed: run != cur}
	next := seq + 1
	for _, r := range path {
		if r != run {
			next = 1
		}
		list := byRun[r]
		slices.SortFunc(list, func(a, b segment) int { return cmp.Compare(a.first, b.first) })
		for _, s := range list {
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
