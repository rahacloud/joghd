// Command joghd is a URL health check and uptime monitoring service.
//
// It probes HTTP and HTTPS endpoints on a schedule, retries with exponential
// backoff before believing a failure, and pushes alerts to Telegram,
// Mattermost and email (SMTP) when a target goes down, is still down, or
// recovers. It runs either as a one-shot check that exits with a non-zero
// status (suitable for cron or a CI job) or as a long-lived monitor, which can
// also send scheduled status reports. An optional heartbeat calls an external
// dead man's switch, so a monitor that stopped does not go unnoticed.
//
// Usage:
//
//	joghd [-config path] [-mode oneshot|continuous] [-log-file path]
//	      [-log-format text|json] [-quiet] [-version]
//
// See https://github.com/rahacloud/joghd for the configuration reference.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/pterm/pterm"
	"go.uber.org/fx"
	"go.uber.org/fx/fxevent"

	"github.com/rahacloud/joghd/internal/alerter"
	"github.com/rahacloud/joghd/internal/checker"
	"github.com/rahacloud/joghd/internal/config"
	"github.com/rahacloud/joghd/internal/domain"
	"github.com/rahacloud/joghd/internal/heartbeat"
	"github.com/rahacloud/joghd/internal/logger"
	"github.com/rahacloud/joghd/internal/metrics"
	"github.com/rahacloud/joghd/internal/proxy"
	"github.com/rahacloud/joghd/internal/report"
	"github.com/rahacloud/joghd/internal/scheduler"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func printBanner() {
	owl := ` ,___,
 (o,o)
 /)_)
  """`

	pterm.DefaultCenter.Println(
		pterm.LightYellow(owl),
	)

	pterm.DefaultCenter.Println(
		pterm.Sprintf(
			"%s %s\n%s %s   %s %s",
			pterm.LightCyan("version:"), pterm.White(version),
			pterm.LightCyan("commit:"), pterm.White(commit),
			pterm.LightCyan("built:"), pterm.White(date),
		),
	)

	pterm.Println()
}

func main() {
	configPath := flag.String("config", "config.toml", "Path to configuration file")
	mode := flag.String("mode", "", "Run mode: oneshot or continuous (overrides config)")
	logFile := flag.String("log-file", "", "Also write logs to this file (added to log.output)")
	logFormat := flag.String("log-format", "", "Log format: text or json (overrides config)")
	quiet := flag.Bool("quiet", false, "Suppress the startup banner")
	showVersion := flag.Bool("version", false, "Show version information and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("joghd %s (commit: %s, built: %s)\n", version, commit, date)

		return
	}

	if !*quiet {
		printBanner()
	}

	app := fx.New(
		fx.Supply(config.CLIParams{
			ConfigPath: *configPath,
			Mode:       *mode,
			LogFile:    *logFile,
			LogFormat:  *logFormat,
		}),

		fx.WithLogger(func(log *slog.Logger) fxevent.Logger {
			l := &fxevent.SlogLogger{Logger: log}
			l.UseLogLevel(slog.LevelDebug)

			return l
		}),

		fx.Module("config",
			fx.Provide(config.ProvideConfig),
		),

		fx.Module("checker",
			fx.Provide(
				provideHTTPClient,
				provideChecker,
			),
		),

		fx.Module("metrics",
			fx.Provide(provideRecorder),
		),

		fx.Module("alerter",
			fx.Provide(provideAlerter),
		),

		fx.Module("scheduler",
			fx.Provide(scheduler.New),
		),

		fx.Module("heartbeat",
			fx.Provide(provideHeartbeat),
		),

		fx.Module("report",
			fx.Provide(
				provideReportStore,
				provideReportRunner,
			),
			fx.Invoke(registerReports),
		),

		fx.Provide(provideLogger),
		fx.Invoke(registerRunner),
	)

	app.Run()
}

// provideLogger opens the log outputs, makes the logger the default, and
// closes the log files when the application stops. Outside Windows, SIGHUP
// reopens them while the application runs.
func provideLogger(lc fx.Lifecycle, logCfg config.LogConfig, appCfg config.AppConfig) (*slog.Logger, error) {
	// Configuration validation guarantees the level and the format parse.
	level, _ := logger.ParseLevel(logCfg.Level)
	format, _ := logger.ParseFormat(logCfg.Format)

	l, err := logger.New(logger.Options{
		Level:   level,
		Format:  format,
		Outputs: logCfg.Output,
	})
	if err != nil {
		return nil, fmt.Errorf("log.output: %w", err)
	}

	slog.SetDefault(l.Logger)

	if appCfg.LogLevel != "" {
		l.Warn("app.log_level is deprecated and will be removed in the next release; use log.level",
			"app.log_level", appCfg.LogLevel, "log.level", logCfg.Level)
	}

	stop := func() {}

	lc.Append(fx.Hook{
		OnStart: func(_ context.Context) error {
			stop = l.ReopenOnSignal()

			return nil
		},
		OnStop: func(_ context.Context) error {
			stop()

			return l.Close()
		},
	})

	return l.Logger, nil
}

// provideHTTPClient builds the shared HTTP client and ties its connection pool
// to the application lifecycle.
func provideHTTPClient(lc fx.Lifecycle, httpCfg config.HTTPConfig) checker.HTTPClient {
	client := checker.NewRestyClient(httpCfg)

	slog.Info("Default proxy for checks and alerts", "proxy", proxy.Label(httpCfg.Proxy))

	lc.Append(fx.Hook{
		OnStop: func(_ context.Context) error {
			return client.Close()
		},
	})

	return client
}

func provideChecker(client checker.HTTPClient, retryCfg config.RetryConfig, appCfg config.AppConfig) checker.Checker {
	return checker.New(
		checker.WithHTTPClient(client),
		checker.WithRetryConfig(retryCfg),
		checker.WithConcurrency(appCfg.Concurrency),
	)
}

// metricsReadHeaderTimeout bounds how long a /metrics client may take to send
// its request headers, so a stalled scraper cannot hold a connection open.
const metricsReadHeaderTimeout = 10 * time.Second

// provideRecorder serves Prometheus metrics on metrics.listen for the life of
// the application, or returns a no-op recorder when it is not set.
func provideRecorder(lc fx.Lifecycle, metricsCfg config.MetricsConfig) metrics.Recorder {
	if metricsCfg.Listen == "" {
		return metrics.Nop{}
	}

	m := metrics.New(version, commit)

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m.Handler())

	srv := &http.Server{
		Addr:              metricsCfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: metricsReadHeaderTimeout,
	}

	lc.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			// Listen here rather than in the goroutine, so a taken port
			// fails startup instead of being logged and ignored.
			ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", metricsCfg.Listen)
			if err != nil {
				return fmt.Errorf("metrics.listen: %w", err)
			}

			slog.Info("Serving metrics", "address", ln.Addr().String())

			go func() {
				if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
					slog.Error("Metrics server stopped", "error", err)
				}
			}()

			return nil
		},
		OnStop: srv.Shutdown,
	})

	return m
}

func provideAlerter(alerters map[string]config.AlerterConfig, reports []config.ReportConfig, rec metrics.Recorder) (alerter.Alerter, error) {
	composite := alerter.NewCompositeAlerter()

	enabled := 0

	for name, a := range alerters {
		if !a.Enabled {
			continue
		}

		var inner alerter.Alerter
		switch a.Type {
		case config.AlerterTypeTelegram:
			inner = alerter.NewTelegramAlerter(name, a.BotToken, a.ChatID, a.Timeout, alerter.WithProxy(a.Proxy))
		case config.AlerterTypeMattermost:
			inner = alerter.NewMattermostAlerter(name, a.WebhookURL, a.Channel, a.Username, a.IconURL, a.Timeout,
				alerter.WithProxy(a.Proxy))
		case config.AlerterTypeSMTP:
			smtp, err := alerter.NewSMTPAlerter(name, alerter.SMTPConfig{
				Host:     a.Host,
				Port:     a.Port,
				TLS:      alerter.SMTPTLS(a.TLS),
				Auth:     a.Auth,
				Username: a.Username,
				Password: a.Password,
				From:     a.From,
				To:       a.To,
				Timeout:  a.Timeout,
				Proxy:    a.Proxy,
			})
			if err != nil {
				return nil, fmt.Errorf("alerter %q: %w", name, err)
			}

			inner = smtp
		default:
			return nil, fmt.Errorf("unsupported alerter type %q for %q", a.Type, name)
		}

		rec.RegisterAlerter(name)
		// Instrumented goes innermost, so what the filters drop is not counted.
		instrumented := alerter.NewInstrumented(inner, rec)
		routed := alerter.NewReportFilter(instrumented, config.ReportsFor(name, reports))
		composite.Add(alerter.NewCompanyFilter(alerter.NewKindFilter(routed, a.Kinds), a.Companies))
		enabled++

		route := proxy.Label(a.Proxy)
		// SMTP dials like a TCP check: without a proxy it goes direct.
		if a.Type == config.AlerterTypeSMTP && a.Proxy == "" {
			route = proxy.Direct
		}

		slog.Info("Alerter enabled", "name", name, "type", a.Type, "companies", a.Companies, "kinds", a.Kinds, "proxy", route)
	}

	if enabled == 0 {
		slog.Warn("No alerters are enabled; health check failures will only be logged")
	}

	return composite, nil
}

// provideHeartbeat builds the heartbeat and ties its connection pool to the
// application lifecycle. It returns nil when heartbeat.url is not set.
func provideHeartbeat(
	lc fx.Lifecycle,
	hbCfg config.HeartbeatConfig,
	httpCfg config.HTTPConfig,
	rec metrics.Recorder,
) (*heartbeat.Heartbeat, error) {
	if hbCfg.URL == "" {
		return nil, nil
	}

	hb, err := heartbeat.New(hbCfg, httpCfg.UserAgent, rec)
	if err != nil {
		return nil, err
	}

	slog.Info("Heartbeat enabled", "interval", hbCfg.Interval, "method", hbCfg.Method,
		"fail_suffix", hbCfg.FailSuffix, "proxy", proxy.Label(hbCfg.Proxy))

	lc.Append(fx.Hook{
		OnStop: func(_ context.Context) error {
			return hb.Close()
		},
	})

	return hb, nil
}

// registerRunner starts the run of app.mode. hb is nil when the heartbeat is
// disabled.
// provideReportStore creates the store the target loops record into, with a
// period for each configured report.
func provideReportStore(targets []domain.Target, reports []config.ReportConfig) *report.Store {
	names := make([]string, len(reports))
	for i, r := range reports {
		names[i] = r.Name
	}

	return report.NewStore(targets, names, time.Now)
}

func provideReportRunner(reports []config.ReportConfig, store *report.Store, alt alerter.Alerter) (*report.Runner, error) {
	return report.NewRunner(reports, store, alt, time.Now)
}

// registerReports runs the scheduled reports for the life of the application.
// Reports are about a monitor that keeps running, so a oneshot run skips them.
func registerReports(
	lc fx.Lifecycle,
	appCfg config.AppConfig,
	reports []config.ReportConfig,
	alerters map[string]config.AlerterConfig,
	runner *report.Runner,
) {
	if runner.Len() == 0 {
		return
	}

	if appCfg.Mode != config.ModeContinuous {
		slog.Warn("Reports only run in continuous mode; skipping them", "mode", appCfg.Mode, "reports", runner.Len())

		return
	}

	slog.Info("Scheduled reports enabled", "reports", runner.Len())

	// Validation accepts a report whose alerters are disabled, so that turning
	// an alerter off does not break the configuration; say so here, or the
	// report goes nowhere without a word.
	for _, r := range reports {
		for _, name := range r.Alerters {
			if !alerters[name].Enabled {
				slog.Warn("Report names a disabled alerter", "report", r.Name, "alerter", name)
			}
		}

		if len(r.Receivers(alerters)) == 0 {
			slog.Warn("No enabled alerter receives this report; it will not be sent", "report", r.Name)
		}
	}

	appendCancellableHook(lc, runner.Run)
}

func registerRunner(
	lc fx.Lifecycle,
	shutdowner fx.Shutdowner,
	appCfg config.AppConfig,
	chk checker.Checker,
	alt alerter.Alerter,
	targets []domain.Target,
	sched *scheduler.Scheduler,
	hb *heartbeat.Heartbeat,
) error {
	slog.Info("Joghd starting", "mode", appCfg.Mode, "targets", len(targets))

	switch appCfg.Mode {
	case config.ModeOneshot:
		appendCancellableHook(lc, func(ctx context.Context) {
			exitCode := runOneshot(ctx, chk, alt, targets)

			// The outcome is logged and counted by Ping; a failed
			// heartbeat does not change the exit code.
			if hb != nil {
				_ = hb.Ping(ctx, exitCode != 0)
			}

			if err := shutdowner.Shutdown(fx.ExitCode(exitCode)); err != nil {
				slog.Error("Failed to trigger shutdown", "error", err)
			}
		})
	case config.ModeContinuous:
		appendCancellableHook(lc, func(ctx context.Context) {
			slog.Info("Starting continuous monitoring...")

			runContinuous(ctx, sched, hb)
		})
	default:
		return fmt.Errorf("unsupported app.mode %q", appCfg.Mode)
	}

	return nil
}

// runContinuous runs the scheduler until ctx is cancelled, and the heartbeat,
// when hb is not nil, for as long as the scheduler runs and its checks still
// finish.
func runContinuous(ctx context.Context, sched *scheduler.Scheduler, hb *heartbeat.Heartbeat) {
	var wg sync.WaitGroup
	defer wg.Wait()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if hb != nil {
		wg.Go(func() {
			hb.Run(ctx, sched.Alive)
		})
	}

	if err := sched.Start(ctx); err != nil {
		slog.Error("Scheduler error", "error", err)
	}
}

// appendCancellableHook runs fn in the background on start and cancels its
// context on stop, so an interrupt aborts in-flight work instead of being
// ignored.
func appendCancellableHook(lc fx.Lifecycle, fn func(ctx context.Context)) {
	var cancel context.CancelFunc

	lc.Append(fx.Hook{
		OnStart: func(_ context.Context) error {
			//nolint:gosec // cancel is retained and invoked by the OnStop hook
			ctx, c := context.WithCancel(context.Background())
			cancel = c

			go fn(ctx)

			return nil
		},
		OnStop: func(_ context.Context) error {
			if cancel != nil {
				cancel()
			}

			return nil
		},
	})
}

func runOneshot(ctx context.Context, chk checker.Checker, alt alerter.Alerter, targets []domain.Target) int {
	slog.Info("Running oneshot health check...")

	results := chk.CheckAll(ctx, targets)

	hasFailures := false

	for _, result := range results {
		if result.Success {
			slog.Info("Target healthy",
				"target", result.Target.Name,
				"status", result.ActualStatus,
				"latency", result.Latency,
			)

			continue
		}

		hasFailures = true

		slog.Error("Target unhealthy",
			"target", result.Target.Name,
			"status", result.ActualStatus,
			"expected", result.Target.ExpectedStatus,
			"error", result.Error,
		)

		sendAlert(ctx, alt, domain.NewFailureAlert(result))
	}

	if hasFailures {
		slog.Warn("Health check completed with failures")

		return 1
	}

	slog.Info("Health check completed successfully")

	return 0
}

// sendAlert fans an alert out under a bounded context so a slow alerter cannot
// keep the process alive indefinitely.
func sendAlert(ctx context.Context, alt alerter.Alerter, alert domain.Alert) {
	ctx, cancel := context.WithTimeout(ctx, config.AlertFanoutTimeout)
	defer cancel()

	if err := alt.Send(ctx, alert); err != nil {
		slog.Error("Failed to send alert", "target", alert.Target.Name, "alert_id", alert.ID, "error", err)
	}
}
