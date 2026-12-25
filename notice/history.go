package notice

import (
	"bufio"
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

// History is every message the app's server showed, newest first, read back from the log at path and the files rotated from it (logs.Files):
// each is the notice.shown event its log line keeps under NoticeKey, so the bell outlasts a restart and the log is the history's one home.
// A line that is no record, or no message of product, is skipped; a log not written yet is no message at all.
func History(path, product string) ([]events.Event, error) {
	out := []events.Event{}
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
			var rec struct {
				Attributes struct {
					Notice *events.Event `json:"notice"`
				} `json:"attributes"`
			}
			if json.Unmarshal(s.Bytes(), &rec) != nil || rec.Attributes.Notice == nil || rec.Attributes.Notice.Type != product+"."+ShownType {
				continue
			}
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
func (n Notices) Route(logPath string) serve.Route {
	return serve.Route{Pattern: http.MethodGet + " " + Path, Handler: func(w http.ResponseWriter, r *http.Request) {
		list, err := History(logPath, n.Product)
		if err != nil {
			serve.WriteError(w, r, http.StatusInternalServerError, err)
			return
		}
		serve.Write(w, r, http.StatusOK, Kind, list)
	}}
}
