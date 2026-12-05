// Package heartbeat calls an external dead man's switch, such as
// healthchecks.io, Cronitor or an Uptime Kuma push monitor, to prove that
// joghd is still running.
//
// The external service raises the alarm when the calls stop, which catches
// what joghd cannot report itself: a crash, a hung process, a dead host or a
// lost network. In continuous mode [Heartbeat.Run] calls the URL on every
// interval while the scheduler's checks still finish, and holds the call back
// when they hang; in oneshot mode [Heartbeat.Ping] calls it once at the end
// of the run. A failed call is logged and counted, never fatal.
package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"time"

	"resty.dev/v3"

	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/metrics"
	"github.com/rahacloud/joghd/internal/proxy"
)

// failPath is appended to the URL path to report a failed run, the
// healthchecks.io convention.
const failPath = "fail"

// Heartbeat calls the configured URL and records the outcome.
type Heartbeat struct {
	client   *resty.Client
	recorder metrics.Recorder

	url     string
	failURL string
	// label names the URL in logs without its secret: the token of a dead
	// man's switch is in the path or the query, so only the scheme and the
	// host are shown.
	label    string
	method   string
	interval time.Duration
}

// New builds a heartbeat from a validated, enabled configuration. userAgent
// is sent with every call.
func New(cfg config.HeartbeatConfig, userAgent string, rec metrics.Recorder) (*Heartbeat, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("heartbeat url: %w", withoutURL(err))
	}

	failURL := u.String()
	if cfg.FailSuffix {
		failURL = u.JoinPath(failPath).String()
	}

	client := resty.New().
		SetTimeout(cfg.Timeout).
		SetHeader("User-Agent", userAgent)
	proxy.Apply(client, cfg.Proxy)

	return &Heartbeat{
		client:   client,
		recorder: rec,
		url:      u.String(),
		failURL:  failURL,
		label:    u.Scheme + "://" + u.Host + "/...",
		method:   cfg.Method,
		interval: cfg.Interval,
	}, nil
}

// Run calls the URL at once and then on every interval until ctx is
// cancelled. Before each call it asks alive, when not nil, whether the work
// the heartbeat vouches for still moves; on an error it skips the call, so
// the external service raises the alarm for a hung process too.
func (h *Heartbeat) Run(ctx context.Context, alive func() error) {
	ticker := time.NewTicker(h.interval)
	defer ticker.Stop()

	for {
		if err := checkAlive(alive); err != nil {
			slog.Error("Heartbeat withheld", "error", err)
		} else {
			_ = h.Ping(ctx, false)
		}

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func checkAlive(alive func() error) error {
	if alive == nil {
		return nil
	}

	return alive()
}

// Ping calls the URL once, or its "/fail" form when failed is true and
// fail_suffix is set. The outcome is logged and recorded and the error is
// returned; a call cut short by the cancellation of ctx is neither, since
// that is a shutdown and not a failure.
func (h *Heartbeat) Ping(ctx context.Context, failed bool) error {
	target := h.url
	if failed {
		target = h.failURL
	}

	err := h.call(ctx, target)
	if err != nil && ctx.Err() != nil {
		return err
	}

	h.recorder.ObserveHeartbeat(err)

	if err != nil {
		slog.Error("Heartbeat failed", "url", h.label, "error", err)

		return err
	}

	slog.Debug("Heartbeat sent", "url", h.label, "failed", failed)

	return nil
}

// Close releases the idle connections of the heartbeat's client.
func (h *Heartbeat) Close() error {
	return h.client.Close()
}

func (h *Heartbeat) call(ctx context.Context, target string) error {
	resp, err := h.client.R().SetContext(ctx).Execute(h.method, target)
	if err != nil {
		return fmt.Errorf("calling the heartbeat url: %w", withoutURL(err))
	}

	// Only the status code is of interest, and resty leaves the body open
	// when it has nowhere to decode it.
	if resp.Body != nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	if !resp.IsStatusSuccess() {
		return fmt.Errorf("heartbeat url answered with status %d", resp.StatusCode())
	}

	return nil
}

// withoutURL drops the URL that a *url.Error carries, since the heartbeat URL
// holds a secret, and keeps the cause.
func withoutURL(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}

	return err
}
