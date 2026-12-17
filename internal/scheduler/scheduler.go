// Package scheduler runs health checks on a repeating schedule and decides
// which state changes are worth alerting about.
//
// Each target gets its own goroutine and its own state, so targets never
// interfere with one another; the only shared state is the report store, which
// each loop updates after every check. Alerts fire on the transition into failure, on
// recovery, and on a reminder cadence derived from the target's interval;
// a steady-state failure is logged rather than re-alerted. Sleeps between
// checks carry a small random jitter so targets sharing an interval do not
// probe in lockstep. [Scheduler.Alive] tells whether every target's loop
// still finishes its checks, so a heartbeat can stop when one hangs.
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rahacloud/joghd/internal/alerter"
	"github.com/rahacloud/joghd/internal/checker"
	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/domain"
	"github.com/rahacloud/joghd/internal/metrics"
	"github.com/rahacloud/joghd/internal/report"
)

// tickJitterFraction is the largest share of a target's interval that may be
// added to any one sleep between checks. Without it every target configured
// with the same interval fires in lockstep for the life of the process, so a
// group of endpoints behind one gateway all get probed on the same instant.
const tickJitterFraction = 0.1

// stallGrace is how long a target's loop may take past two intervals before
// [Scheduler.Alive] calls it stuck. Two intervals cover the wait between
// checks with its jitter; the grace covers one check with all its retries and
// the alert fan-out after it (config.AlertFanoutTimeout), with room to spare,
// so a slow but working loop is never reported.
const stallGrace = 5 * time.Minute

// targetState tracks one target between checks. Each instance belongs to the
// single goroutine running that target's loop, so it needs no locking and two
// targets sharing a URL cannot interfere with each other.
type targetState struct {
	status        domain.HealthStatus
	lastAlertTime time.Time

	// certOnly says that the latest check failed only because the certificate
	// expires soon. The warning lasts for days, and an outage in that time is
	// news of its own.
	certOnly bool

	// rand is owned by this target's goroutine and created on first use.
	// math/rand/v2's *Rand is not safe for concurrent use, so each loop gets
	// its own rather than contending on the global source.
	rand *rand.Rand
}

// Scheduler manages periodic health checks for multiple targets.
type Scheduler struct {
	checker            checker.Checker
	alerter            alerter.Alerter
	recorder           metrics.Recorder
	store              *report.Store
	targets            []domain.Target
	reminderMultiplier int

	// progress holds, for each target by index, the Unix time in
	// nanoseconds at which its loop last started or finished a check. Zero
	// means that Start has not run yet.
	progress []atomic.Int64
}

// New creates a new scheduler. Every check is recorded into store for the
// scheduled reports.
func New(
	chk checker.Checker,
	alt alerter.Alerter,
	rec metrics.Recorder,
	store *report.Store,
	targets []domain.Target,
	appCfg config.AppConfig,
) *Scheduler {
	for _, t := range targets {
		rec.RegisterTarget(t)
	}

	return &Scheduler{
		checker:            chk,
		alerter:            alt,
		recorder:           rec,
		store:              store,
		targets:            targets,
		reminderMultiplier: appCfg.ReminderMultiplier,
		progress:           make([]atomic.Int64, len(targets)),
	}
}

// Start begins the scheduling loop. Blocks until context is cancelled.
func (s *Scheduler) Start(ctx context.Context) error {
	var wg sync.WaitGroup

	now := time.Now().UnixNano()
	for i := range s.progress {
		s.progress[i].Store(now)
	}

	for i, target := range s.targets {
		wg.Go(func() {
			s.runTargetLoop(ctx, target, &s.progress[i])
		})
	}

	slog.Info("Scheduler started", "targets", len(s.targets))

	// Wait for all goroutines to finish
	wg.Wait()

	slog.Info("Scheduler stopped")

	return nil
}

// Alive returns an error naming each target whose loop has not finished a
// check in two of its intervals plus stallGrace, which means that a check or
// an alert hangs. It returns nil before Start and while every loop moves.
func (s *Scheduler) Alive() error {
	now := time.Now()

	var stuck []string

	for i, target := range s.targets {
		last := s.progress[i].Load()
		if last == 0 {
			continue
		}

		if now.Sub(time.Unix(0, last)) > 2*target.Interval+stallGrace {
			stuck = append(stuck, target.Name)
		}
	}

	if len(stuck) > 0 {
		return fmt.Errorf("no check finished in time for %s", strings.Join(stuck, ", "))
	}

	return nil
}

func (s *Scheduler) runTargetLoop(ctx context.Context, target domain.Target, progress *atomic.Int64) {
	state := targetState{status: domain.StatusUnknown}

	// Run initial check immediately
	s.checkAndAlert(ctx, target, &state)
	progress.Store(time.Now().UnixNano())

	// A timer rather than a ticker: the delay is recomputed every round so
	// the jitter is re-drawn instead of being a fixed per-target offset.
	timer := time.NewTimer(state.nextDelay(target.Interval))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.checkAndAlert(ctx, target, &state)
			progress.Store(time.Now().UnixNano())
			timer.Reset(state.nextDelay(target.Interval))
		}
	}
}

// nextDelay returns interval plus up to tickJitterFraction of it.
//
// (*Rand).N is new in Go 1.27; being generic it draws the offset directly as a
// time.Duration, so the jitter cannot be computed in the wrong unit the way an
// int64 round trip through Int64N invites.
func (t *targetState) nextDelay(interval time.Duration) time.Duration {
	spread := time.Duration(float64(interval) * tickJitterFraction)
	if spread <= 0 {
		return interval
	}

	if t.rand == nil {
		t.rand = rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	}

	return interval + t.rand.N(spread)
}

func (s *Scheduler) checkAndAlert(ctx context.Context, target domain.Target, state *targetState) {
	result := s.checker.Check(ctx, target)
	s.recorder.ObserveCheck(result)
	s.store.Record(result)

	currentStatus := domain.StatusUnhealthy
	if result.Success {
		currentStatus = domain.StatusHealthy
	}

	previousStatus := state.status
	state.status = currentStatus

	causeChanged := result.CertExpiring() != state.certOnly
	state.certOnly = result.CertExpiring()

	switch {
	case !result.Success && (previousStatus != domain.StatusUnhealthy || causeChanged):
		// First failure, first check of an already-broken target, or a switch
		// between an expiring certificate and an outage.
		state.lastAlertTime = time.Now()
		s.send(ctx, target, domain.NewFailureAlert(result), "failure", slog.LevelWarn)

	case !result.Success && s.reminderDue(state, target):
		state.lastAlertTime = time.Now()
		s.send(ctx, target, domain.NewReminderAlert(result), "reminder", slog.LevelWarn)

	case !result.Success:
		slog.Warn("Target still unhealthy",
			"target", target.Name,
			"status", result.ActualStatus,
			"expected", target.ExpectedStatus,
		)

	case previousStatus == domain.StatusUnhealthy:
		// Recovered. A target that starts healthy has no recovery to report.
		state.lastAlertTime = time.Time{}
		s.send(ctx, target, domain.NewRecoveryAlert(result), "recovery", slog.LevelInfo)

	default:
		slog.Debug("Target healthy",
			"target", target.Name,
			"status", result.ActualStatus,
			"latency", result.Latency.Round(time.Millisecond),
		)
	}
}

// reminderDue reports whether a still-unhealthy target is due another alert.
func (s *Scheduler) reminderDue(state *targetState, target domain.Target) bool {
	if s.reminderMultiplier <= 0 {
		return false
	}

	return time.Since(state.lastAlertTime) >= target.Interval*time.Duration(s.reminderMultiplier)
}

// send fans an alert out to the configured alerters under a bounded context so
// that a slow alerter cannot stop this target from being checked again.
func (s *Scheduler) send(ctx context.Context, target domain.Target, alert domain.Alert, kind string, level slog.Level) {
	ctx, cancel := context.WithTimeout(ctx, config.AlertFanoutTimeout)
	defer cancel()

	if err := s.alerter.Send(ctx, alert); err != nil {
		slog.Error("Failed to send alert", "kind", kind, "target", target.Name, "alert_id", alert.ID, "error", err)

		return
	}

	slog.Log(ctx, level, "Sent alert", "kind", kind, "target", target.Name, "alert_id", alert.ID)
}
