package noticehub

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"slices"

	"go.naywee.com/mankit/v5/events"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/serve"
)

// The bell's history on the app's server (contracts mankit/v5 notice-list).
const (
	Path = "/api/notices"
	Kind = "NoticeList"
)

// noticeAttr is what every line that keeps a message holds, so History decodes no other line.
var noticeAttr = []byte(`"` + NoticeKey + `":`)

// History is every message the app's server showed, newest first, read back from the log at path and the files rotated from it (logs.Files):
// each is the notice.shown event its log line keeps under NoticeKey, so the bell outlasts a restart and the log is the history's one home.
// It holds shown messages only: a page question (notice.asked) is logged but answered on the page, and notice-list takes notice.shown alone.
// A line that is no record, or no message of product, is skipped, one without "notice": before it is decoded; a log not written yet is no message at all.
// The log is only a file a server logs to, a detached one's; a server in the foreground logs to its terminal, so it has no history after a restart.
// A rotation while History reads can move a file between its list (logs.Files) and its opening: a message read twice is kept once, by its event id, and a file moved away is skipped, so a message can be missed then.
func History(path, product string) ([]events.Event, error) {
	out := []events.Event{}
	seen := map[string]bool{}
	for _, p := range logs.Files(path) {
		f, err := os.Open(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s := bufio.NewScanner(f)
		s.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for s.Scan() {
			if !bytes.Contains(s.Bytes(), noticeAttr) {
				continue
			}
			var rec struct {
				Attributes struct {
					Notice *events.Event `json:"notice"`
				} `json:"attributes"`
			}
			if json.Unmarshal(s.Bytes(), &rec) != nil || rec.Attributes.Notice == nil || rec.Attributes.Notice.Type != product+"."+ShownType || seen[rec.Attributes.Notice.ID] {
				continue
			}
			seen[rec.Attributes.Notice.ID] = true
			out = append(out, *rec.Attributes.Notice)
		}
		err = s.Err()
		_ = f.Close()
		if err != nil {
			return nil, err
		}
	}
	slices.Reverse(out)
	return out, nil
}

// Route is GET Path, the bell's history as a NoticeList, which a page with live events off reads when the bell opens.
// No command names it: a person reads the history on the page, and the log itself on the CLI.
// logPath is read on each request, because serve knows its log's path only once it has bound, after the routes are built: serve.Site.Logged hands it over,
// as in `var logPath string; site.Logged = func(_ *slog.Logger, p string) { logPath = p }; site.Routes = append(site.Routes, n.Route(func() string { return logPath }))`.
func (n Notices) Route(logPath func() string) serve.Route {
	return serve.Route{Pattern: http.MethodGet + " " + Path, Handler: func(w http.ResponseWriter, r *http.Request) {
		list, err := History(logPath(), n.Product)
		if err != nil {
			serve.WriteError(w, r, http.StatusInternalServerError, err)
			return
		}
		serve.Write(w, r, http.StatusOK, Kind, list)
	}}
}
