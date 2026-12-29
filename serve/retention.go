package serve

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/home"
	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/settings"
)

// cleanEvery is how often a detached server cleans its logs folder besides at its start and after each rotation; a var only so a test can shorten it.
var cleanEvery = time.Hour

// cleanLogs is how a server cleans its logs folder; a var only so a test can hold a clean under way.
var cleanLogs = logs.Clean

// LogLimits are the app's retention.logs.days and retention.logs.size-mb as its environment and config.yaml say them (ADR-E10); a value a key's Check refuses is the app's config that cannot be read, so the server does not start on it.
func (a App) LogLimits() (retention.Limits, error) {
	return a.limits(settings.RetentionLogsDays, settings.RetentionLogsSize)
}

// EventLimits are the app's retention.events.days and retention.events.size-mb, read as LogLimits reads the log ones.
func (a App) EventLimits() (retention.Limits, error) {
	return a.limits(settings.RetentionEventsDays, settings.RetentionEventsSize)
}

// limits are a stream's days and size-mb keys as the app's environment and config.yaml say them; a value a key's Check refuses is the app's config that cannot be read.
func (a App) limits(days, size settings.Key) (retention.Limits, error) {
	keys := []settings.Key{days, size}
	rows, err := settings.LoadFor(a.ID, settings.Path(a.folder(), ""), keys)
	if err != nil {
		return retention.Limits{}, problem.Fail(problem.TypeFailed, ReasonConfigUnreadable, err.Error())
	}
	n := make([]int, len(keys))
	for i, k := range keys {
		if err := k.Check(k, rows[i].Value); err != nil {
			detail := err.Error()
			var p *problem.Problem
			if errors.As(err, &p) {
				detail = p.Detail
			}
			return retention.Limits{}, problem.Fail(problem.TypeFailed, ReasonConfigUnreadable, detail)
		}
		n[i], _ = strconv.Atoi(rows[i].Value)
	}
	return retention.Limits{Age: time.Duration(n[0]) * 24 * time.Hour, Size: int64(n[1]) << 20}, nil
}

// LogsFolder is the folder of the app's log files: a detached server logs to <LogsFolder>/<logName(addr)>, and keepLogs cleans the folder.
func (a App) LogsFolder() (string, error) { return home.ProductLogs(home.Folder(a.folder())) }

// keepLogs cleans the logs folder of file by lim (logs.Clean): now, after each rotation and every cleanEvery, one clean at a time, until stop, which waits for a clean under way.
// A <name>.log is being written while a live server owns it: file itself, and the log of each record in servers, the folder of server records (rec.Spec.Log). A record is there while its server serves and goes as it stops; one a crash left keeps its log until `server list` or `server stop` removes it. Records that cannot be read keep every <name>.log, and that is logged.
// What it cannot delete is logged, and the server goes on; the next clean tries again.
func keepLogs(log *slog.Logger, file *logs.File, lim retention.Limits, servers string) (stop func()) {
	dir := filepath.Dir(file.Name())
	var (
		mu      sync.Mutex
		stopped bool
	)
	clean := func() {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		owned := map[string]bool{filepath.Clean(file.Name()): true}
		recs, err := readRecords(servers)
		for _, r := range recs {
			if r.Spec.Log != "" {
				owned[filepath.Clean(r.Spec.Log)] = true
			}
		}
		writing := func(path string) bool { return owned[path] }
		if err != nil {
			log.Warn("the server records cannot be read, so no log a server writes is deleted", "problem", problem.Fail(problem.TypeFailed, ReasonRetentionFailed, err.Error()))
			writing = func(string) bool { return true }
		}
		deleted, err := cleanLogs(dir, lim, time.Now(), writing)
		if len(deleted) > 0 {
			log.Info("old log files deleted", "count", len(deleted), "folder", dir)
		}
		if err != nil {
			log.Warn("old log files cannot all be deleted; the next clean tries again", "problem", problem.Fail(problem.TypeFailed, ReasonRetentionFailed, err.Error()))
		}
	}
	clean()
	file.OnRotate(clean)
	done := make(chan struct{})
	tick := time.NewTicker(cleanEvery)
	go func() {
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				clean()
			}
		}
	}()
	return func() {
		close(done)
		file.OnRotate(nil)
		mu.Lock()
		stopped = true
		mu.Unlock()
	}
}
