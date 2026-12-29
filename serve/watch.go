package serve

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/historypage"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// EventsPath is where an app's live events are served, one stream per server (ADR-E3); events serves it, server events reads it.
const EventsPath = "/api/events"

// EventsReplayed is the comment a stream sends once the kept events it replays are sent, so server events without --follow knows where the history ends; the log stream sends it too.
const EventsReplayed = "replayed"

// LogsPath is where a detached server streams its own log, while the feature streaming-logs is on (features.StreamingLogs); the page shows it in its console (Console).
const LogsPath = "/api/logs"

// ReasonBadReplay is the reason a stream is refused with when ?replay is not a whole number of 0 or more, the events' and the log's.
const ReasonBadReplay = "bad_replay"

// ReasonTooManyStreams is the reason a stream is refused with while the server keeps its most streams, the events' and the log's.
const ReasonTooManyStreams = "too_many_streams"

// followEvery is how often a followed log is looked at again for new lines and a rotation.
const followEvery = 250 * time.Millisecond

// replayIdle is how long server events without --follow waits for the next line before it takes the history as read, for a server that sends no replayed comment.
const replayIdle = 2 * time.Second

// levels are the --level words and the least severity number each keeps (OpenTelemetry's, as logs writes them).
var levels = map[string]int{"debug": 5, "info": 9, "warn": 13, "error": 17}

// watched is the server a watching command reads: the one target names, or, without one, the only server running; several are refused, naming each.
func (a App) watched(dir string, args []string) (record, error) {
	live, err := a.live(dir)
	if err != nil {
		return record{}, err
	}
	recs := make([]record, 0, len(live))
	for _, s := range live {
		recs = append(recs, s.Record)
	}
	if len(args) == 1 {
		return a.find(recs, args[0])
	}
	switch len(recs) {
	case 0:
		return record{}, problem.Fail(problem.TypeNotFound, ReasonNoneListed, fmt.Sprintf("no server is running; `%s serve --detach` starts one", a.command()))
	case 1:
		return recs[0], nil
	}
	var addrs []string
	for _, r := range recs {
		addrs = append(addrs, r.Metadata.Addr)
	}
	return record{}, problem.Fail(problem.TypeRefused, "", fmt.Sprintf("%d servers are running (%s); give the address or the name of one", len(recs), strings.Join(addrs, ", ")))
}

// untilInterrupted is the command's context ended by Ctrl+C or SIGTERM, so a watching command stops itself and never the server it watches.
func untilInterrupted(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}

// streamOutput is a watching command's -o: lines a person reads, or each record as JSON, one a line.
func streamOutput(c *cobra.Command, what string) *string {
	var out string
	c.Flags().StringVarP(&out, outputFlag, "o", "table", "output format: table, or json ("+what+")")
	return &out
}

func checkStreamOutput(out string) error {
	if out != "table" && out != "json" {
		return fmt.Errorf("unknown output %q (want table or json)", out)
	}
	return nil
}

func (a App) logsCommand() *cobra.Command {
	var (
		follow bool
		since  string
		level  string
		text   string
	)
	c := &cobra.Command{
		Use:   "logs [addr|name]",
		Short: "Print a detached server's log",
		Long: `Print the log of a detached server (serve --detach), read from its file in the
app's logs folder, the files rotated from it first, oldest first. ` + "`server list`" + `
shows where each server's log is. Each address has its own log file and the files
rotated from it: a server started again on another address writes a new log, and
reads and pages only that one, while the events history holds every server's
events of the app. A server in the foreground logs to its own terminal and has
no file.

Without addr, it reads the only server running; with several running, it names
them and reads none.

--follow keeps printing new lines as the server writes them, across its
rotations, until Ctrl+C, which stops only the reading: the server runs on.
--since keeps the records from a time on: a duration back from now, such as 10m,
or a time such as 2026-12-18T09:00:00Z. --level keeps the records of a level
and above: debug, info, warn or error. --text keeps the lines that hold a text,
any case. A line that is no record, such as what a crash said, is printed
whatever --since and --level say.

-o json prints each record as the server wrote it, one JSON object a line.

--before, --until or --limit print one page of the log the server keeps instead,
asked of the running server (GET ` + LogsHistoryPath + `) with this machine's token,
gated as its log stream is by the free feature streaming-logs: at most --limit
records (200; at most 1000), of --level and above, holding --text, from --since
on, before --until and before the place --before gives. A page holds records
only: a line that is no record never appears in one. Records are printed oldest
first; while older ones are kept, the command that reads the next page, with
the same address and flags, is printed on stderr. -o json prints the page as
the server sent it (contracts mankit/v5 log-history), its next place included.`,
		Args: cobra.MaximumNArgs(1),
	}
	out := streamOutput(c, "each record as written, one a line; a page as sent")
	page := addPageFlags(c, "records")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines until Ctrl+C")
	c.Flags().StringVar(&since, "since", "", "only records from this time on: a duration such as 10m, or an RFC 3339 time")
	c.Flags().StringVar(&level, "level", "", "only records of this level and above: debug, info, warn or error")
	c.Flags().StringVar(&text, "text", "", "only lines that hold this text, any case")
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := checkStreamOutput(*out); err != nil {
			return err
		}
		keep, err := logFilter(since, level, text, time.Now())
		if err != nil {
			return err
		}
		paged, err := page.paged(cmd, follow)
		if err != nil {
			return err
		}
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		rec, err := a.watched(dir, args)
		if err != nil {
			return err
		}
		if rec.Spec.Log == "" {
			return problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("the server on %s runs in the foreground and logs to its own terminal; only a detached server has a log file", rec.Metadata.Addr))
		}
		// A line a crash wrote went to the file as it was, so each is printed without the token or any other secret.
		token, _ := a.readToken(dir)
		ctx, stop := untilInterrupted(cmd)
		defer stop()
		w := cmd.OutOrStdout()
		if paged {
			start, err := startOf(rec.Metadata.Addr, "")
			if err != nil {
				return err
			}
			raw, p, err := readPage(ctx, start+LogsHistoryPath+page.query("since", since, "level", level, "text", text), token, "log")
			if err != nil {
				return err
			}
			printPage(cmd, rec.Metadata.Addr, *out, raw, p, func() {}, func(line []byte) {
				if text, ok := keep(line, false); ok {
					fmt.Fprintln(w, text)
				}
			})
			return nil
		}
		print := func(line []byte, _ logPos) {
			line = redact.JSON(line, true)
			// A record's texts are scrubbed in its JSON; a line that is none is scrubbed as text, by keep.
			text, ok := keep(line, *out == "json")
			if !ok {
				return
			}
			fmt.Fprintln(w, text)
		}
		return readLog(ctx, rec.Spec.Log, follow, print, nil)
	}
	return c
}

// logFilter is what server logs keeps of a line, and how it shows it: a record from since on, of level and above, as written (raw) or as a line a person reads;
// a line that is no record, such as what a crash said, whatever since and level say, scrubbed and made printable. With text, only a line that holds it, any case, as scrubbed.
func logFilter(since, level, text string, now time.Time) (func(line []byte, raw bool) (string, bool), error) {
	var from time.Time
	if since != "" {
		if d, err := time.ParseDuration(since); err == nil {
			from = now.Add(-d)
		} else if t, err := time.Parse(time.RFC3339, since); err == nil {
			from = t
		} else {
			return nil, fmt.Errorf("--since %q is neither a duration, such as 10m, nor an RFC 3339 time, such as 2026-12-18T09:00:00Z", since)
		}
	}
	least := 0
	if level != "" {
		n, ok := levels[strings.ToLower(level)]
		if !ok {
			return nil, fmt.Errorf("--level %q is not one of debug, info, warn or error", level)
		}
		least = n
	}
	text = strings.ToLower(text)
	return func(line []byte, raw bool) (string, bool) {
		var r logs.Record
		if json.Unmarshal(line, &r) != nil || r.Timestamp == "" {
			scrubbed := redact.String(string(line))
			return printable(scrubbed), text == "" || strings.Contains(strings.ToLower(scrubbed), text)
		}
		if text != "" && !strings.Contains(strings.ToLower(string(line)), text) {
			return "", false
		}
		if at, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil && at.Before(from) {
			return "", false
		}
		if r.SeverityNumber < least {
			return "", false
		}
		if raw {
			return string(line), true
		}
		return logLine(r), true
	}, nil
}

// printable is s for a terminal: each control character, line or paragraph separator and format character (a bidi override, a zero-width space) written as its Go escape, such as \x1b,
// so a text a client or another user wrote cannot move the cursor, set the title, write the clipboard or make one line look like another.
func printable(s string) string {
	unsafe := func(r rune) bool {
		return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
	}
	if !strings.ContainsFunc(s, unsafe) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unsafe(r) {
			q := strconv.QuoteRuneToASCII(r)
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// logLine is a record as a person reads it: its time, level and body, then each attribute as key=value, by key, each made printable.
func logLine(r logs.Record) string {
	at := r.Timestamp
	if t, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
		at = t.Local().Format("2006-01-02 15:04:05")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %-5s  %s", at, r.SeverityText, r.Body)
	keys := make([]string, 0, len(r.Attributes))
	for k := range r.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, ok := r.Attributes[k].(string)
		if !ok {
			raw, _ := json.Marshal(r.Attributes[k])
			v = string(raw)
		}
		fmt.Fprintf(&b, "  %s=%s", k, v)
	}
	return printable(b.String())
}

// logPos is where a line ends in the log, for a reader that comes back to it: its file's generation, the first 12 hex digits of the sha256 of the file's first record,
// which a rotation's rename keeps and a new file changes, and the byte offset just past the line in that file. Written <generation>:<offset>.
// The first record, not the first line: a line that is no record, such as a crash's or a banner, may be the same in two files, a record holds its time to the nanosecond. Lines before it have no generation, and none is sent.
type logPos struct {
	gen string
	off int64
}

func (p logPos) String() string { return p.gen + ":" + strconv.FormatInt(p.off, 10) }

// lineCounter gives the position of each line of one file, read from its start.
type lineCounter logPos

func (c *lineCounter) next(line []byte, ended bool) logPos {
	if c.gen == "" {
		var r logs.Record
		if json.Unmarshal(line, &r) == nil && r.Timestamp != "" {
			sum := sha256.Sum256(line)
			c.gen = hex.EncodeToString(sum[:6])
		}
	}
	c.off += int64(len(line))
	if ended {
		c.off++
	}
	return logPos(*c)
}

// readLog gives each line of the log at path to print, with where it ends: the files rotated from it, oldest first, then the file itself; following, each new line until ctx ends,
// reading the rest of a file the server rotated away before taking up the new one, so no line is lost. caught, when given, is called once what the log held is read, before the first new line.
// Not following, it stops once ctx ends, so a reader that has what it wants reads no further. A file gone since it was listed is skipped; when the file itself is gone, the server rotated it
// after the list, so the files are listed once more and the one rotated from it read before the new file.
func readLog(ctx context.Context, path string, follow bool, print func([]byte, logPos), caught func()) error {
	read := map[string]bool{}
	readRotated := func() error {
		for _, p := range logs.Files(path) {
			if p == path {
				break
			}
			if read[p] {
				continue
			}
			read[p] = true
			if err := readWhole(ctx, p, print); err != nil {
				return err
			}
		}
		return nil
	}
	if err := readRotated(); err != nil {
		return err
	}
	t := &tail{print: print}
	if !follow {
		t.stop = ctx
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) && !follow {
		if err := readRotated(); err != nil {
			return err
		}
		if f, err = os.Open(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if err != nil && !(follow && errors.Is(err, os.ErrNotExist)) {
		return err
	}
	t.f = f
	defer t.close()
	if err := t.read(); err != nil || !follow {
		t.flush()
		return err
	}
	if caught != nil {
		caught()
	}
	tick := time.NewTicker(followEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.flush()
			return nil
		case <-tick.C:
		}
		if err := t.read(); err != nil {
			return err
		}
		now, err := os.Stat(path)
		if err != nil {
			// Between a rotation's rename and the new file, the path is missing for a moment.
			continue
		}
		if t.f != nil {
			if was, err := t.f.Stat(); err == nil && os.SameFile(was, now) {
				continue
			}
		}
		next, err := os.Open(path)
		if err != nil {
			continue
		}
		// What the server wrote to the old file after the last read and before it rotated is read now, from the file it moved away.
		if err := t.read(); err != nil {
			next.Close()
			return err
		}
		t.flush()
		t.close()
		t.f, t.at = next, lineCounter{}
	}
}

// readWhole gives each line of the file at path to print until ctx ends; a rotated file gone since it was listed is skipped.
func readWhole(ctx context.Context, path string, print func([]byte, logPos)) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 0, 64<<10), 16<<20)
	var at lineCounter
	for ctx.Err() == nil && s.Scan() {
		print(s.Bytes(), at.next(s.Bytes(), true))
	}
	return s.Err()
}

// tail reads an open log file as it grows, giving each whole line to print and keeping a line not yet ended for the next read.
type tail struct {
	f       *os.File
	at      lineCounter // where the file's lines end, read from its start
	pending []byte
	print   func([]byte, logPos)
	stop    context.Context // when set, the read stops once it ends, and what is left is dropped
}

func (t *tail) read() error {
	if t.f == nil {
		return nil
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := t.f.Read(buf)
		t.pending = append(t.pending, buf[:n]...)
		for {
			i := bytes.IndexByte(t.pending, '\n')
			if i < 0 {
				break
			}
			if t.stop != nil && t.stop.Err() != nil {
				t.pending = nil
				return nil
			}
			t.print(t.pending[:i], t.at.next(t.pending[:i], true))
			t.pending = t.pending[i+1:]
		}
		if errors.Is(err, io.EOF) || n == 0 {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// flush gives a last line the file did not end, so nothing read is left unprinted.
func (t *tail) flush() {
	if len(t.pending) > 0 {
		t.print(t.pending, t.at.next(t.pending, false))
		t.pending = nil
	}
}

func (t *tail) close() {
	if t.f != nil {
		t.f.Close()
		t.f = nil
	}
}

// watchedEvent is what server events shows of an event (contracts event/v2); the event itself is the events package's.
type watchedEvent struct {
	Time    time.Time `json:"time"`
	Type    string    `json:"type"`
	Subject string    `json:"subject"`
	Actor   string    `json:"actor"`
	Source  string    `json:"source"`
}

func (a App) eventsCommand() *cobra.Command {
	var (
		follow  bool
		actor   string
		typ     string
		subject string
		source  string
		text    string
		since   string
	)
	c := &cobra.Command{
		Use:   "events [addr|name]",
		Short: "Print a running server's live events",
		Long: `Print the live events of a running server, read from its stream
(GET ` + EventsPath + `), signed in with this machine's token as ` + "`server link`" + ` is.
It prints the events the server still keeps, then, with --follow, every new one
as it happens, until Ctrl+C, which stops only the watching: the server runs on.

Without addr, it reads the only server running; with several running, it names
them and reads none. The stream is the free feature streaming-events: a server
where it is off, or an app that sends no events, says so, and nothing is printed.

Each event is one line: when, who (the actor: NW_ACTOR, else the git user, else
the system's user), what happened (its type) and what it is about (its
subject). An event is sent only for a change that was made, so each line is a
change done; <product>.stream.gapped says events were missed.
--actor keeps the events of one actor, --type those of one type, given whole
(designer.board.changed) or without the product (board.changed), --subject
those about one subject, --source those of one source, --text those that hold a
text in their JSON, any case, and --since those from a time on: a duration back
from now, such as 10m, or a time such as 2026-12-18T09:00:00Z.

-o json prints each event as the server sent it, a CloudEvent (contracts
event/v2), one a line.

--before, --until or --limit print one page of the events the server keeps
instead, those it wrote to disk too (GET ` + EventsHistoryPath + `), gated as the
stream is. A page holds every server's events of the app, those of an earlier
run on another address too. It holds at most --limit events (200; at most 1000)
that --actor, --type, --subject, --source, --text and --since keep, before
--until and older than the event --before names (its id). Events are printed
oldest first; while older ones are kept, the command that reads the next page,
with the same address and flags, is printed on stderr. -o json prints the page as the server sent it
(contracts mankit/v5 event-history), its next id included.`,
		Args: cobra.MaximumNArgs(1),
	}
	out := streamOutput(c, "each event as sent, one a line; a page as sent")
	page := addPageFlags(c, "events")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new events until Ctrl+C")
	c.Flags().StringVar(&actor, "actor", "", "only the events of this actor")
	c.Flags().StringVar(&typ, "type", "", "only the events of this type, such as board.changed")
	c.Flags().StringVar(&subject, "subject", "", "only the events about this subject")
	c.Flags().StringVar(&source, "source", "", "only the events of this source")
	c.Flags().StringVar(&text, "text", "", "only the events that hold this text in their JSON, any case")
	c.Flags().StringVar(&since, "since", "", "only events from this time on: a duration such as 10m, or an RFC 3339 time")
	c.RunE = func(cmd *cobra.Command, args []string) error {
		if err := checkStreamOutput(*out); err != nil {
			return err
		}
		from, err := historypage.Time("--since", since, time.Now())
		if err != nil {
			return err
		}
		paged, err := page.paged(cmd, follow)
		if err != nil {
			return err
		}
		lowText := []byte(strings.ToLower(text))
		dir, err := a.serversDir()
		if err != nil {
			return err
		}
		rec, err := a.watched(dir, args)
		if err != nil {
			return err
		}
		start, err := startOf(rec.Metadata.Addr, "")
		if err != nil {
			return err
		}
		token, err := a.readToken(dir)
		if err != nil {
			return err
		}
		ctx, stop := untilInterrupted(cmd)
		defer stop()
		w := cmd.OutOrStdout()
		// The header waits for the stream, so a server that refuses it gets its one line alone.
		opened := func() {
			if *out == "table" {
				fmt.Fprintf(w, "%-19s  %-16s  %-28s  %s\n", "TIME", "ACTOR", "WHAT", "ON")
			}
		}
		print := func(data []byte) {
			// The server sends none, but one on an older mankit may.
			data = redact.JSON(data, false)
			var e watchedEvent
			if json.Unmarshal(data, &e) != nil {
				return
			}
			if actor != "" && e.Actor != actor || typ != "" && e.Type != typ && !strings.HasSuffix(e.Type, "."+typ) ||
				subject != "" && e.Subject != subject || source != "" && e.Source != source ||
				len(lowText) > 0 && !bytes.Contains(bytes.ToLower(data), lowText) || e.Time.Before(from) {
				return
			}
			if *out == "json" {
				fmt.Fprintln(w, string(data))
				return
			}
			who := e.Actor
			if who == "" {
				who = "-"
			}
			fmt.Fprintf(w, "%-19s  %-16s  %-28s  %s\n", e.Time.Local().Format("2006-01-02 15:04:05"), printable(who), printable(e.Type), printable(e.Subject))
		}
		if paged {
			raw, p, err := readPage(ctx, start+EventsHistoryPath+page.query("actor", actor, "type", typ, "subject", subject, "source", source, "text", text, "since", since), token, "events")
			if err != nil {
				return err
			}
			printPage(cmd, rec.Metadata.Addr, *out, raw, p, opened, print)
			return nil
		}
		err = readEvents(ctx, start+EventsPath+"?replay="+strconv.Itoa(math.MaxInt32), token, follow, opened, print)
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	return c
}

// readEvents opens the stream at url with token, calls opened once the server serves it, and gives each event's data to print: the kept ones, then, following, each new one until ctx ends or the server stops.
// Without follow it stops at the replayed comment, or once the stream is idle for replayIdle, as an older server never sends the comment.
func readEvents(ctx context.Context, url, token string, follow bool, opened func(), print func([]byte)) error {
	var idle *time.Timer
	if !follow {
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		idle = time.AfterFunc(replayIdle, stop)
		defer idle.Stop()
	}
	err := streamEvents(ctx, url, token, follow, opened, print, idle)
	if idle != nil && ctx.Err() != nil {
		// Stopped for being idle: the history is read.
		return nil
	}
	return err
}

// maxStreamLine is the longest line of an event stream server events reads, so a server cannot make it hold an endless line.
const maxStreamLine = 4 << 20

// streamEvents reads the stream at url, putting idle off with each line it reads.
func streamEvents(ctx context.Context, url, token string, follow bool, opened func(), print func([]byte), idle *time.Timer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return refusedStream(resp, "live events")
	}
	opened()
	r := bufio.NewScanner(resp.Body)
	r.Buffer(make([]byte, 0, 64<<10), maxStreamLine)
	var data []string
	for {
		more := r.Scan()
		if idle != nil {
			idle.Reset(replayIdle)
		}
		if !more {
			if err := r.Err(); errors.Is(err, bufio.ErrTooLong) {
				return fmt.Errorf("the server sent a line over %d bytes, more than an event holds", maxStreamLine)
			} else if err != nil {
				return err
			}
			if follow {
				return errors.New("the server ended the stream: it stopped, or live events were switched off")
			}
			return nil
		}
		line := r.Text()
		switch {
		case line == "" && len(data) > 0:
			print([]byte(strings.Join(data, "\n")))
			data = nil
		case line == ": "+EventsReplayed && !follow:
			return nil
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
}

// refusedStream is why the server gave no stream or page of what: the Problem its answer carries, kept whole so a program decides by its type and reason.
func refusedStream(resp *http.Response, what string) error {
	var env Envelope
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	p := problem.Problem{Type: problem.TypeFailed, Detail: "the server answered " + resp.Status + " with no stream"}
	if json.Unmarshal(body, &env) == nil && len(env.Errors) > 0 {
		p = env.Errors[0]
	}
	// Closed by this machine's variable or a lock, the server's detail is the one line that names the feature and what closes it.
	// envelope/v1 carries the reason as its code, which its upgrade reads as the type.
	closedBy := func(reason string) bool { return p.Reason == reason || p.Reason == "" && p.Type == reason }
	if closedBy(features.ReasonEnvOff) || closedBy(features.ReasonLocked) {
		return problem.Fail(problem.TypeNotFound, cmp.Or(p.Reason, p.Type), p.Detail)
	}
	// The stream is not there when the app sends no events, or the feature is switched off.
	if resp.StatusCode == http.StatusNotFound {
		p.Type, p.Detail = problem.TypeNotFound, "this server sends no "+what+": "+p.Detail
	}
	return problem.Fail(p.Type, p.Reason, p.Detail)
}
