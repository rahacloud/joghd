package main

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"go.uber.org/fx/fxtest"

	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/heartbeat"
	"github.com/rahacloud/joghd/internal/metrics"
	"github.com/rahacloud/joghd/internal/scheduler"
)

// pingServer is a fake dead man's switch that records the paths it was
// called on and answers with status, or 200 when status is zero.
type pingServer struct {
	status int

	mu    sync.Mutex
	paths []string
}

func (p *pingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.paths = append(p.paths, r.URL.Path)

	status := p.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
}

func (p *pingServer) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]string(nil), p.paths...)
}

func newTestHeartbeat(t *testing.T, url string, failSuffix bool) *heartbeat.Heartbeat {
	t.Helper()

	hb, err := provideHeartbeat(fxtest.NewLifecycle(t), config.HeartbeatConfig{
		URL: url, Interval: time.Hour, Method: http.MethodGet, Proxy: "direct", Timeout: time.Second, FailSuffix: failSuffix,
	}, config.HTTPConfig{UserAgent: "Joghd/test"}, metrics.Nop{})
	if err != nil {
		t.Fatalf("provideHeartbeat: %v", err)
	}

	return hb
}

func TestProvideHeartbeatDisabledWithoutURL(t *testing.T) {
	hb, err := provideHeartbeat(fxtest.NewLifecycle(t), config.HeartbeatConfig{}, config.HTTPConfig{}, metrics.Nop{})
	if err != nil {
		t.Fatalf("provideHeartbeat: %v", err)
	}
	if hb != nil {
		t.Error("provideHeartbeat returned a heartbeat without a url, want nil")
	}
}

// A oneshot run calls the heartbeat once at its end, on the "/fail" path when
// a target failed. The exit code follows the checks alone: a heartbeat that
// fails or cannot reach its service changes nothing.
func TestRegisterRunnerOneshotPingsHeartbeat(t *testing.T) {
	tests := []struct {
		name       string
		success    bool
		failSuffix bool
		pingStatus int
		closed     bool
		wantPaths  []string
		wantExit   int
	}{
		{name: "healthy", success: true, failSuffix: true, wantPaths: []string{"/ping/abc"}, wantExit: 0},
		{name: "failed with fail_suffix", failSuffix: true, wantPaths: []string{"/ping/abc/fail"}, wantExit: 1},
		{name: "failed without fail_suffix", wantPaths: []string{"/ping/abc"}, wantExit: 1},
		{name: "healthy, service refuses", success: true, pingStatus: http.StatusInternalServerError, wantPaths: []string{"/ping/abc"}, wantExit: 0},
		{name: "healthy, service unreachable", success: true, closed: true, wantExit: 0},
		{name: "failed, service refuses", pingStatus: http.StatusInternalServerError, wantPaths: []string{"/ping/abc"}, wantExit: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &pingServer{status: tc.pingStatus}
			srv := httptest.NewServer(svc)
			defer srv.Close()

			lc := fxtest.NewLifecycle(t)
			shutdowner := &stubShutdowner{}
			hb := newTestHeartbeat(t, srv.URL+"/ping/abc", tc.failSuffix)

			if tc.closed {
				srv.Close()
			}

			if err := registerRunner(lc, shutdowner, config.AppConfig{Mode: config.ModeOneshot},
				&stubChecker{success: tc.success}, &stubAlerter{}, testTargets(), nil, hb); err != nil {
				t.Fatalf("registerRunner: %v", err)
			}

			lc.RequireStart()
			defer lc.RequireStop()

			waitFor(t, func() bool { return shutdowner.called.Load() }, "oneshot did not request shutdown")

			if got := svc.seen(); !slices.Equal(got, tc.wantPaths) {
				t.Errorf("heartbeat calls = %v, want %v", got, tc.wantPaths)
			}
			if !shutdowner.requested(tc.wantExit) {
				t.Errorf("shutdown options = %v, want exit code %d", shutdowner.opts, tc.wantExit)
			}
		})
	}
}

// In continuous mode the first heartbeat goes out as the scheduler starts.
func TestRegisterRunnerContinuousPingsHeartbeat(t *testing.T) {
	svc := &pingServer{}
	srv := httptest.NewServer(svc)
	defer srv.Close()

	lc := fxtest.NewLifecycle(t)
	chk := &stubChecker{success: true}
	alt := &stubAlerter{}
	sched := scheduler.New(chk, alt, metrics.Nop{}, provideReportStore(testTargets(), nil), testTargets(), config.AppConfig{})
	hb := newTestHeartbeat(t, srv.URL+"/ping/abc", false)

	if err := registerRunner(lc, &stubShutdowner{}, config.AppConfig{Mode: config.ModeContinuous},
		chk, alt, testTargets(), sched, hb); err != nil {
		t.Fatalf("registerRunner: %v", err)
	}

	lc.RequireStart()
	waitFor(t, func() bool { return len(svc.seen()) >= 1 }, "the heartbeat was not called at start")
	lc.RequireStop()
}
