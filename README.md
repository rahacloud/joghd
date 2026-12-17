<div align="center">
  <h1>Joghd 🦉</h1>
  <p><strong>Self-hosted uptime monitoring and HTTP health checks with Telegram, Mattermost and email alerts.</strong></p>
  <img alt="GitHub Actions Test Workflow Status" src="https://img.shields.io/github/actions/workflow/status/rahacloud/joghd/test.yaml?style=for-the-badge&logo=github&label=tests">
  <img alt="GitHub Actions Release Workflow Status" src="https://img.shields.io/github/actions/workflow/status/rahacloud/joghd/release.yaml?style=for-the-badge&logo=github&label=release">
  <img alt="GitHub go.mod Go version" src="https://img.shields.io/github/go-mod/go-version/rahacloud/joghd?style=for-the-badge&logo=go">
  <img alt="GitHub release" src="https://img.shields.io/github/v/release/rahacloud/joghd?style=for-the-badge&logo=github&sort=semver">
  <img alt="GitHub license" src="https://img.shields.io/github/license/rahacloud/joghd?style=for-the-badge">
  <img alt="GitHub last commit" src="https://img.shields.io/github/last-commit/rahacloud/joghd?style=for-the-badge&logo=git">
  <img alt="GitHub issues" src="https://img.shields.io/github/issues/rahacloud/joghd?style=for-the-badge&logo=github">
  <img alt="GitHub pull requests" src="https://img.shields.io/github/issues-pr/rahacloud/joghd?style=for-the-badge&logo=github">
  <img alt="GitHub stars" src="https://img.shields.io/github/stars/rahacloud/joghd?style=for-the-badge&logo=github">
  <a href="https://pkg.go.dev/github.com/rahacloud/joghd"><img alt="Go Reference" src="https://img.shields.io/badge/go.dev-reference-007d9c?style=for-the-badge&logo=go&logoColor=white"></a>
  <img alt="Code size" src="https://img.shields.io/github/languages/code-size/rahacloud/joghd?style=for-the-badge">
  <br>
  <img alt="GHCR latest tag" src="https://ghcr-badge.egpl.dev/rahacloud/joghd/latest_tag?trim=major&label=ghcr.io&color=%232496ED">
  <img alt="GHCR image size" src="https://ghcr-badge.egpl.dev/rahacloud/joghd/size?color=%232496ED&tag=latest&label=image+size">
</div>

**Joghd** is a small, self-hosted **uptime monitor** and **website monitoring**
tool written in **Go**. It runs **HTTP/HTTPS health checks** against a list of
**endpoints**, validates the returned **status code**, retries with exponential
backoff, and sends **downtime alerts** and **recovery notifications** to
**Telegram**, **Mattermost** and **email** (SMTP).

It is a single static binary with no database, no web UI, and no agent to
install — you give it a TOML file listing URLs and where to shout, and it
either checks once and exits (`oneshot`, for **cron** and **CI**) or keeps
watching (`continuous`, for a **systemd** unit, **Docker** container, or
**Kubernetes** Deployment).

> *Joghd* (جغد) is Persian for **owl** — a bird that stays awake all night
> watching things. Hence the ASCII owl in the banner.

## Table of contents

- [Why Joghd](#why-joghd)
- [Features](#features)
- [Installation](#installation)
- [Usage](#usage)
- [Configuration](#configuration)
- [Environment variables](#environment-variables)
- [Running in production](#running-in-production)
- [How Joghd compares](#how-joghd-compares)
- [FAQ](#faq)

## Why Joghd

Use Joghd when you want **endpoint monitoring** and **status code checks**
without standing up a monitoring stack:

- **Cron-friendly health checks.** `oneshot` mode exits `1` if anything is
  down, so it drops straight into a cron job, a CI pipeline, a Kubernetes
  `Job`, or a deployment smoke test.
- **Alerting where your team already is.** Telegram bot messages,
  Mattermost incoming webhooks and email through any SMTP server, no
  PagerDuty contract required.
- **Multi-tenant routing.** One process can watch many customers' URLs and
  route each company's alerts to a different chat.
- **No moving parts.** No Postgres, no Redis, no Prometheus, no scrape
  config. One binary, one TOML file.

## Features

- **Two modes**: `oneshot` (check once and exit) or `continuous` (persistent
  monitoring daemon)
- **Retry with exponential backoff**: configurable attempts, initial wait,
  multiplier and cap, so a single blip is not paged out
- **Failure, reminder and recovery alerts**: you are told when a target goes
  down, periodically while it stays down, and when it comes back
- **Multiple alert channels**: Telegram, Mattermost and email (SMTP with
  STARTTLS, implicit TLS and authentication), with per-company routing and a
  catch-all
- **Per-target configuration**: method, expected status code, custom headers,
  timeout and check interval
- **TCP connect checks**: `tcp://host:port` targets watch databases, SSH and anything else that is not HTTP
- **Proxy support**: route checks and alerts through an HTTP, HTTPS or SOCKS5 proxy, globally or per target and per alerter, or force a target to go `direct`
- **Certificate expiry warnings**: an HTTPS check fails while its TLS certificate is within a configurable window of expiring, before it breaks the site
- **Jittered scheduling**: targets sharing an interval do not all probe on the
  same instant
- **Heartbeat**: an optional call to an external dead man's switch such as healthchecks.io, so you hear about it when Joghd itself stops
- **Scheduled reports**: a cron-scheduled "Joghd is alive" message, summary or full status report per alerter, scoped to each alerter's companies
- **Per-alerter kinds**: a channel can take only failures, only reports, or any mix of failure, reminder, recovery and report notifications
- **Prometheus metrics**: an optional `/metrics` endpoint with each target's up/down state, latency, status code and certificate expiry, plus alert delivery counters, for Grafana dashboards and Alertmanager rules
- **Configurable logging**: text or JSON records to stderr, stdout and log files, with `SIGHUP` reopening the files for `logrotate`
- **Correlation IDs**: every alert carries a UUIDv7 that appears in the logs
  and in the message, so one incident is traceable end to end
- **Extensible**: implement the `Alerter` interface to add a channel
- **Flexible config**: TOML file plus environment variable overrides via
  [koanf](https://github.com/knadh/koanf)
- **Ships everywhere**: static binary, `deb`/`rpm`/`apk` packages, and a
  distroless multi-arch container image on `ghcr.io`

## Installation

### go install

```bash
go install github.com/rahacloud/joghd/cmd/joghd@latest
```

### Container image

```bash
docker pull ghcr.io/rahacloud/joghd:latest
docker run --rm -v "$PWD/config.toml:/etc/joghd/config.toml:ro" ghcr.io/rahacloud/joghd:latest
```

### Packages and binaries

Prebuilt `deb`, `rpm`, `apk` packages and `linux`/`darwin`/`windows` binaries
for `amd64` and `arm64` are attached to every
[release](https://github.com/rahacloud/joghd/releases).

### From source

```bash
git clone https://github.com/rahacloud/joghd.git
cd joghd
go build ./cmd/joghd
```

Building from source requires **Go 1.27** or newer.

## Usage

```bash
# Oneshot mode (check once, exit 0 if healthy, 1 if any failures)
./joghd -config config.toml -mode oneshot

# Continuous mode (persistent monitoring)
./joghd -config config.toml -mode continuous
```

### Flags

| Flag          | Default       | Description                                     |
| ------------- | ------------- | ----------------------------------------------- |
| `-config`     | `config.toml` | Path to the configuration file                  |
| `-mode`       | from config   | `oneshot` or `continuous`, overrides `app.mode` |
| `-log-file`   | none          | A log file to add to `log.output`               |
| `-log-format` | from config   | `text` or `json`, overrides `log.format`        |
| `-quiet`      | `false`       | Suppress the startup banner (useful under cron) |
| `-version`    | `false`       | Print version information and exit              |

Configuration is validated at startup: an invalid mode, a non-positive
concurrency, retry or interval value, or an enabled alerter missing its
credentials all fail fast with an explanatory error rather than starting in a
broken state.

Target state is kept in memory only, so a restart re-sends a failure alert for
any target that is still down.

## Configuration

Create a `config.toml` file (see `configs/config.example.toml`):

```toml
[app]
mode = "continuous"
concurrency = 10

[log]
level = "info"

[http]
timeout = "10s"
user_agent = "Joghd/1.0"
# Default proxy for every target and alerter (optional, see "Proxies").
# proxy = "socks5h://127.0.0.1:1080"
# Fail an HTTPS check two weeks before its certificate expires (optional).
cert_expiry_warning = "336h"

[retry]
max_attempts = 3
initial_wait = "1s"
max_wait = "10s"
multiplier = 2.0

# Serve Prometheus metrics on this address (optional, see "Metrics").
[metrics]
listen = "127.0.0.1:9469"

# Prove that Joghd is alive to an external service (optional, see "Heartbeat").
[heartbeat]
url = "https://hc-ping.com/<uuid>"
interval = "1m"
fail_suffix = true

# One or more named alerter instances. The table key is the instance
# name (used in logs). `companies` is an optional allow-list — empty or
# missing means "catch-all" and receives every alert.
[alerters.rahacloud]
type = "telegram"
enabled = true
# Secrets can be overridden via environment variables:
# JOGHD_ALERTERS__RAHACLOUD__BOT_TOKEN
# JOGHD_ALERTERS__RAHACLOUD__CHAT_ID

[alerters.acme_corp]
type = "telegram"
enabled = true
companies = ["Acme Corp"]  # only receives alerts for matching targets
kinds = ["failure", "recovery", "report"]  # optional; default is every kind

[alerters.team_mattermost]
type = "mattermost"
enabled = true
webhook_url = "https://mattermost.example.com/hooks/xxxxxxxxxxxxxxxxxxxxxxxxxx"
# Optional: channel, username, icon_url to override webhook defaults
# Optional: its own route, instead of inheriting http.proxy
proxy = "direct"

[alerters.oncall_email]
type = "smtp"
enabled = true
host = "smtp.example.com"
# Optional: "starttls" (default, port 587), "tls" (port 465) or "none" (port 25)
tls = "starttls"
# port = 587
username = "joghd@example.com"
# Secret: set it with JOGHD_ALERTERS__ONCALL_EMAIL__PASSWORD
password = "app-password"
from = "Joghd <joghd@example.com>"
to = ["oncall@example.com", "ops@example.com"]

# Scheduled reports (optional, continuous mode only, see "Reports").
[[reports]]
name = "daily"
schedule = "0 0 * * *"        # cron expression, evaluated in time_zone
time_zone = "Europe/Madrid"   # IANA name; default is the host's local zone
include = "summary"           # "none", "summary" (default) or "full"
alerters = ["oncall_email"]   # optional; default is every enabled alerter

[[targets]]
name = "Production API"
url = "https://api.example.com/health"
expected_status = 200
method = "GET"
interval = "30s"

[[targets]]
name = "Staging API"
url = "https://staging.example.com/health"
expected_status = 200
method = "GET"
interval = "1m"
[targets.headers]
Authorization = "Bearer token"

[[targets]]
name = "Primary database"
url = "tcp://db.example.com:5432"
interval = "1m"

[[targets]]
name = "Intranet portal"
url = "https://intranet.example.com/"
proxy = "http://proxy.internal:3128"
# Self-signed and renewed by hand: no expiry warning for this one.
cert_expiry_warning = "-1s"
```

### Proxies

`http.proxy` is the default route for every target and every alerter. It takes a proxy URL with an `http`, `https`, `socks5` or `socks5h` scheme, the literal `direct` for no proxy at all, or nothing, in which case HTTP traffic follows the standard `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` environment variables. A target or an alerter can set its own `proxy` with the same values; one that sets none inherits `http.proxy`, so a single setting covers both the checks and the alerts. `direct` also ignores the environment variables. Credentials in a proxy URL are accepted and redacted in the logs.

### Notification kinds

Joghd sends four kinds of notification: `failure` when a target goes down, `reminder` while it stays down, `recovery` when it comes back, and `report` on a schedule (see [Reports](#reports)). An alerter receives every kind unless it sets `kinds`, such as `kinds = ["report"]` for a channel that only wants reports or `kinds = ["failure", "recovery"]` for one that wants no reminders and no reports. `kinds` applies together with `companies`: an alerter receives a notification only when both allow it.

### Email alerts

An alerter with `type = "smtp"` sends each alert as one plain-text email to every address in `to`. `host`, `from` and `to` are required. `tls` selects the encryption: `starttls` (the default) requires STARTTLS and fails rather than send in plain text, `tls` speaks TLS from the first byte (SMTPS), and `none` never encrypts and is only for a relay on a trusted network. `port` defaults to 587, 465 or 25 to match.

Set `username` and `password` to authenticate. `auth` then defaults to `auto`, which picks the strongest mechanism the server offers; PLAIN and LOGIN are used only over an encrypted connection. Set `auth` to name one: `plain`, `login`, `cram-md5`, `scram-sha-1`, `scram-sha-256` and their `-plus` forms, or `ntlm`. A relay without TLS that only takes PLAIN or LOGIN needs `auth = "plain-noenc"` or `"login-noenc"`, which send the password in clear text. Without a `username`, Joghd sends without authentication.

SMTP is not HTTP, so an smtp alerter goes direct or through a `socks5://` / `socks5h://` proxy, like a [TCP check](#tcp-checks), and does not read the proxy environment variables. Joghd refuses to start when it would use an HTTP proxy, including one inherited from `http.proxy`; give the alerter `proxy = "direct"` or a SOCKS5 proxy.

### TCP checks

A target whose `url` is `tcp://host:port` is a TCP connect check: it passes when a connection to `host:port` is established within the target's `timeout`, and it is retried with the same backoff as an HTTP check. `expected_status`, `method` and `headers` do not apply to it, and its alerts say "TCP connect to host:port" instead of comparing status codes. A TCP check goes direct or through a `socks5://` / `socks5h://` proxy, which then also resolves the host name. An HTTP proxy cannot carry a raw TCP connection, so Joghd refuses to start when a `tcp://` target would use one, including one inherited from `http.proxy`; give that target `proxy = "direct"` or a SOCKS5 proxy. TCP checks do not read the proxy environment variables.

### Certificate expiry warnings

`http.cert_expiry_warning` is a duration such as `"336h"` (two weeks). While an HTTPS target's certificate expires within that window, its check fails with `certificate for <host> expires in N days (YYYY-MM-DD)`, which goes out through the usual failure, reminder and recovery alerts. Its message does not say `FAILURE` or `STILL DOWN`, because the service is up: it says `🟠 CERTIFICATE EXPIRES SOON`, then `🟠 CERTIFICATE STILL NOT RENEWED` as the reminder, with the host and the date. An outage inside the window is reported at once as a failure of its own, and when the service is back the certificate warning is sent again. The kind of these alerts stays `failure` and `reminder` for the `kinds` filter and the metrics, and `joghd_target_up` is `0`. The default `0` turns the check off. A target can set its own `cert_expiry_warning`: `0` or leaving it out inherits the global window, and a negative value such as `"-1s"` turns the check off for that target only. The certificate is the one from the check's own verified TLS handshake, and an expiring certificate is not retried, since retrying cannot renew it.

### Heartbeat

Joghd only speaks when a target changes state, so silence can mean that everything is up or that Joghd is dead. Set `heartbeat.url` to the ping URL of an external dead man's switch, such as [healthchecks.io](https://healthchecks.io), Cronitor, an Uptime Kuma push monitor or Better Stack, and Joghd calls it; the service alerts you when the calls stop. This catches a crash, a hung process, a dead host and a lost network, none of which Joghd can report itself.

In `continuous` mode Joghd calls the URL when the scheduler starts and then every `heartbeat.interval` (default `1m`) while it runs; set the service's period to the interval and give it some grace time. Joghd holds the call back while the check of any target has not finished in two of its intervals plus five minutes, so a check or an alert that hangs stops the heartbeat too, and the service alerts you. In `oneshot` mode Joghd calls the URL once, at the end of the run. With `fail_suffix = true` that call goes to `<url>/fail` when a target failed, which healthchecks.io reads as a failed run; leave it `false` for a service without that convention.

`method` is `GET` (the default), `HEAD` or `POST`, `timeout` defaults to `http.timeout`, and `proxy` takes the same values as `http.proxy` and inherits it when unset. Any `2xx` answer is a success. A failed heartbeat is logged and counted in `joghd_heartbeat_failures_total`, and never stops a check or changes the exit code. The URL usually holds a secret token, so you can keep it out of the file with `JOGHD_HEARTBEAT__URL`.

### Reports

A `[[reports]]` entry sends a status report on a schedule through the alerters, so silence can be told apart from a monitor that has stopped. A configuration can hold several, for example a daily summary to email and a weekly full report to a manager's chat. Reports run only in `continuous` mode; a `oneshot` run logs that it skips them.

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | required | names the report in its title, in the logs and in an alerter's routing; unique |
| `schedule` | required | a five-field cron expression: minute, hour, day of month, month, day of week |
| `time_zone` | the host's zone | an IANA zone name such as `Europe/Madrid`, in which `schedule` is read |
| `include` | `summary` | `none`, `summary` or `full` |
| `alerters` | every enabled alerter | the names of the alerters that receive the report |

`schedule` takes `*`, numbers, ranges (`1-5`), steps (`*/6`, `8-18/2`), lists (`0,30`), month and weekday names (`jan`, `mon`), and the shorthands `@hourly`, `@daily`, `@weekly`, `@monthly` and `@yearly`. Some examples: `0 0 * * *` at midnight, `0 8 * * 1-5` at 08:00 on weekdays, `0 */6 * * *` every six hours. The schedule follows the wall clock of `time_zone`, so `0 8 * * *` stays at 08:00 when daylight saving time starts or ends. A time that the change skips, such as 02:30 on the night the clocks go forward, fires once at the end of the gap; a time that the change repeats fires once, at its first occurrence. The time zone database is built into the binary, so a host without one still accepts any IANA name.

The content grows with `include`:

- `none` says only that Joghd is alive, how many targets it watches, and the period the report covers.
- `summary` adds the counts of the period: targets up and down, checks run, failed checks, and the longest outage with its target.
- `full` adds one line per target with its state, the latency of its latest check, its failed and total checks, and the time of its last failure.

Telegram and Mattermost receive the report as formatted text, email as plain text. A `full` report with many targets is longer than one Telegram message may be (4096 characters), so Telegram receives it in several messages, split between target lines. A report covers the time since the previous report of the same name, and each report counts on its own, so a daily report does not reset a weekly one. The counters are kept in memory, so the first report after Joghd starts covers only the time since the start and says so.

An alerter with a `companies` list receives a report that holds only those companies' targets, and none at all when it has no target in the report; a catch-all alerter receives every target. An alerter with `kinds` that leaves out `report` receives no report, and a report that names such an alerter fails validation. A report may name a disabled alerter, so that turning an alerter off does not break the configuration, but the start logs a warning for it, and another when no enabled alerter receives the report at all.

### Metrics

Set `metrics.listen` to a `host:port`, such as `"127.0.0.1:9469"`, and Joghd serves Prometheus metrics at `/metrics` on it. It is off by default, Joghd refuses to start if the address is taken, and the endpoint has no authentication, so bind it to localhost or a private address. Metrics only mean something in `continuous` mode.

Every per-target series carries the labels `target`, `company` and `scheme` (`http`, `https` or `tcp`), and reflects the target's latest check:

| Metric | Meaning |
| --- | --- |
| `joghd_target_up` | `1` if the latest check passed, `0` if it failed |
| `joghd_target_latency_seconds` | latency of the check's final attempt |
| `joghd_target_status_code` | HTTP status, `0` for a TCP check or no response |
| `joghd_target_attempts` | attempts the check took, retries included |
| `joghd_target_last_check_timestamp_seconds` | when the latest check ran |
| `joghd_target_cert_expiry_timestamp_seconds` | when the HTTPS certificate expires; kept through a failed handshake |
| `joghd_checks_total{result}` | checks run, `result` is `success` or `failure` |
| `joghd_alerts_sent_total{alerter,kind}` | alerts and reports delivered, `kind` is `failure`, `reminder`, `recovery` or `report` |
| `joghd_alert_failures_total{alerter,kind}` | alerts and reports an alerter failed to deliver |
| `joghd_heartbeats_total` | heartbeats the external service accepted |
| `joghd_heartbeat_failures_total` | heartbeats that failed or that the service refused |
| `joghd_build_info{version,commit}` | always `1` |

The counters exist at zero from startup, so rules such as `increase(joghd_alert_failures_total[1h]) > 0` work before anything has happened. The Go runtime and process metrics (`go_*`, `process_*`) are served too. A useful pair of alert rules: `joghd_target_up == 0` for a target that is down, and `up{job="joghd"} == 0` or `absent(joghd_build_info)` for Joghd itself, since a stopped monitor sends no alerts of its own.

### Logging

Logs are configured in the `[log]` section:

```toml
[log]
level = "info"                                  # debug, info, warn or error
format = "text"                                 # text or json
output = ["stderr", "/var/log/joghd/joghd.log"] # stderr, stdout or a file path
```

Every record goes to each entry of `output`, so the example keeps the console and a file at the same time. The default is `["stderr"]`, which suits systemd, Docker and Kubernetes, where something else collects stderr. A file is opened in append mode, so a restart continues the same file, and it is created with mode `0640` if it does not exist. Its directory must exist: Joghd refuses to start when it cannot open a file. Every record carries a timestamp, a level and a message in both formats; `json` is for log shippers such as Loki, Vector or Elasticsearch.

The `-log-file` flag adds a file to `output` rather than replacing it, so a run from a console still prints, and `-log-format` overrides `format`. `app.log_level` still sets the level for this release, with a deprecation warning at startup; `log.level` wins when both are set. Move it to `log.level` before the next release removes it.

Joghd does not rotate its files. On Linux, `logrotate` with `copytruncate` works on the append-mode file. Joghd also reopens its log files on `SIGHUP` (not on Windows), so `logrotate` can also use `create` with a `postrotate` script that sends `SIGHUP` to Joghd, for example `systemctl kill -s HUP joghd` when your unit is named `joghd`.

## Environment variables

Environment variables override config file values (prefix: `JOGHD_`):

| Variable                              | Description                                                   |
| ------------------------------------- | ------------------------------------------------------------- |
| `JOGHD_APP__MODE`                     | Run mode (`oneshot` or `continuous`)                          |
| `JOGHD_LOG__LEVEL`                    | Log level (`debug`, `info`, `warn`, `error`)                  |
| `JOGHD_LOG__FORMAT`                   | Log format (`text` or `json`)                                 |
| `JOGHD_LOG__OUTPUT`                   | Comma-separated log outputs, e.g. `stderr,/tmp/joghd.log`     |
| `JOGHD_APP__LOG_LEVEL`                | Deprecated log level, `JOGHD_LOG__LEVEL` wins over it         |
| `JOGHD_HTTP__TIMEOUT`                 | Default HTTP timeout                                          |
| `JOGHD_HTTP__PROXY`                   | Default proxy for checks and alerts (URL or `direct`)         |
| `JOGHD_HTTP__CERT_EXPIRY_WARNING`     | Certificate expiry window, e.g. `336h` (`0` turns it off)     |
| `JOGHD_ALERTERS__<NAME>__BOT_TOKEN`   | Telegram bot token for instance `<name>` (double underscores) |
| `JOGHD_ALERTERS__<NAME>__CHAT_ID`     | Telegram chat ID for instance `<name>`                        |
| `JOGHD_ALERTERS__<NAME>__WEBHOOK_URL` | Mattermost incoming webhook URL for instance `<name>`         |
| `JOGHD_ALERTERS__<NAME>__USERNAME`    | SMTP login for instance `<name>`                              |
| `JOGHD_ALERTERS__<NAME>__PASSWORD`    | SMTP password for instance `<name>`                           |
| `JOGHD_HEARTBEAT__URL`                | Heartbeat URL of the external dead man's switch               |
| `JOGHD_HEARTBEAT__INTERVAL`           | Time between two heartbeats in continuous mode, e.g. `1m`     |
| `JOGHD_ALERTERS__<NAME>__KINDS`       | Kinds for instance `<name>`, comma-separated                  |

Env variables use `__` (double underscore) to separate structural levels,
matching the koanf provider — e.g. `JOGHD_ALERTERS__RAHACLOUD__BOT_TOKEN`
overrides `alerters.rahacloud.bot_token`.

## Running in production

### cron

```cron
*/5 * * * * /usr/bin/joghd -config /etc/joghd/config.toml -mode oneshot -quiet
```

A non-zero exit status means at least one target failed, so cron's own mail —
or whatever wraps the job — sees the failure too.

### systemd

The `deb`/`rpm`/`apk` packages install the binary to `/usr/bin/joghd` and an
example configuration to `/etc/joghd/config.example.toml`. Copy it to
`/etc/joghd/config.toml` and run the binary in `continuous` mode from a unit
file.

### Windows

Nothing collects stderr from a Windows service or a Task Scheduler job, so give Joghd a log file. The directory must exist:

```powershell
New-Item -ItemType Directory -Force C:\ProgramData\joghd\logs
joghd.exe -config C:\ProgramData\joghd\config.toml -mode continuous -quiet -log-file C:\ProgramData\joghd\logs\joghd.log
```

Or set it in the configuration, with forward slashes or single quotes so TOML does not read the backslashes as escapes:

```toml
[log]
output = ['C:\ProgramData\joghd\logs\joghd.log']
```

Joghd does not rotate the file and Windows has no `SIGHUP`, so stop Joghd before you move the file away.

### Kubernetes

Run the container image as a `Deployment` for `continuous` mode, or as a
`CronJob` for `oneshot` mode. Mount the configuration from a `ConfigMap` at
`/etc/joghd/config.toml` — the image's default arguments already point there —
and inject bot tokens and webhook URLs from a `Secret` using the `JOGHD_`
environment variables above.

## How Joghd compares

Joghd deliberately does less than a full monitoring platform. If you want a web
dashboard, historical graphs, or a public status page, reach for something
else:

| You want                                        | Consider                                       |
| ----------------------------------------------- | ---------------------------------------------- |
| A web UI, history, and a status page            | Uptime Kuma, Gatus, Statping                   |
| Metrics scraped into Prometheus/Grafana         | Prometheus Blackbox Exporter                   |
| Dead-man's-switch monitoring for cron jobs      | healthchecks.io, Cronitor                      |
| A hosted service with SMS/phone escalation      | Pingdom, Better Stack, UptimeRobot             |
| One binary, a TOML file, and chat alerts        | **Joghd**                                      |

## FAQ

### Does Joghd need a database?

No. State lives in memory. A restart re-sends a failure alert for any target
still down, which is the trade-off for having nothing to operate.

### How do I monitor an endpoint that requires authentication?

Add a `[targets.headers]` table to the target and set whatever header the
endpoint expects, such as `Authorization = "Bearer …"`.

### Can it check for a status other than 200?

Yes — set `expected_status` per target. Any code from 100 to 599 is accepted,
so a redirect or a deliberate 401 can be the healthy answer.

### Can one instance alert multiple teams or customers?

Yes. Define several alerter instances and give each a `companies` allow-list.
A target's `company` field decides which chats hear about it; an alerter with
no allow-list receives everything.

### How often does it re-alert while a target stays down?

Once every `app.reminder_multiplier` × the target's `interval`. Set
`reminder_multiplier = 0` to alert only on the transitions into failure and
back to healthy.

### Does it support ICMP ping, TCP ports, or DNS checks?

TCP ports, yes: a `tcp://host:port` target is a TCP connect check (see [TCP checks](#tcp-checks)). ICMP ping and DNS checks are not supported.

### How do I know Joghd itself is still running?

A stopped monitor sends no alerts of its own, so silence alone proves nothing. Add a `[[reports]]` entry, for example a daily `include = "none"` report, and a missing report tells you that Joghd stopped (see [Reports](#reports)). For an alert that needs nobody to notice a missing message, scrape `/metrics` and alert on `up{job="joghd"} == 0` or `absent(joghd_build_info)` (see [Metrics](#metrics)).

### Can it send a daily summary?

Yes. A `[[reports]]` entry sends a report on any cron schedule, in any time zone, with only the alive message, a summary or one line per target (see [Reports](#reports)).

### Can I graph it or alert on it from Prometheus?

Yes. Set `metrics.listen` and scrape `/metrics` (see [Metrics](#metrics)).

### Can it warn me before a certificate expires?

Yes. Set `http.cert_expiry_warning`, for example to `"336h"`, and an HTTPS check fails while its certificate is within two weeks of expiring (see [Certificate expiry warnings](#certificate-expiry-warnings)).

### Can it check from behind a proxy, or through one?

Yes. `http.proxy` routes every check and alert through an HTTP, HTTPS or SOCKS5 proxy, and each target and alerter can override it, including with `direct` (see [Proxies](#proxies)).

### Can it write its logs to a file, or as JSON?
### How do I know Joghd itself is still running?

Yes. List a file path in `log.output` or pass `-log-file`, and set `log.format = "json"` for a log shipper (see [Logging](#logging)).
Set `heartbeat.url` to the ping URL of an external dead man's switch such as healthchecks.io. Joghd calls it on every `heartbeat.interval`, and the service alerts you when the calls stop, whether Joghd crashed, hung or lost its host or network (see [Heartbeat](#heartbeat)). With [metrics](#metrics) on, `up{job="joghd"} == 0` in Prometheus is a second line of defence.

### What does the name mean?

*Joghd* (جغد) is Persian for **owl**.

## Development

```bash
just build   # build the binary
just test    # run the test suite with coverage
just lint    # run golangci-lint
just update  # update dependencies
```

The test suite runs on a fake clock via `testing/synctest`, so the retry,
timeout and scheduling tests complete in microseconds and are not timing
dependent.

## Who is behind Joghd

Joghd is built and maintained by [Raha Cloud](https://rahacloud.com/en), an
infrastructure and DevOps consulting team. We run it in production for many of
our clients, where it watches their public services around the clock. If you
would rather have someone set up and operate your monitoring, deployments or
Kubernetes for you, [get in touch](https://rahacloud.com/en#contact).

## License

GPL-3.0. See [LICENSE](LICENSE).

---

<sub>**Keywords:** uptime monitoring, uptime monitor, website monitoring, HTTP health check, health check service, endpoint monitoring, URL monitoring, status code checker, downtime alerts, availability monitoring, site monitoring, self-hosted monitoring, Telegram alerts, Telegram bot notifications, Mattermost webhook alerts, email alerts, SMTP alerts, Go monitoring tool, Golang uptime checker, CLI uptime monitor, cron health check, Kubernetes health check, Docker uptime monitor, synthetic monitoring, API monitoring, TCP port monitoring, SSL certificate expiry monitoring, TLS certificate expiry alerts, SOCKS5 proxy monitoring.</sub>
