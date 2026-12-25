package serve

import (
	"log/slog"

	"go.naywee.com/mankit/v5/logs"
	"go.naywee.com/mankit/v5/problem"
	"go.naywee.com/mankit/v5/retention"
	"go.naywee.com/mankit/v5/store"
)

// Recorder is a Part that keeps what it streams on disk while a server serves, such as the event history (ADR-E10): serve starts it once, as the server starts and before it serves, and stops it as the server stops.
// Only a server records: Handler alone never starts one, so a CLI process never writes a history.
type Recorder interface {
	// Record keeps the history with rec until stop, which waits until what is kept is written.
	Record(rec Recording) (stop func())
}

// Recording is what a Recorder keeps its history with.
type Recording struct {
	Data   *store.Scope     // the app's own data folder, through the storage port (ADR-S22); every server of the app writes the same one
	Limits retention.Limits // the app's retention.events.days and retention.events.size-mb, all its servers' history together
	Server string           // the address the server bound, such as 127.0.0.1:5174, which tells its history from the app's other servers'
	Log    *slog.Logger     // the server's own log
}

// record starts every Recorder on the app's feature list, with the app's data folder and its event limits, and gives what stops them.
// A limit the key refuses stops the start, as a log limit does; a data folder that cannot be opened is said in the log, and the server serves without a history.
func (a App) record(site Site, log *slog.Logger, bound string) (stop func(), err error) {
	stop = func() {}
	if site.Features == nil {
		return stop, nil
	}
	var recs []Recorder
	for _, p := range site.Features.Parts() {
		if r, ok := p.Part.(Recorder); ok {
			recs = append(recs, r)
		}
	}
	if len(recs) == 0 {
		return stop, nil
	}
	lim, err := a.eventLimits()
	if err != nil {
		return stop, err
	}
	// Unlogged, as the history writes about once a second and would push the app's other changes out of the folder's change log.
	data, err := store.Data(store.App{ID: a.ID, Command: a.command(), Version: a.Version, Features: site.Features, Log: logs.Writer(log, slog.LevelWarn), Unlogged: true})
	if err != nil {
		log.Warn("the data folder cannot be opened, so no event history is kept", "problem", problem.Fail(problem.TypeFailed, ReasonRetentionFailed, err.Error()))
		return stop, nil
	}
	stops := make([]func(), 0, len(recs))
	for _, r := range recs {
		stops = append(stops, r.Record(Recording{Data: data, Limits: lim, Server: bound, Log: log}))
	}
	return func() {
		for _, s := range stops {
			s()
		}
		_ = data.Close()
	}, nil
}
