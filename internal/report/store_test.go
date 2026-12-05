package report

import (
	"sync"
	"testing"
	"time"

	"github.com/rahacloud/joghd/internal/domain"
)

// clock is a settable time source.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *clock {
	return &clock{now: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

var (
	api = domain.Target{Name: "api", Company: "Acme"}
	db  = domain.Target{Name: "db", Company: "Globex"}
)

func check(target domain.Target, ok bool) domain.CheckResult {
	return domain.CheckResult{Target: target, Success: ok, Latency: 50 * time.Millisecond}
}

func TestStoreSnapshotCountsAndResets(t *testing.T) {
	c := newClock()
	start := c.Now()
	s := NewStore([]domain.Target{api, db}, []string{"daily"}, c.Now)

	s.Record(check(api, true))
	c.advance(time.Minute)
	s.Record(check(api, false))
	failedAt := c.Now()
	c.advance(time.Minute)
	s.Record(check(api, true))

	c.advance(time.Hour)
	first := s.Snapshot("daily")

	if !first.SinceStart || !first.Since.Equal(start) || !first.Timestamp.Equal(c.Now()) {
		t.Errorf("first period = %s → %s (since start %v), want %s → %s since the start",
			first.Since, first.Timestamp, first.SinceStart, start, c.Now())
	}

	// Targets keep the order of the configuration.
	if len(first.Targets) != 2 || first.Targets[0].Target.Name != "api" || first.Targets[1].Target.Name != "db" {
		t.Fatalf("targets = %v, want api then db", first.Targets)
	}

	got := first.Targets[0]
	if got.Status != domain.StatusHealthy || got.Checks != 3 || got.Failures != 1 ||
		!got.LastFailure.Equal(failedAt) || got.LongestOutage != time.Minute || got.Latency != 50*time.Millisecond {
		t.Errorf("api = %+v, want healthy, 3 checks, 1 failure at %s, a 1m outage", got, failedAt)
	}

	if unchecked := first.Targets[1]; unchecked.Status != domain.StatusUnknown || unchecked.Checks != 0 {
		t.Errorf("db = %+v, want unknown and no checks", unchecked)
	}

	c.advance(time.Hour)
	second := s.Snapshot("daily")

	if second.SinceStart || !second.Since.Equal(first.Timestamp) {
		t.Errorf("second period starts %s (since start %v), want %s", second.Since, second.SinceStart, first.Timestamp)
	}

	got = second.Targets[0]
	if got.Status != domain.StatusHealthy || got.Checks != 0 || got.Failures != 0 || !got.LastFailure.IsZero() || got.LongestOutage != 0 {
		t.Errorf("api after reset = %+v, want the state kept and the counters at zero", got)
	}
}

// An outage still in progress counts up to the report, and only from the start
// of the period it reaches into.
func TestStoreOngoingOutage(t *testing.T) {
	c := newClock()
	s := NewStore([]domain.Target{db}, []string{"daily"}, c.Now)

	s.Record(check(db, false))
	c.advance(2 * time.Hour)

	if got := s.Snapshot("daily").Targets[0]; got.Status != domain.StatusUnhealthy || got.LongestOutage != 2*time.Hour {
		t.Errorf("first report: %+v, want down for 2h", got)
	}

	c.advance(30 * time.Minute)
	s.Record(check(db, false))
	c.advance(30 * time.Minute)
	s.Record(check(db, true))
	c.advance(time.Hour)

	got := s.Snapshot("daily").Targets[0]
	if got.LongestOutage != time.Hour {
		t.Errorf("second report: longest outage %s, want the 1h of the outage inside the period", got.LongestOutage)
	}
	if got.Status != domain.StatusHealthy || got.Checks != 2 || got.Failures != 1 {
		t.Errorf("second report: %+v, want healthy after 2 checks with 1 failure", got)
	}
}

// Each report has a period of its own: a daily report must not empty the
// counters of a weekly one.
func TestStorePeriodsAreIndependent(t *testing.T) {
	c := newClock()
	s := NewStore([]domain.Target{api}, []string{"daily", "weekly"}, c.Now)

	s.Record(check(api, false))
	c.advance(time.Hour)
	_ = s.Snapshot("daily")
	s.Record(check(api, true))
	c.advance(time.Hour)

	daily := s.Snapshot("daily").Targets[0]
	weekly := s.Snapshot("weekly").Targets[0]

	if daily.Checks != 1 || daily.Failures != 0 {
		t.Errorf("daily = %d checks, %d failures; want 1, 0", daily.Checks, daily.Failures)
	}
	if weekly.Checks != 2 || weekly.Failures != 1 || weekly.LongestOutage != time.Hour {
		t.Errorf("weekly = %d checks, %d failures, %s outage; want 2, 1, 1h", weekly.Checks, weekly.Failures, weekly.LongestOutage)
	}
}

func TestStoreIgnoresUnknownTargetsAndReports(t *testing.T) {
	c := newClock()
	s := NewStore([]domain.Target{api}, []string{"daily"}, c.Now)

	s.Record(check(db, false))

	r := s.Snapshot("daily")
	if len(r.Targets) != 1 || r.Targets[0].Checks != 0 {
		t.Errorf("targets = %+v, want only api, unchecked", r.Targets)
	}

	other := s.Snapshot("unknown")
	if other.SinceStart || !other.Since.Equal(c.Now()) || len(other.Targets) != 1 {
		t.Errorf("unknown report = %+v, want an empty period starting now", other)
	}
}

// Every target loop records concurrently with the reports; run with -race.
func TestStoreIsSafeForConcurrentUse(t *testing.T) {
	s := NewStore([]domain.Target{api, db}, []string{"daily"}, time.Now)

	var wg sync.WaitGroup

	for _, target := range []domain.Target{api, db} {
		wg.Go(func() {
			for i := range 100 {
				s.Record(check(target, i%3 != 0))
			}
		})
	}

	wg.Go(func() {
		for range 10 {
			_ = s.Snapshot("daily")
		}
	})

	wg.Wait()
}
