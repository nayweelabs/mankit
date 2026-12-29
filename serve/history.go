package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"go.naywee.com/mankit/v5/internal/configdoc"
	"go.naywee.com/mankit/v5/internal/historypage"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/redact"
)

// logRecordSchema is a log record's schema, each line of a log read through the shared reader (G-CODE-9).
const logRecordSchema = "mankit/v7/log-record.schema.json"

// EventsHistoryPath is where an app's kept events are read a page at a time (contracts mankit/v5 event-history), gated as EventsPath is; events serves it, server events reads it.
const EventsHistoryPath = EventsPath + "/history"

// LogsHistoryPath is where a detached server's kept log is read a page at a time (contracts mankit/v5 log-history), gated as LogsPath is.
const LogsHistoryPath = LogsPath + "/history"

// ReasonBadHistoryQuery is the reason a history page is refused with when ?before, ?limit, ?since, ?until or ?level is not one it takes.
const ReasonBadHistoryQuery = "bad_history_query"

// ReasonTooManyPages is the reason a history page is refused with while the server reads its most pages of that stream at once (historypage.Reads); a page later is read.
const ReasonTooManyPages = "too_many_pages"

// logHistory is GET LogsHistoryPath, served while the feature streaming-logs is on, as the log stream is: the kept log at path, every file rotated from it and the file itself, a page at a time, newest first (contracts mankit/v5 log-history).
// It sends at most ?limit records before ?before, a place a page gave as next (logPos), of ?level and above, holding ?text in their JSON, any case, from ?since on and before ?until, each scrubbed of secrets as the stream sends it;
// next is the place of the page's oldest record while older ones match, and a ?before no kept file holds gives an empty page. A line that is no record is never sent, nor a record whose time cannot be read, which the contract refuses.
// The log is read from its oldest file up to ?before and no further; a record is weighed by level and time before it is scrubbed, and only one ?text weighs is scrubbed before it is kept. At most historypage.Reads pages are read at once.
func (a App) logHistory(path string) http.HandlerFunc {
	var gate historypage.Gate
	return func(w http.ResponseWriter, r *http.Request) {
		if path == "" {
			WriteError(w, r, http.StatusNotFound, problem.Fail(problem.TypeNotFound, "", fmt.Sprintf("%s logs to its own terminal: only a detached server (serve --detach) has a log the page can read", a.command())))
			return
		}
		q := r.URL.Query()
		refuse := func(detail string) {
			WriteError(w, r, http.StatusBadRequest, problem.Fail(problem.TypeRefused, ReasonBadHistoryQuery, detail))
		}
		limit, since, until, err := historypage.Query(q, time.Now())
		if err != nil {
			refuse(err.Error())
			return
		}
		least := 0
		if v := q.Get("level"); v != "" {
			n, ok := levels[strings.ToLower(v)]
			if !ok {
				refuse(fmt.Sprintf("?level=%q is not one of debug, info, warn or error", v))
				return
			}
			least = n
		}
		before := q.Get("before")
		if before != "" && !logPlace.MatchString(before) {
			refuse(fmt.Sprintf("?before=%q is not a place in the log, <generation>:<offset>", before))
			return
		}
		text := bytes.ToLower([]byte(q.Get("text")))
		if !gate.Enter() {
			WriteError(w, r, http.StatusServiceUnavailable, problem.Fail(problem.TypeRefused, ReasonTooManyPages, fmt.Sprintf("%d pages of the log are being read, the most this server reads at once; try again later", historypage.Reads)))
			return
		}
		defer gate.Leave()

		type kept struct {
			line     []byte
			at       string
			scrubbed bool
		}
		// The newest limit+1 records that match before the place, oldest first: one more than the page says older ones match.
		var page []kept
		var oldest time.Time
		reached := before == ""
		// At ?before the read stops: nothing after it is on the page.
		ctx, stop := context.WithCancel(r.Context())
		defer stop()
		err = readLog(ctx, path, false, func(line []byte, at logPos) {
			if before != "" && at.String() == before {
				reached = true
				stop()
				return
			}
			var rec logs.Record
			if json.Unmarshal(configdoc.Fill(logRecordSchema, line), &rec) != nil || rec.Timestamp == "" {
				return
			}
			stamp, err := time.Parse(time.RFC3339Nano, rec.Timestamp)
			if oldest.IsZero() && err == nil {
				oldest = stamp
			}
			if err != nil || rec.SeverityNumber < least || !historypage.InTime(stamp, since, until) {
				return
			}
			k := kept{line: line, at: at.String()}
			if len(text) > 0 {
				// ?text weighs the record as it is sent, so it cannot find a secret.
				k.line, k.scrubbed = redact.JSON(line, true), true
				if !bytes.Contains(bytes.ToLower(k.line), text) {
					return
				}
			}
			k.line = bytes.Clone(k.line)
			page = append(page, k)
			if len(page) > limit+1 {
				page = page[1:]
			}
		}, nil)
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			WriteError(w, r, http.StatusInternalServerError, fmt.Errorf("the log cannot be read: %w", err))
			return
		}
		if !reached {
			page = nil
		}
		next := ""
		if len(page) > limit {
			page = page[1:]
			next = page[0].at
		}
		items := make([][]byte, 0, len(page))
		for i := len(page) - 1; i >= 0; i-- {
			line := page[i].line
			if !page[i].scrubbed {
				line = redact.JSON(line, true)
			}
			items = append(items, line)
		}
		historypage.Write(w, items, next, oldest)
	}
}

// pageFlags are the flags with which server events and server logs read a history page instead of the stream or the file.
type pageFlags struct {
	before, until string
	limit         int
}

func addPageFlags(c *cobra.Command, what string) *pageFlags {
	f := &pageFlags{}
	c.Flags().StringVar(&f.before, "before", "", "print a page of "+what+" older than this place, the one a page gave")
	c.Flags().StringVar(&f.until, "until", "", "print a page of "+what+" before this time: a duration such as 10m, or an RFC 3339 time")
	c.Flags().IntVar(&f.limit, "limit", historypage.Limit, fmt.Sprintf("print a page of at most this many %s, 1 to %d", what, historypage.MaxLimit))
	return f
}

// paged is whether one of the page flags is given; with --follow it is refused, as a page is what the server kept.
// A --since or --until given as a duration is made the time it names now, so the page and the next one the hint reads (printPage) ask the same times.
func (f *pageFlags) paged(c *cobra.Command, follow bool) (bool, error) {
	on := c.Flags().Changed("before") || c.Flags().Changed("until") || c.Flags().Changed("limit")
	if !on {
		return false, nil
	}
	if follow {
		return false, errors.New("--follow reads what comes; --before, --until and --limit read a page of what was kept: give one or the other")
	}
	if f.limit < 1 || f.limit > historypage.MaxLimit {
		return false, fmt.Errorf("--limit %d is not a whole number from 1 to %d", f.limit, historypage.MaxLimit)
	}
	now := time.Now()
	for _, name := range []string{"since", "until"} {
		flag := c.Flags().Lookup(name)
		if flag == nil || flag.Value.String() == "" {
			continue
		}
		v := flag.Value.String()
		if _, err := time.ParseDuration(v); err != nil {
			continue
		}
		at, err := historypage.Time("--"+name, v, now)
		if err != nil {
			return false, err
		}
		if err := c.Flags().Set(name, at.UTC().Format(time.RFC3339Nano)); err != nil {
			return false, err
		}
	}
	return true, nil
}

// query is the page's query with the filters given, each one only when set.
func (f *pageFlags) query(filters ...string) string {
	q := url.Values{}
	q.Set("limit", strconv.Itoa(f.limit))
	if f.before != "" {
		q.Set("before", f.before)
	}
	if f.until != "" {
		q.Set("until", f.until)
	}
	for i := 0; i+1 < len(filters); i += 2 {
		if filters[i+1] != "" {
			q.Set(filters[i], filters[i+1])
		}
	}
	return "?" + q.Encode()
}

// readPage reads the history page at url with token: the page as the server sent it, and the page read; a server that sends none is refused as its stream is.
func readPage(ctx context.Context, url, token, what string) ([]byte, historypage.Page, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, historypage.Page{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, historypage.Page{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, historypage.Page{}, refusedStream(resp, what)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, historypage.Page{}, err
	}
	var p historypage.Page
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, historypage.Page{}, fmt.Errorf("the server's page is no history page: %w", err)
	}
	return raw, p, nil
}

// printPage prints a page of the server at addr: as the server sent it with -o json; otherwise header, then each item by line, oldest first as the stream and the file are,
// and, while older ones are kept, on stderr the command that reads them: this one again, for addr, with every flag given, --limit and --before the page's next.
func printPage(c *cobra.Command, addr, out string, raw []byte, p historypage.Page, header func(), line func([]byte)) {
	w := c.OutOrStdout()
	if out == "json" {
		fmt.Fprint(w, string(raw))
		return
	}
	header()
	for i := len(p.Items) - 1; i >= 0; i-- {
		line(p.Items[i])
	}
	if p.Next == "" {
		return
	}
	again := []string{c.CommandPath(), shellWord(addr)}
	c.Flags().Visit(func(f *pflag.Flag) {
		switch {
		case f.Name == "before" || f.Name == "limit":
		case f.Value.Type() == "bool":
			again = append(again, "--"+f.Name+"="+f.Value.String())
		default:
			again = append(again, "--"+f.Name, shellWord(f.Value.String()))
		}
	})
	again = append(again, "--limit", c.Flags().Lookup("limit").Value.String(), "--before", shellWord(p.Next))
	fmt.Fprintf(c.ErrOrStderr(), "older: %s\n", strings.Join(again, " "))
}

// shellWord is s as one word of a shell command: as it is when it holds only letters, digits and ._:/@=+,-, else single-quoted, and made printable.
func shellWord(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._:/@=+,-", r))
	}) {
		return s
	}
	return printable("'" + strings.ReplaceAll(s, "'", `'\''`) + "'")
}
