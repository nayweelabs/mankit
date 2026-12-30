package noticehub

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/serve"
)

// The bell's history on the app's server (contracts mankit/v5 notice-list).
const (
	Path = "/api/notices"
	Kind = "NoticeList"
)

// noticeAttr is what every line that keeps a message holds, so History decodes no other line.
var noticeAttr = []byte(`"` + NoticeKey + `":`)

// maxLine is the most bytes of one log line History holds: a longer line is no message it can show, so it is skipped and reading goes on,
// and a message whose line would be longer is refused (lineFits), a page's (Send) and one the server shows itself (Show, ShowUndo) alike, so the bell never logs a message it cannot read back.
const maxLine = 4 * 1024 * 1024

// History is every message the app's server showed, newest first, read back from the log at path and the files rotated from it (logs.Files):
// each is the notice.shown event its log line keeps under NoticeKey, so the bell outlasts a restart and the log is the history's one home.
// It holds shown messages only: a page question (notice.asked) is logged but answered on the page, and notice-list takes notice.shown alone.
// A line that is no record, or no message of product, is skipped, one without "notice": before it is decoded, one over maxLine unread; a log not written yet is no message at all.
// The log is only a file a server logs to, a detached one's; a server in the foreground logs to its terminal, so it has no history after a restart: its path is "" (serve.Site.Logged), which is an empty history.
// A rotation while History reads can move a file between its list (logs.Files) and its opening: a message read twice is kept once, by its event id, and a file moved away is skipped, so a message can be missed then.
func History(path, product string) ([]events.Event, error) {
	list, _, err := history(path, product)
	return list, err
}

// history is History and the number of lines it skipped as over maxLine, which Route logs.
func history(path, product string) ([]events.Event, int, error) {
	out := []events.Event{}
	if path == "" {
		return out, 0, nil // no log file, so no files rotated from it either: the working folder is never read
	}
	skipped := 0
	seen := map[string]bool{}
	for _, p := range logs.Files(path) {
		f, err := os.Open(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, 0, err
		}
		r := bufio.NewReaderSize(f, 64*1024)
		var line []byte
		long := false
		for {
			chunk, err := r.ReadSlice('\n')
			chunk = bytes.TrimSuffix(chunk, []byte("\n"))
			if !long && len(line)+len(chunk) > maxLine {
				long, line = true, line[:0]
			}
			if !long {
				line = append(line, chunk...)
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if err != nil && !errors.Is(err, io.EOF) {
				_ = f.Close()
				return nil, 0, err
			}
			if e, ok := noticeOf(line, product); !long && ok && !seen[e.ID] {
				seen[e.ID] = true
				out = append(out, e)
			}
			if long {
				skipped++
			}
			line, long = line[:0], false
			if err != nil {
				break
			}
		}
		_ = f.Close()
	}
	slices.Reverse(out)
	return out, skipped, nil
}

// noticeOf is the notice.shown event of product that a log line keeps under NoticeKey, if it keeps one.
func noticeOf(line []byte, product string) (events.Event, bool) {
	if !bytes.Contains(line, noticeAttr) {
		return events.Event{}, false
	}
	var rec struct {
		Attributes struct {
			Notice *events.Event `json:"notice"`
		} `json:"attributes"`
	}
	if json.Unmarshal(line, &rec) != nil || rec.Attributes.Notice == nil || rec.Attributes.Notice.Type != product+"."+ShownType {
		return events.Event{}, false
	}
	return *rec.Attributes.Notice, true
}

// Route is GET Path, the bell's history as a NoticeList, which a page with live events off reads when the bell opens: RouteLogged with n.Log as its logger.
// No command names it: a person reads the history on the page, and the log itself on the CLI.
// The serve logger reaches an app only after the routes are built, so an app that gives it to Send gives it to RouteLogged too, with the same log func; see RouteLogged.
func (n Notices) Route(logPath func() string) serve.Route {
	return n.RouteLogged(logPath, func() *slog.Logger { return n.Log })
}

// RouteLogged is Route with its warning logged by the logger log hands over, read on each request as Send reads it; nil, or a nil logger, means n.Log.
// A log line over maxLine is skipped, the messages around it still answered, and said in one warning per request (none when there is no logger).
// logPath and log are read on each request, because serve knows its log's path and logger only once it has bound, after the routes are built: serve.Site.Logged hands them over,
// as in `var log *slog.Logger; var logPath string; site.Logged = func(l *slog.Logger, p string) { log, logPath = l, p }; logged := func() *slog.Logger { return log }`, then
// `site.Routes = append(site.Routes, n.Send(logged), n.RouteLogged(func() string { return logPath }, logged))`.
func (n Notices) RouteLogged(logPath func() string, log func() *slog.Logger) serve.Route {
	return serve.Route{Pattern: http.MethodGet + " " + Path, Handler: func(w http.ResponseWriter, r *http.Request) {
		list, skipped, err := history(logPath(), n.Product)
		if err != nil {
			serve.WriteError(w, r, http.StatusInternalServerError, unreadable(err))
			return
		}
		l := n.Log
		if log != nil {
			if got := log(); got != nil {
				l = got
			}
		}
		if skipped > 0 && l != nil {
			l.WarnContext(r.Context(), fmt.Sprintf("the bell's history skipped %d log lines over %d bytes, which hold no message it can show", skipped, maxLine))
		}
		serve.Write(w, r, http.StatusOK, Kind, list)
	}}
}

// unreadable is err as a problem whose detail names the log by its base name at most, so an answer never holds the log's absolute path.
func unreadable(err error) error {
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return problem.Fail(problem.TypeFailed, "", "the bell's history cannot be read")
	}
	name := filepath.Base(pe.Path)
	return problem.FailAt(problem.TypeFailed, "", name, fmt.Sprintf("the bell's history cannot be read: %s: %v", name, pe.Err))
}
