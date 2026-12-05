// Package report sends scheduled status reports on every target.
//
// [Store] is the shared view of the targets: each target loop of the
// scheduler records its checks into it, and each report takes a snapshot of
// it, which also starts that report's next period. [Runner] fires every
// configured report on its cron schedule and fans it out through the
// alerters. Counters live in memory only, so the first report after a start
// covers the time since the start and says so.
package report

import (
	"sync"
	"time"

	"github.com/rahacloud/joghd/internal/domain"
)

// targetEntry is the latest known state of one target.
type targetEntry struct {
	target    domain.Target
	status    domain.HealthStatus
	latency   time.Duration
	lastCheck time.Time

	// outageStart is the time of the first failed check of the outage in
	// progress, or zero while the target is up.
	outageStart time.Time
}

// counters accumulate one target's checks over one report's period.
type counters struct {
	checks        int
	failures      int
	lastFailure   time.Time
	longestOutage time.Duration
}

// period is the time one report covers, from its previous snapshot or the
// start of the store, with a set of counters per target.
type period struct {
	since      time.Time
	sinceStart bool
	counters   map[string]*counters
}

// Store keeps the state of every target and the counters of every report's
// period. It is safe for concurrent use: every target loop records into it
// while reports read from it.
type Store struct {
	mu      sync.Mutex
	now     func() time.Time
	order   []string
	targets map[string]*targetEntry
	periods map[string]*period
}

// NewStore creates a store for targets with one period for each named report,
// all starting now.
func NewStore(targets []domain.Target, reports []string, now func() time.Time) *Store {
	s := &Store{
		now:     now,
		order:   make([]string, 0, len(targets)),
		targets: make(map[string]*targetEntry, len(targets)),
		periods: make(map[string]*period, len(reports)),
	}

	for _, t := range targets {
		s.order = append(s.order, t.Name)
		s.targets[t.Name] = &targetEntry{target: t}
	}

	start := now()
	for _, name := range reports {
		s.periods[name] = s.newPeriod(start, true)
	}

	return s
}

func (s *Store) newPeriod(since time.Time, sinceStart bool) *period {
	p := &period{since: since, sinceStart: sinceStart, counters: make(map[string]*counters, len(s.order))}
	for _, name := range s.order {
		p.counters[name] = &counters{}
	}

	return p
}

// Record stores the outcome of one check of a target the store was created
// with; a check of any other target is ignored.
func (s *Store) Record(result domain.CheckResult) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entry, ok := s.targets[result.Target.Name]
	if !ok {
		return
	}

	now := s.now()

	entry.latency = result.Latency
	entry.lastCheck = now

	if !result.Success {
		entry.status = domain.StatusUnhealthy
		if entry.outageStart.IsZero() {
			entry.outageStart = now
		}
	}

	for _, p := range s.periods {
		c := p.counters[entry.target.Name]
		c.checks++

		if !result.Success {
			c.failures++
			c.lastFailure = now

			continue
		}

		// A recovery ends the outage; only its part inside the period counts.
		if !entry.outageStart.IsZero() {
			c.longestOutage = max(c.longestOutage, now.Sub(later(entry.outageStart, p.since)))
		}
	}

	if result.Success {
		entry.status = domain.StatusHealthy
		entry.outageStart = time.Time{}
	}
}

// Snapshot returns the state of every target with the counters of the named
// report's period, and starts that report's next period. A report the store
// was not created with gets an empty period that starts now. The report's ID,
// name, include level and zone are left to the caller.
func (s *Store) Snapshot(report string) domain.Report {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()

	p, ok := s.periods[report]
	if !ok {
		p = s.newPeriod(now, false)
	}

	out := domain.Report{
		Since:      p.since,
		Timestamp:  now,
		SinceStart: p.sinceStart,
		Targets:    make([]domain.TargetStatus, 0, len(s.order)),
	}

	for _, name := range s.order {
		entry, c := s.targets[name], p.counters[name]

		longest := c.longestOutage
		// An outage still in progress counts up to now.
		if !entry.outageStart.IsZero() {
			longest = max(longest, now.Sub(later(entry.outageStart, p.since)))
		}

		out.Targets = append(out.Targets, domain.TargetStatus{
			Target:        entry.target,
			Status:        entry.status,
			Latency:       entry.latency,
			LastCheck:     entry.lastCheck,
			Checks:        c.checks,
			Failures:      c.failures,
			LastFailure:   c.lastFailure,
			LongestOutage: longest,
		})
	}

	s.periods[report] = s.newPeriod(now, false)

	return out
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}

	return b
}
