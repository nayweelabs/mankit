package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"

	"go.naywee.com/mankit/v5/actor"
	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// Console is the feature of the page's console for an app's list: the Events and Logs tabs in the page, a pro feature, so a pro or enterprise license or the trial opens it.
// It gates the page alone, which reads it from the feature list: GET LogsPath and GET EventsPath are gated by their own free features, streaming-logs (features.StreamingLogs) and streaming-events (events.Feature).
// An app adds it to its features once its contract answers mankit/v5 (CheckFeatures).
var Console = features.Feature{ID: "console", Title: "Console in the page", Covers: "the page's console: its live events and the server's log", Tier: features.Pro}

// LogReplay is how many of the newest records a log stream sends first when ?replay is not given, so a page opens on what just happened without reading a whole rotated log;
// MaxLogReplay is the most ?replay asks for, a larger count taken as it, as events' replay is at most what it keeps.
const (
	LogReplay    = 500
	MaxLogReplay = 2000
)

// LogStreams is how many log streams a server keeps open at once, as many as events' (events.Config.Streams' default); one more is refused with ReasonTooManyStreams.
const LogStreams = 64

// LogGapBody is the body of the record a log stream sends first when the reader missed records after Last-Event-ID: no kept file holds that place, as the log rotated past it, or more than MaxLogReplay came after it.
// Like events' <product>.stream.gapped, it is the stream's own, a WARN record of the server (contracts mankit/v5 log-record) with lastKnown, the place the reader had, and no id.
const LogGapBody = "log.stream.gapped: records after the last one this reader had were missed"

var logPlace = regexp.MustCompile(`^[0-9a-f]{12}:[0-9]+$`)

// ReasonBadLogFilter is the reason a log stream is refused with when ?since or ?level is not one server logs takes.
const ReasonBadLogFilter = "bad_log_filter"

// logHeartbeat is how often an idle log stream gets a comment, and the feature streaming-logs is asked again.
var logHeartbeat = 15 * time.Second

// logStream is GET LogsPath, served while the feature streaming-logs is on (features.StreamingLogs), free on every tier: the log at path read as server logs reads it, each record scrubbed of secrets, as Server-Sent Events (contracts mankit/v5 log-record).
// It sends the newest ?replay records (LogReplay without it) from ?since on, of ?level and above, each with its place in the log as its id (logPos, <generation>:<offset>), then the replayed comment, then each new record, across rotations;
// with Last-Event-ID, every record after that place, exactly though the log rotated since, at most MaxLogReplay of them: past that, the gap record (LogGapBody), then the newest MaxLogReplay; when no kept file holds it, the gap record, then the newest ?replay.
// ?replay is at most MaxLogReplay, and at most LogStreams streams are open at once. A line that is no record, such as what a crash wrote, is never sent: only a record went through the redacting log.
// It ends when the client leaves, the server stops or the feature is switched off; list nil is an app without a list, whose stream nothing switches off.
func (a App) logStream(list *features.List, path string) http.HandlerFunc {
	var open atomic.Int32
	return func(w http.ResponseWriter, r *http.Request) {
		if path == "" {
			WriteError(w, r, http.StatusNotFound, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s logs to its own terminal: only a detached server (serve --detach) has a log the page can read", a.command())))
			return
		}
		q := r.URL.Query()
		keep, err := logFilter(q.Get("since"), q.Get("level"), "", time.Now())
		if err != nil {
			WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, ReasonBadLogFilter, err.Error()))
			return
		}
		replay := LogReplay
		if v := q.Get("replay"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, ReasonBadReplay, fmt.Sprintf("?replay=%q is not a whole number of 0 or more", v)))
				return
			}
			replay = min(n, MaxLogReplay)
		}
		if open.Add(1) > LogStreams {
			open.Add(-1)
			WriteError(w, r, http.StatusServiceUnavailable, problem.Fail(problem.TypeRefused, ReasonTooManyStreams, fmt.Sprintf("%d log streams are open, the most this server keeps; try again later", LogStreams)))
			return
		}
		defer open.Add(-1)
		last := r.Header.Get("Last-Event-ID")
		frameOf := func(line []byte, at logPos) []byte {
			line = redact.JSON(line, true)
			var rec logs.Record
			if json.Unmarshal(configdoc.Fill(logRecordSchema, line), &rec) != nil || rec.Timestamp == "" {
				return nil
			}
			if _, ok := keep(line, true); !ok {
				return nil
			}
			return []byte("id: " + at.String() + "\ndata: " + string(line) + "\n\n")
		}

		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		// A frame of no text marks a place: caught, where what the log held ends and new records begin; else Last-Event-ID's line, before which nothing is sent.
		type logFrame struct {
			text   []byte
			caught bool
		}
		frames := make(chan logFrame, 256)
		done := make(chan error, 1)
		go func() {
			send := func(f logFrame) {
				select {
				case frames <- f:
				case <-ctx.Done():
				}
			}
			done <- readLog(ctx, path, true, func(line []byte, at logPos) {
				if last != "" && at.String() == last {
					send(logFrame{})
					return
				}
				if f := frameOf(line, at); f != nil {
					send(logFrame{text: f})
				}
			}, func() { send(logFrame{caught: true}) })
		}()

		rc := http.NewResponseController(w)
		var history [][]byte
		caught, found, missed := false, false, false
		beat := time.NewTicker(logHeartbeat)
		defer beat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-Stopping(r):
				return
			case err := <-done:
				// Before the history is sent no header is, so a log that cannot be read is answered as an error.
				if err != nil && !caught {
					WriteError(w, r, http.StatusInternalServerError, fmt.Errorf("the log cannot be read: %w", err))
				}
				return
			case f := <-frames:
				if caught {
					if f.text == nil {
						continue
					}
					if _, err := w.Write(f.text); err != nil || rc.Flush() != nil {
						return
					}
					continue
				}
				if !f.caught && f.text == nil {
					// Last-Event-ID's line: the client has everything up to here, and gets everything after it.
					history, found = nil, true
					continue
				}
				if !f.caught {
					history = append(history, f.text)
					keep := replay
					if found {
						keep = MaxLogReplay
					}
					if len(history) > keep {
						history = history[len(history)-keep:]
						// A resume past the most cut records the reader had not seen, so it is told as a gap is.
						missed = found
					}
					continue
				}
				caught = true
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Accel-Buffering", "no")
				w.WriteHeader(http.StatusOK)
				if last != "" && (!found || missed) {
					if _, err := w.Write(a.logGap(last)); err != nil {
						return
					}
				}
				for _, h := range history {
					if _, err := w.Write(h); err != nil {
						return
					}
				}
				history = nil
				if _, err := w.Write([]byte(": " + EventsReplayed + "\n\n")); err != nil || rc.Flush() != nil {
					return
				}
			case <-beat.C:
				if list != nil {
					if on, err := list.On(features.StreamingLogs.ID); err != nil || !on {
						return
					}
				}
				if !caught {
					continue
				}
				if _, err := w.Write([]byte(": heartbeat\n\n")); err != nil || rc.Flush() != nil {
					return
				}
			}
		}
	}
}

// logGap is the gap record's frame: the server's own WARN record, naming the place the reader had when it is one, with no id, so the reader's place stays its own.
func (a App) logGap(last string) []byte {
	if !logPlace.MatchString(last) {
		last = ""
	}
	who := actor.Who()
	raw, _ := json.Marshal(logs.Record{Timestamp: time.Now().UTC().Format(time.RFC3339Nano), SeverityText: "WARN", SeverityNumber: 13, Body: LogGapBody,
		Attributes: map[string]any{logs.ActorKey: who.Name, logs.ActorSourceKey: who.Source, "lastKnown": last}, Resource: map[string]string{"service.name": a.ID, "service.version": a.Version}})
	return []byte("data: " + string(raw) + "\n\n")
}
