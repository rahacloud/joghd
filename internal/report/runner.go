package report

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
	"uuid"

	"github.com/rahacloud/joghd/internal/alerter"
	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/cron"
	"github.com/rahacloud/joghd/internal/domain"
)

// clockCheck is the longest the runner waits before it reads the wall clock
// again. Timers run on the monotonic clock, which stands still while the host
// is suspended and ignores a step of the wall clock, so one timer armed for a
// week would send the report late; waking up every so often keeps it at the
// configured local time.
const clockCheck = time.Minute

// scheduled is one configured report, parsed.
type scheduled struct {
	name     string
	include  domain.ReportInclude
	schedule cron.Schedule
	location *time.Location
}

// Runner sends every configured report on its schedule.
type Runner struct {
	reports []scheduled
	store   *Store
	alerter alerter.Alerter
	now     func() time.Time
}

// NewRunner parses the reports, which the configuration has validated, and
// prepares them to be sent through alt with the state in store.
func NewRunner(reports []config.ReportConfig, store *Store, alt alerter.Alerter, now func() time.Time) (*Runner, error) {
	r := &Runner{store: store, alerter: alt, now: now}

	for _, cfg := range reports {
		schedule, err := cron.Parse(cfg.Schedule)
		if err != nil {
			return nil, fmt.Errorf("report %q: %w", cfg.Name, err)
		}

		loc, err := cfg.Location()
		if err != nil {
			return nil, fmt.Errorf("report %q: %w", cfg.Name, err)
		}

		r.reports = append(r.reports, scheduled{name: cfg.Name, include: cfg.Include, schedule: schedule, location: loc})
	}

	return r, nil
}

// Len returns the number of reports the runner sends.
func (r *Runner) Len() int {
	return len(r.reports)
}

// Run sends each report at each time its schedule matches, until ctx is
// cancelled.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup

	for _, rep := range r.reports {
		wg.Go(func() {
			r.loop(ctx, rep)
		})
	}

	wg.Wait()
}

func (r *Runner) loop(ctx context.Context, rep scheduled) {
	at := r.now()

	for {
		// Never before the last run: a wall clock stepped back must not send
		// the same report twice.
		next, ok := rep.schedule.Next(later(r.now(), at), rep.location)
		if !ok {
			slog.Error("Report schedule has no next run", "report", rep.name)

			return
		}

		slog.Debug("Next report scheduled", "report", rep.name, "at", next)

		if !r.waitUntil(ctx, next) {
			return
		}

		at = next
		r.send(ctx, rep)
	}
}

// waitUntil returns true once the wall clock reaches t, or false when ctx is
// cancelled first. It never sleeps longer than clockCheck at a time, so a
// wall clock that steps or a host that wakes from suspend is seen within that
// long.
func (r *Runner) waitUntil(ctx context.Context, t time.Time) bool {
	for {
		wait := t.Sub(r.now())
		if wait <= 0 {
			return true
		}

		timer := time.NewTimer(min(wait, clockCheck))

		select {
		case <-ctx.Done():
			timer.Stop()

			return false
		case <-timer.C:
		}
	}
}

// send takes the report's snapshot and fans it out under a bounded context,
// so a slow alerter cannot delay the next report.
func (r *Runner) send(ctx context.Context, rep scheduled) {
	report := r.store.Snapshot(rep.name)
	report.ID = uuid.NewV7()
	report.Name = rep.name
	report.Include = rep.include
	report.Since = report.Since.In(rep.location)
	report.Timestamp = report.Timestamp.In(rep.location)

	ctx, cancel := context.WithTimeout(ctx, config.AlertFanoutTimeout)
	defer cancel()

	if err := r.alerter.SendReport(ctx, report); err != nil {
		slog.Error("Failed to send report", "report", rep.name, "report_id", report.ID, "error", err)

		return
	}

	slog.Info("Sent report", "report", rep.name, "report_id", report.ID, "targets", len(report.Targets))
}
