package serve

import (
	"errors"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/settings"
)

// cleanEvery is how often a detached server cleans its logs folder besides at its start and after each rotation; a var only so a test can shorten it.
var cleanEvery = time.Hour

// logLimits are the app's retention.logs.days and retention.logs.size-mb as its environment and config.yaml say them (ADR-E10); a value a key's Check refuses is the app's config that cannot be read, so the server does not start on it.
func (a App) logLimits() (retention.Limits, error) {
	keys := []settings.Key{settings.RetentionLogsDays, settings.RetentionLogsSize}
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

// keepLogs cleans the logs folder of file by lim (logs.Clean): now, after each rotation and every cleanEvery, one clean at a time, until stop, which waits for a clean under way.
// What it cannot delete is logged, and the server goes on; the next clean tries again.
func keepLogs(log *slog.Logger, file *logs.File, lim retention.Limits) (stop func()) {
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
		deleted, err := logs.Clean(dir, lim, time.Now())
		if len(deleted) > 0 {
			log.Info("old log files deleted", "count", len(deleted), "folder", dir)
		}
		if err != nil {
			log.Warn("old log files cannot all be deleted; the next clean tries again", "problem", problem.Fail(problem.TypeFailed, "retention_failed", err.Error()))
		}
	}
	clean()
	file.OnRotate(clean)
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(cleanEvery)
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
