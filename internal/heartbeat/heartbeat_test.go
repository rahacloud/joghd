package heartbeat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/metrics"
)

// countingRecorder counts the heartbeat outcomes it is told about.
type countingRecorder struct {
	metrics.Nop

	mu       sync.Mutex
	ok, fail int
}

func (r *countingRecorder) ObserveHeartbeat(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err != nil {
		r.fail++

		return
	}

	r.ok++
}

func (r *countingRecorder) counts() (ok, fail int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.ok, r.fail
}

// request is what the fake service saw of one call.
type request struct {
	method, path, query, userAgent string
	at                             time.Time
}

// service is a fake dead man's switch that answers with a fixed status.
type service struct {
	status int

	mu       sync.Mutex
	requests []request
}

func (s *service) record(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.requests = append(s.requests, request{
		method: r.Method, path: r.URL.Path, query: r.URL.RawQuery,
		userAgent: r.Header.Get("User-Agent"), at: time.Now(),
	})
}

func (s *service) seen() []request {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]request(nil), s.requests...)
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.record(r)
	w.WriteHeader(s.status)
}

// RoundTrip answers in process, without a network, so the heartbeat runs
// inside a synctest bubble.
func (s *service) RoundTrip(r *http.Request) (*http.Response, error) {
	s.record(r)

	return &http.Response{
		StatusCode: s.status,
		Status:     http.StatusText(s.status),
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("OK")),
		Request:    r,
	}, nil
}

func newHeartbeat(t *testing.T, cfg config.HeartbeatConfig, rec metrics.Recorder) *Heartbeat {
	t.Helper()

	if cfg.Method == "" {
		cfg.Method = http.MethodGet
	}
	if cfg.Interval == 0 {
		cfg.Interval = time.Minute
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}

	hb, err := New(cfg, "Joghd/test", rec)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = hb.Close() })

	return hb
}

func TestPing(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		failSuffix bool
		failed     bool
		status     int
		wantPath   string
		wantErr    bool
	}{
		{name: "success", method: http.MethodGet, status: http.StatusOK, wantPath: "/ping/abc"},
		{name: "post", method: http.MethodPost, status: http.StatusOK, wantPath: "/ping/abc"},
		{name: "head", method: http.MethodHead, status: http.StatusOK, wantPath: "/ping/abc"},
		{name: "failed run with fail_suffix", method: http.MethodGet, failSuffix: true, failed: true, status: http.StatusOK, wantPath: "/ping/abc/fail"},
		{name: "failed run without fail_suffix", method: http.MethodGet, failed: true, status: http.StatusOK, wantPath: "/ping/abc"},
		{name: "healthy run with fail_suffix", method: http.MethodGet, failSuffix: true, status: http.StatusOK, wantPath: "/ping/abc"},
		{name: "refused", method: http.MethodGet, status: http.StatusNotFound, wantPath: "/ping/abc", wantErr: true},
		{name: "server error", method: http.MethodGet, status: http.StatusInternalServerError, wantPath: "/ping/abc", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &service{status: tc.status}
			srv := httptest.NewServer(svc)
			defer srv.Close()

			rec := &countingRecorder{}
			hb := newHeartbeat(t, config.HeartbeatConfig{
				URL: srv.URL + "/ping/abc?rid=1", Method: tc.method, FailSuffix: tc.failSuffix, Proxy: "direct",
			}, rec)

			err := hb.Ping(t.Context(), tc.failed)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Ping error = %v, want error: %v", err, tc.wantErr)
			}

			reqs := svc.seen()
			if len(reqs) != 1 {
				t.Fatalf("service saw %d calls, want 1", len(reqs))
			}
			got := reqs[0]
			if got.method != tc.method || got.path != tc.wantPath || got.query != "rid=1" || got.userAgent != "Joghd/test" {
				t.Errorf("call = %+v, want %s %s?rid=1 from Joghd/test", got, tc.method, tc.wantPath)
			}

			wantOK, wantFail := 1, 0
			if tc.wantErr {
				wantOK, wantFail = 0, 1
			}
			if ok, fail := rec.counts(); ok != wantOK || fail != wantFail {
				t.Errorf("recorded %d successes and %d failures, want %d and %d", ok, fail, wantOK, wantFail)
			}
		})
	}
}

// A service that cannot be reached is a failure, not a crash.
func TestPingUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.URL
	srv.Close()

	rec := &countingRecorder{}
	hb := newHeartbeat(t, config.HeartbeatConfig{URL: addr + "/ping", Proxy: "direct"}, rec)

	if err := hb.Ping(t.Context(), false); err == nil {
		t.Fatal("Ping to a closed server succeeded")
	}
	if ok, fail := rec.counts(); ok != 0 || fail != 1 {
		t.Errorf("recorded %d successes and %d failures, want 0 and 1", ok, fail)
	}
}

// The token of a dead man's switch is in the url's path or query, so neither
// the log nor the returned error may show it, whether the call fails on the
// network or with a status.
func TestPingKeepsTheURLSecret(t *testing.T) {
	const secret = "5f1b2c3d-secret"

	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	refusing := httptest.NewServer(&service{status: http.StatusInternalServerError})
	defer refusing.Close()

	tests := []struct {
		name string
		base string
	}{
		{name: "unreachable", base: closedURL},
		{name: "refused", base: refusing.URL},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer

			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			hb := newHeartbeat(t, config.HeartbeatConfig{
				URL: tc.base + "/ping/" + secret + "?token=" + secret, Proxy: "direct",
			}, metrics.Nop{})

			err := hb.Ping(t.Context(), false)
			if err == nil {
				t.Fatal("Ping succeeded, want an error")
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error = %q, want it without the url's token", err)
			}
			if strings.Contains(logs.String(), secret) {
				t.Errorf("log = %q, want it without the url's token", logs.String())
			}
			if !strings.Contains(logs.String(), "Heartbeat failed") {
				t.Errorf("log = %q, want the failure logged", logs.String())
			}
		})
	}
}

// A call cut short by shutdown is not a heartbeat failure.
func TestPingCancelledIsNotRecorded(t *testing.T) {
	srv := httptest.NewServer(&service{status: http.StatusOK})
	defer srv.Close()

	rec := &countingRecorder{}
	hb := newHeartbeat(t, config.HeartbeatConfig{URL: srv.URL, Proxy: "direct"}, rec)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := hb.Ping(ctx, false); !errors.Is(err, context.Canceled) {
		t.Errorf("Ping error = %v, want context.Canceled", err)
	}
	if ok, fail := rec.counts(); ok != 0 || fail != 0 {
		t.Errorf("recorded %d successes and %d failures, want nothing", ok, fail)
	}
}

func TestRunPingsOnEveryInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := &service{status: http.StatusOK}
		rec := &countingRecorder{}
		hb := newHeartbeat(t, config.HeartbeatConfig{URL: "https://hc-ping.com/abc", Interval: time.Minute}, rec)
		hb.client.SetTransport(svc)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		start := time.Now()

		go func() {
			hb.Run(ctx, nil)
			close(done)
		}()

		time.Sleep(3*time.Minute + time.Second)
		cancel()
		<-done

		reqs := svc.seen()
		if len(reqs) != 4 {
			t.Fatalf("service saw %d calls in 3m, want 4 (one at start, one per minute)", len(reqs))
		}
		for i, r := range reqs {
			if want := time.Duration(i) * time.Minute; r.at.Sub(start) != want {
				t.Errorf("call %d at %s, want %s", i, r.at.Sub(start), want)
			}
		}
		if ok, fail := rec.counts(); ok != 4 || fail != 0 {
			t.Errorf("recorded %d successes and %d failures, want 4 and 0", ok, fail)
		}
	})
}

// A failed heartbeat does not stop the next one.
func TestRunKeepsGoingAfterFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := &service{status: http.StatusServiceUnavailable}
		rec := &countingRecorder{}
		hb := newHeartbeat(t, config.HeartbeatConfig{URL: "https://hc-ping.com/abc", Interval: 30 * time.Second}, rec)
		hb.client.SetTransport(svc)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})

		go func() {
			hb.Run(ctx, nil)
			close(done)
		}()

		time.Sleep(time.Minute + time.Second)
		cancel()
		<-done

		if ok, fail := rec.counts(); ok != 0 || fail != 3 {
			t.Errorf("recorded %d successes and %d failures, want 0 and 3", ok, fail)
		}
	})
}

// While alive reports an error the heartbeat holds its calls back, so the
// external service raises the alarm for a hung scheduler, and it resumes once
// alive is nil again. A withheld call is not a heartbeat failure.
func TestRunWithholdsWhileNotAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := &service{status: http.StatusOK}
		rec := &countingRecorder{}
		hb := newHeartbeat(t, config.HeartbeatConfig{URL: "https://hc-ping.com/abc", Interval: time.Minute}, rec)
		hb.client.SetTransport(svc)

		var mu sync.Mutex
		stuck := errors.New("no check finished in time for api")
		aliveErr := stuck

		alive := func() error {
			mu.Lock()
			defer mu.Unlock()

			return aliveErr
		}

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})

		go func() {
			hb.Run(ctx, alive)
			close(done)
		}()

		// Calls at 0, 1m and 2m are withheld.
		time.Sleep(2*time.Minute + time.Second)
		if n := len(svc.seen()); n != 0 {
			t.Errorf("service saw %d calls while not alive, want 0", n)
		}

		mu.Lock()
		aliveErr = nil
		mu.Unlock()

		// Calls at 3m and 4m go out.
		time.Sleep(2 * time.Minute)
		cancel()
		<-done

		if n := len(svc.seen()); n != 2 {
			t.Errorf("service saw %d calls after recovery, want 2", n)
		}
		if ok, fail := rec.counts(); ok != 2 || fail != 0 {
			t.Errorf("recorded %d successes and %d failures, want 2 and 0", ok, fail)
		}
	})
}

func TestNewRejectsUnparsableURL(t *testing.T) {
	if _, err := New(config.HeartbeatConfig{URL: "https://hc-ping.com/%zz"}, "Joghd/test", metrics.Nop{}); err == nil {
		t.Error("New accepted an unparsable url")
	}
}
