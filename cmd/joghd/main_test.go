package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/rahacloud/joghd/internal/alerter"
	"github.com/rahacloud/joghd/internal/checker"
	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/domain"
	"github.com/rahacloud/joghd/internal/metrics"
	"github.com/rahacloud/joghd/internal/report"
	"github.com/rahacloud/joghd/internal/scheduler"
)

// stubChecker reports a fixed outcome for every target.
type stubChecker struct {
	success bool
	checks  atomic.Int64
}

func (s *stubChecker) Check(_ context.Context, target domain.Target) domain.CheckResult {
	s.checks.Add(1)

	result := domain.CheckResult{Target: target, Success: s.success, Attempts: 1, Timestamp: time.Now()}
	if s.success {
		result.ActualStatus = target.ExpectedStatus
	} else {
		result.ActualStatus = 500
		result.Error = errors.New("status mismatch")
	}

	return result
}

func (s *stubChecker) CheckAll(ctx context.Context, targets []domain.Target) []domain.CheckResult {
	results := make([]domain.CheckResult, len(targets))
	for i, t := range targets {
		results[i] = s.Check(ctx, t)
	}

	return results
}

// stubAlerter records the alerts and reports it was asked to send.
type stubAlerter struct {
	mu       sync.Mutex
	sent     []domain.Alert
	reports  []domain.Report
	err      error
	deadline bool
}

func (s *stubAlerter) Send(ctx context.Context, alert domain.Alert) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, s.deadline = ctx.Deadline()
	s.sent = append(s.sent, alert)

	return s.err
}

func (s *stubAlerter) SendReport(_ context.Context, report domain.Report) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.reports = append(s.reports, report)

	return s.err
}

func (s *stubAlerter) Name() string { return "stub" }

func (s *stubAlerter) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.sent)
}

// stubShutdowner records the shutdown request issued by oneshot mode.
type stubShutdowner struct {
	called atomic.Bool

	mu   sync.Mutex
	opts []fx.ShutdownOption
}

func (s *stubShutdowner) Shutdown(opts ...fx.ShutdownOption) error {
	s.mu.Lock()
	s.opts = opts
	s.mu.Unlock()

	s.called.Store(true)

	return nil
}

// requested reports whether the shutdown asked for exit code code.
func (s *stubShutdowner) requested(code int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Contains(s.opts, fx.ExitCode(code))
}

func testTargets() []domain.Target {
	return []domain.Target{{
		Name:           "api",
		URL:            "https://api.example.com/health",
		ExpectedStatus: 200,
		Method:         "GET",
		Interval:       20 * time.Millisecond,
		Timeout:        time.Second,
	}}
}

func TestRunOneshotExitCodes(t *testing.T) {
	tests := []struct {
		name         string
		success      bool
		wantExitCode int
		wantAlerts   int
	}{
		{name: "all healthy", success: true, wantExitCode: 0, wantAlerts: 0},
		{name: "a failure", success: false, wantExitCode: 1, wantAlerts: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chk := &stubChecker{success: tc.success}
			alt := &stubAlerter{}

			got := runOneshot(t.Context(), chk, alt, testTargets())

			if got != tc.wantExitCode {
				t.Errorf("exit code = %d, want %d", got, tc.wantExitCode)
			}
			if alt.count() != tc.wantAlerts {
				t.Errorf("sent %d alerts, want %d", alt.count(), tc.wantAlerts)
			}
		})
	}
}

// A failing alerter must not change the exit code: the health check result is
// what the caller acts on.
func TestRunOneshotIgnoresAlerterFailure(t *testing.T) {
	chk := &stubChecker{success: false}
	alt := &stubAlerter{err: errors.New("telegram is down")}

	if got := runOneshot(t.Context(), chk, alt, testTargets()); got != 1 {
		t.Errorf("exit code = %d, want 1", got)
	}
}

func TestRunOneshotBoundsAlertSends(t *testing.T) {
	chk := &stubChecker{success: false}
	alt := &stubAlerter{}

	runOneshot(t.Context(), chk, alt, testTargets())

	if !alt.deadline {
		t.Error("alert was sent with a context that has no deadline")
	}
}

func TestProvideAlerter(t *testing.T) {
	tests := []struct {
		name      string
		alerters  map[string]config.AlerterConfig
		wantErr   bool
		wantNames []string
	}{
		{
			name:     "no alerters configured",
			alerters: map[string]config.AlerterConfig{},
		},
		{
			name: "disabled alerters are skipped",
			alerters: map[string]config.AlerterConfig{
				"raha": {Type: config.AlerterTypeTelegram, Enabled: false},
			},
		},
		{
			name: "telegram and mattermost are both built",
			alerters: map[string]config.AlerterConfig{
				"raha": {Type: config.AlerterTypeTelegram, Enabled: true, BotToken: "t", ChatID: "-100", Timeout: time.Second},
				"team": {Type: config.AlerterTypeMattermost, Enabled: true, WebhookURL: "https://mm.example.com/hooks/x", Timeout: time.Second},
			},
			wantNames: []string{"telegram:raha", "mattermost:team"},
		},
		{
			name: "smtp is built",
			alerters: map[string]config.AlerterConfig{
				"mail": {
					Type: config.AlerterTypeSMTP, Enabled: true, Host: "smtp.example.com", Port: 587, TLS: "starttls",
					From: "joghd@example.com", To: []string{"ops@example.com"}, Timeout: time.Second,
				},
			},
			wantNames: []string{"smtp:mail"},
		},
		{
			name: "unsupported type is rejected",
			alerters: map[string]config.AlerterConfig{
				"raha": {Type: "carrier-pigeon", Enabled: true},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := provideAlerter(tc.alerters, nil, metrics.Nop{})

			if tc.wantErr {
				if err == nil {
					t.Fatal("expected an error, got nil")
				}

				return
			}
			if err != nil {
				t.Fatalf("provideAlerter: %v", err)
			}

			name := got.Name()
			for _, want := range tc.wantNames {
				if !strings.Contains(name, want) {
					t.Errorf("composite name = %q, want it to include %q", name, want)
				}
			}
		})
	}
}

func TestProvideLoggerLevels(t *testing.T) {
	tests := []struct {
		level      string
		wantDebug  bool
		wantErrors bool
	}{
		{level: "debug", wantDebug: true, wantErrors: true},
		{level: "info", wantDebug: false, wantErrors: true},
		{level: "error", wantDebug: false, wantErrors: true},
	}

	for _, tc := range tests {
		t.Run(tc.level, func(t *testing.T) {
			logger, err := provideLogger(fxtest.NewLifecycle(t),
				config.LogConfig{Level: tc.level, Format: "text", Output: []string{"stderr"}}, config.AppConfig{})
			if err != nil {
				t.Fatalf("provideLogger: %v", err)
			}

			if got := logger.Enabled(t.Context(), slog.LevelDebug); got != tc.wantDebug {
				t.Errorf("debug enabled = %v, want %v", got, tc.wantDebug)
			}
			if got := logger.Enabled(t.Context(), slog.LevelError); got != tc.wantErrors {
				t.Errorf("error enabled = %v, want %v", got, tc.wantErrors)
			}
		})
	}
}

// A file output is created at startup, written to while the application
// runs, and closed when it stops.
func TestProvideLoggerFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "joghd.log")
	lc := fxtest.NewLifecycle(t)

	logger, err := provideLogger(lc,
		config.LogConfig{Level: "info", Format: "json", Output: []string{path}}, config.AppConfig{LogLevel: "info"})
	if err != nil {
		t.Fatalf("provideLogger: %v", err)
	}

	lc.RequireStart()
	logger.Info("Joghd starting")
	lc.RequireStop()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the log file: %v", err)
	}

	for _, want := range []string{"app.log_level is deprecated", `"msg":"Joghd starting"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("log file %q lacks %q", b, want)
		}
	}
}

func TestProvideLoggerFailsOnUnopenableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "joghd.log")

	_, err := provideLogger(fxtest.NewLifecycle(t),
		config.LogConfig{Level: "info", Format: "text", Output: []string{path}}, config.AppConfig{})
	if err == nil {
		t.Fatal("expected an error for a file in a missing directory, got nil")
	}
	if !strings.Contains(err.Error(), "log.output") || !strings.Contains(err.Error(), path) {
		t.Errorf("error %q should name log.output and the path", err)
	}
}

func TestRegisterRunnerRejectsUnknownMode(t *testing.T) {
	err := registerRunner(fxtest.NewLifecycle(t), &stubShutdowner{},
		config.AppConfig{Mode: "sometimes"}, &stubChecker{}, &stubAlerter{}, testTargets(), nil, nil)

	if err == nil {
		t.Fatal("expected an error for an unknown mode, got nil")
	}
}

func TestRegisterRunnerOneshotShutsDown(t *testing.T) {
	lc := fxtest.NewLifecycle(t)
	shutdowner := &stubShutdowner{}
	chk := &stubChecker{success: true}

	if err := registerRunner(lc, shutdowner, config.AppConfig{Mode: config.ModeOneshot},
		chk, &stubAlerter{}, testTargets(), nil, nil); err != nil {
		t.Fatalf("registerRunner: %v", err)
	}

	lc.RequireStart()
	defer lc.RequireStop()

	waitFor(t, func() bool { return shutdowner.called.Load() }, "oneshot did not request shutdown")
}

func TestRegisterRunnerContinuousRunsAndStops(t *testing.T) {
	lc := fxtest.NewLifecycle(t)
	chk := &stubChecker{success: true}
	alt := &stubAlerter{}
	sched := scheduler.New(chk, alt, metrics.Nop{}, provideReportStore(testTargets(), nil), testTargets(), config.AppConfig{})

	if err := registerRunner(lc, &stubShutdowner{}, config.AppConfig{Mode: config.ModeContinuous},
		chk, alt, testTargets(), sched, nil); err != nil {
		t.Fatalf("registerRunner: %v", err)
	}

	lc.RequireStart()
	waitFor(t, func() bool { return chk.checks.Load() >= 2 }, "the scheduler did not keep checking")

	// Stopping must cancel the scheduler's context rather than leaving it
	// running in the background.
	lc.RequireStop()

	settled := chk.checks.Load()
	time.Sleep(100 * time.Millisecond)

	if after := chk.checks.Load(); after > settled+1 {
		t.Errorf("checks went from %d to %d after stop; the loop was not cancelled", settled, after)
	}
}

func TestProvideHTTPClientClosesOnStop(t *testing.T) {
	lc := fxtest.NewLifecycle(t)

	client := provideHTTPClient(lc, config.HTTPConfig{Timeout: time.Second, UserAgent: "Joghd/test"})
	if client == nil {
		t.Fatal("provideHTTPClient returned nil")
	}

	lc.RequireStart()
	// RequireStop fails the test if the OnStop hook returns an error.
	lc.RequireStop()
}

func TestProvideChecker(t *testing.T) {
	c := provideChecker(&stubHTTPClient{}, config.DefaultRetry(), config.AppConfig{Concurrency: 2})
	if c == nil {
		t.Fatal("provideChecker returned nil")
	}

	results := c.CheckAll(t.Context(), testTargets())
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
}

// stubHTTPClient satisfies checker.HTTPClient without touching the network.
type stubHTTPClient struct{}

func (stubHTTPClient) Execute(_ context.Context, _ checker.Request) (checker.Response, error) {
	return checker.Response{StatusCode: 200, Latency: time.Millisecond}, nil
}

var _ checker.HTTPClient = stubHTTPClient{}
var _ alerter.Alerter = (*stubAlerter)(nil)
var _ checker.Checker = (*stubChecker)(nil)

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}

		time.Sleep(5 * time.Millisecond)
	}

	t.Fatal(msg)
}

func newReportRunner(t *testing.T, alt alerter.Alerter) *report.Runner {
	t.Helper()

	reports := []config.ReportConfig{{Name: "minutely", Schedule: "* * * * *", TimeZone: "UTC", Include: domain.ReportIncludeNone}}

	runner, err := provideReportRunner(reports, provideReportStore(testTargets(), reports), alt)
	if err != nil {
		t.Fatalf("provideReportRunner: %v", err)
	}

	return runner
}

func TestRegisterReportsContinuousSends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lc := fxtest.NewLifecycle(t)
		alt := &stubAlerter{}

		registerReports(lc, config.AppConfig{Mode: config.ModeContinuous}, nil, nil, newReportRunner(t, alt))

		lc.RequireStart()
		synctest.Sleep(90 * time.Second)
		lc.RequireStop()
		synctest.Wait()

		alt.mu.Lock()
		defer alt.mu.Unlock()

		if len(alt.reports) != 1 || alt.reports[0].Name != "minutely" {
			t.Errorf("sent %d reports, want the one due in the first minute", len(alt.reports))
		}
	})
}

func TestRegisterReportsSkipsOneshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lc := fxtest.NewLifecycle(t)
		alt := &stubAlerter{}

		registerReports(lc, config.AppConfig{Mode: config.ModeOneshot}, nil, nil, newReportRunner(t, alt))

		lc.RequireStart()
		synctest.Sleep(5 * time.Minute)
		lc.RequireStop()

		alt.mu.Lock()
		defer alt.mu.Unlock()

		if len(alt.reports) != 0 {
			t.Errorf("sent %d reports in oneshot mode, want none", len(alt.reports))
		}
	})
}

// A report whose alerters are all disabled or take no reports passes
// validation; the start says that it will go nowhere.
func TestRegisterReportsWarnsAboutUnreachableReports(t *testing.T) {
	var logs bytes.Buffer

	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	reports := []config.ReportConfig{
		{Name: "daily", Alerters: []string{"oncall_email"}},
		{Name: "hourly"},
		{Name: "weekly", Alerters: []string{"chat"}},
	}
	alerters := map[string]config.AlerterConfig{
		"oncall_email": {Enabled: false},
		"chat":         {Enabled: true},
	}

	registerReports(fxtest.NewLifecycle(t), config.AppConfig{Mode: config.ModeContinuous}, reports, alerters,
		newReportRunner(t, &stubAlerter{}))

	out := logs.String()

	for _, want := range []string{
		`msg="Report names a disabled alerter" report=daily alerter=oncall_email`,
		`msg="No enabled alerter receives this report; it will not be sent" report=daily`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("logs do not contain %q:\n%s", want, out)
		}
	}

	for _, quiet := range []string{"report=hourly", "report=weekly"} {
		if strings.Contains(out, quiet) {
			t.Errorf("logs warn about %s, which reaches an enabled alerter:\n%s", quiet, out)
		}
	}
}

// The alerters a report names receive it; the others do not, whatever their
// kinds say. provideAlerter is checked end to end through its composite.
func TestProvideAlerterRoutesReports(t *testing.T) {
	var hits sync.Map

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count, _ := hits.LoadOrStore(r.URL.Path, new(atomic.Int64))
		count.(*atomic.Int64).Add(1)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	mattermost := func(path string, kinds ...domain.Kind) config.AlerterConfig {
		return config.AlerterConfig{
			Type: config.AlerterTypeMattermost, Enabled: true, WebhookURL: srv.URL + path, Timeout: time.Second,
			Proxy: "direct", Kinds: kinds,
		}
	}

	alerters := map[string]config.AlerterConfig{
		"named":     mattermost("/named"),
		"unnamed":   mattermost("/unnamed"),
		"no_report": mattermost("/no-report", domain.KindFailure),
	}
	reports := []config.ReportConfig{
		{Name: "daily", Alerters: []string{"named", "no_report"}},
		{Name: "weekly"},
	}

	alt, err := provideAlerter(alerters, reports, metrics.Nop{})
	if err != nil {
		t.Fatalf("provideAlerter: %v", err)
	}

	for _, name := range []string{"daily", "weekly"} {
		if err := alt.SendReport(t.Context(), domain.Report{Name: name, Timestamp: time.Now(), Since: time.Now()}); err != nil {
			t.Fatalf("SendReport(%s): %v", name, err)
		}
	}

	want := map[string]int64{"/named": 2, "/unnamed": 1, "/no-report": 0}
	for path, n := range want {
		var got int64
		if count, ok := hits.Load(path); ok {
			got = count.(*atomic.Int64).Load()
		}

		if got != n {
			t.Errorf("%s received %d reports, want %d", path, got, n)
		}
	}
}
