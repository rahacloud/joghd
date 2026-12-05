package report

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/domain"
)

// reportRecorder is an alerter that keeps the reports it is sent.
type reportRecorder struct {
	mu       sync.Mutex
	reports  []domain.Report
	deadline bool
	err      error
}

func (r *reportRecorder) Send(context.Context, domain.Alert) error { return nil }

func (r *reportRecorder) SendReport(ctx context.Context, report domain.Report) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	_, r.deadline = ctx.Deadline()
	r.reports = append(r.reports, report)

	return r.err
}

func (r *reportRecorder) Name() string { return "recorder" }

func (r *reportRecorder) sent() []domain.Report {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]domain.Report(nil), r.reports...)
}

// run starts the runner and returns a function that stops it and waits.
func run(t *testing.T, runner *Runner) func() {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() {
		runner.Run(ctx)
		close(done)
	}()

	return func() {
		cancel()
		<-done
	}
}

func TestNewRunnerRejectsInvalidReports(t *testing.T) {
	tests := []config.ReportConfig{
		{Name: "bad schedule", Schedule: "every day"},
		{Name: "bad zone", Schedule: "@daily", TimeZone: "Mars/Olympus"},
	}

	for _, cfg := range tests {
		if _, err := NewRunner([]config.ReportConfig{cfg}, nil, nil, time.Now); err == nil {
			t.Errorf("NewRunner(%s) succeeded, want an error", cfg.Name)
		}
	}
}

func TestRunnerSendsOnSchedule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := NewStore([]domain.Target{api}, []string{"hourly"}, time.Now)
		alt := &reportRecorder{}

		runner, err := NewRunner([]config.ReportConfig{
			{Name: "hourly", Schedule: "0 * * * *", TimeZone: "UTC", Include: domain.ReportIncludeFull},
		}, store, alt, time.Now)
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		if runner.Len() != 1 {
			t.Fatalf("Len = %d, want 1", runner.Len())
		}

		// The bubble's clock starts at midnight UTC. Starting at 00:30
		// puts the reports at 01:00 and 02:00, half an hour after each
		// recorded check.
		synctest.Sleep(30 * time.Minute)
		stop := run(t, runner)

		store.Record(check(api, false))
		synctest.Sleep(time.Hour)
		store.Record(check(api, true))
		synctest.Sleep(time.Hour)
		stop()

		sent := alt.sent()
		if len(sent) != 2 {
			t.Fatalf("sent %d reports, want 2", len(sent))
		}

		for i, r := range sent {
			if r.Name != "hourly" || r.Include != domain.ReportIncludeFull || r.ID.String() == "" {
				t.Errorf("report[%d] = %+v, want the configured name and level with an ID", i, r)
			}
			if r.Timestamp.Minute() != 0 || r.Timestamp.Second() != 0 {
				t.Errorf("report[%d] sent at %s, want on the hour", i, r.Timestamp)
			}
		}

		if !sent[0].SinceStart || sent[1].SinceStart {
			t.Errorf("SinceStart = %v, %v; want only the first report to cover the time since the start",
				sent[0].SinceStart, sent[1].SinceStart)
		}
		if got := sent[0].Targets[0]; got.Checks != 1 || got.Failures != 1 {
			t.Errorf("first report: %d checks, %d failures; want 1, 1", got.Checks, got.Failures)
		}
		if got := sent[1].Targets[0]; got.Checks != 1 || got.Failures != 0 {
			t.Errorf("second report: %d checks, %d failures; want 1, 0 after the reset", got.Checks, got.Failures)
		}
		if !alt.deadline {
			t.Error("the report was sent with a context that has no deadline")
		}
	})
}

// A daily report in Madrid stays at 08:00 local time through the change to
// summer time on 2000-03-26, so its gap in UTC shrinks to 23 hours once.
func TestRunnerFollowsTheZoneAcrossDaylightSaving(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		madrid, err := time.LoadLocation("Europe/Madrid")
		if err != nil {
			t.Fatalf("loading zone: %v", err)
		}

		// The bubble starts at 2000-01-01 00:00 UTC; move to just before
		// the change.
		synctest.Sleep(time.Until(time.Date(2000, 3, 24, 0, 0, 0, 0, time.UTC)))

		alt := &reportRecorder{}

		runner, err := NewRunner([]config.ReportConfig{
			{Name: "morning", Schedule: "0 8 * * *", TimeZone: "Europe/Madrid", Include: domain.ReportIncludeNone},
		}, NewStore(nil, []string{"morning"}, time.Now), alt, time.Now)
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		stop := run(t, runner)
		synctest.Sleep(5 * 24 * time.Hour)
		stop()

		sent := alt.sent()
		if len(sent) != 5 {
			t.Fatalf("sent %d reports, want 5", len(sent))
		}

		for i, r := range sent {
			if r.Timestamp.Location().String() != madrid.String() || r.Timestamp.Hour() != 8 || r.Timestamp.Minute() != 0 {
				t.Errorf("report[%d] at %s, want 08:00 in Madrid", i, r.Timestamp)
			}
		}

		gaps := []time.Duration{24 * time.Hour, 23 * time.Hour, 24 * time.Hour, 24 * time.Hour}
		for i, want := range gaps {
			if got := sent[i+1].Timestamp.Sub(sent[i].Timestamp); got != want {
				t.Errorf("gap %d = %s, want %s", i, got, want)
			}
		}
	})
}

// A host that boots with its clock an hour slow and has it corrected by NTP
// ten minutes later still sends the 08:00 report at 08:00 on the corrected
// clock, not an hour late; and a clock stepped back does not send it early.
func TestRunnerFollowsTheWallClock(t *testing.T) {
	tests := []struct {
		name   string
		before time.Duration
		after  time.Duration
	}{
		{name: "clock stepped forward", before: -time.Hour},
		{name: "clock stepped back", before: time.Hour},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var offset atomic.Int64
				offset.Store(int64(tc.before))

				now := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }

				alt := &reportRecorder{}

				runner, err := NewRunner([]config.ReportConfig{
					{Name: "morning", Schedule: "0 8 * * *", TimeZone: "UTC", Include: domain.ReportIncludeNone},
				}, NewStore(nil, []string{"morning"}, time.Now), alt, now)
				if err != nil {
					t.Fatalf("NewRunner: %v", err)
				}

				// The bubble starts at 2000-01-01 00:00 UTC, the true time.
				stop := run(t, runner)
				synctest.Sleep(10 * time.Minute)
				offset.Store(int64(tc.after))

				synctest.Sleep(8*time.Hour - 10*time.Minute - time.Second)
				if got := len(alt.sent()); got != 0 {
					t.Errorf("sent %d reports before 08:00, want none", got)
				}

				synctest.Sleep(time.Minute)
				if got := len(alt.sent()); got != 1 {
					t.Errorf("sent %d reports by 08:00:59, want 1", got)
				}

				stop()
			})
		})
	}
}

func TestRunnerSurvivesAlerterErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		alt := &reportRecorder{err: errors.New("smtp is down")}

		runner, err := NewRunner([]config.ReportConfig{{Name: "hourly", Schedule: "@hourly", TimeZone: "UTC"}},
			NewStore(nil, []string{"hourly"}, time.Now), alt, time.Now)
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		stop := run(t, runner)
		synctest.Sleep(3*time.Hour + time.Minute)
		stop()

		if got := len(alt.sent()); got != 3 {
			t.Errorf("tried %d reports, want 3 despite every send failing", got)
		}
	})
}

func TestRunnerStopsWithoutReports(t *testing.T) {
	runner, err := NewRunner(nil, nil, nil, time.Now)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// Nothing to wait for: Run returns at once.
	runner.Run(t.Context())
}
