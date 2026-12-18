package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"go.naywee.com/mankit/v5/features"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// Console is the feature of the page's console for an app's list: GET LogsPath, a detached server's own log streamed to the page, a pro feature, so a pro or enterprise license or the trial opens it.
// An app adds it to its features, as it adds events.Feature, once its contract answers mankit/v5 (CheckFeatures); the console's events are the feature events.
var Console = features.Feature{ID: "console", Title: "Logs in the page", Covers: "GET /api/logs, the server's own log in the page's console", Tier: features.Pro}

// LogReplay is how many of the newest records a log stream sends first when ?replay is not given, so a page opens on what just happened without reading a whole rotated log.
const LogReplay = 500

// ReasonBadLogFilter is the reason a log stream is refused with when ?since or ?level is not one server logs takes.
const ReasonBadLogFilter = "bad_log_filter"

// logHeartbeat is how often an idle log stream gets a comment, and the feature console is asked again.
var logHeartbeat = 15 * time.Second

// logStream is GET LogsPath, served while the feature Console is on: the log at path read as server logs reads it, each record scrubbed of secrets, as Server-Sent Events (contracts mankit/v5 log-record).
// It sends the newest ?replay records (LogReplay without it) from ?since on, of ?level and above, each with its place in the log as its id (logPos, <generation>:<offset>), then the replayed comment, then each new record, across rotations;
// with Last-Event-ID, only the records after that place, exactly though the log rotated since, or every kept one when its file is rotated away. A line that is no record, such as what a crash wrote, is never sent: only a record went through the redacting log.
// It ends when the client leaves, the server stops or the feature console is switched off.
func (a App) logStream(list *features.List, path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if path == "" {
			WriteError(w, r, http.StatusNotFound, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s logs to its own terminal: only a detached server (serve --detach) has a log the page can read", a.command())))
			return
		}
		q := r.URL.Query()
		keep, err := logFilter(q.Get("since"), q.Get("level"), time.Now())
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
			replay = n
		}
		last := r.Header.Get("Last-Event-ID")
		frameOf := func(line []byte, at logPos) []byte {
			line = redact.JSON(line, true)
			var rec logs.Record
			if json.Unmarshal(line, &rec) != nil || rec.Timestamp == "" {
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
		caught := false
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
					// Last-Event-ID's line: the client has everything up to here.
					history = nil
					continue
				}
				if !f.caught {
					history = append(history, f.text)
					if len(history) > replay {
						history = history[len(history)-replay:]
					}
					continue
				}
				caught = true
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Accel-Buffering", "no")
				w.WriteHeader(http.StatusOK)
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
				if on, err := list.On(Console.ID); err != nil || !on {
					return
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
