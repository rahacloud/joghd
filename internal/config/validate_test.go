package config

import (
	"strings"
	"testing"
)

func TestLoadRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "unknown mode",
			body:    "[app]\nmode = \"sometimes\"\n" + targetsBlock,
			wantErr: "invalid mode",
		},
		{
			name:    "unknown log level",
			body:    "[app]\nmode = \"oneshot\"\nlog_level = \"verbose\"\n" + targetsBlock,
			wantErr: "app.log_level",
		},
		{
			name:    "unknown log.level",
			body:    minimalConfig + "\n[log]\nlevel = \"verbose\"\n",
			wantErr: "log.level",
		},
		{
			name:    "unknown log.format",
			body:    minimalConfig + "\n[log]\nformat = \"logfmt\"\n",
			wantErr: "log.format",
		},
		{
			name:    "no log output",
			body:    minimalConfig + "\n[log]\noutput = []\n",
			wantErr: "log.output needs at least one destination",
		},
		{
			name:    "empty log output",
			body:    minimalConfig + "\n[log]\noutput = [\"stderr\", \" \"]\n",
			wantErr: "log.output[1] is empty",
		},
		{
			// Two handlers on one file would write every record twice.
			name:    "duplicate log output",
			body:    minimalConfig + "\n[log]\noutput = [\"/tmp/joghd.log\", \"/tmp/joghd.log\"]\n",
			wantErr: "listed twice",
		},
		{
			// An unbuffered semaphore would block every check forever.
			name:    "zero concurrency",
			body:    "[app]\nmode = \"oneshot\"\nconcurrency = 0\n" + targetsBlock,
			wantErr: "app.concurrency must be at least 1",
		},
		{
			name:    "negative reminder multiplier",
			body:    "[app]\nmode = \"oneshot\"\nreminder_multiplier = -1\n" + targetsBlock,
			wantErr: "app.reminder_multiplier",
		},
		{
			name:    "zero http timeout",
			body:    "[app]\nmode = \"oneshot\"\n[http]\ntimeout = \"0s\"\n" + targetsBlock,
			wantErr: "http.timeout must be positive",
		},
		{
			// Would report every target as down without sending a request.
			name:    "zero retry attempts",
			body:    minimalConfig + "\n[retry]\nmax_attempts = 0\n",
			wantErr: "retry.max_attempts must be at least 1",
		},
		{
			name:    "shrinking backoff",
			body:    minimalConfig + "\n[retry]\nmultiplier = 0.5\n",
			wantErr: "retry.multiplier",
		},
		{
			name:    "max wait below initial wait",
			body:    minimalConfig + "\n[retry]\ninitial_wait = \"10s\"\nmax_wait = \"1s\"\n",
			wantErr: "retry.max_wait",
		},
		{
			name:    "metrics listen without a port",
			body:    minimalConfig + "\n[metrics]\nlisten = \"127.0.0.1\"\n",
			wantErr: "metrics.listen",
		},
		{
			name:    "no targets",
			body:    "[app]\nmode = \"oneshot\"\n",
			wantErr: "no targets configured",
		},
		{
			name:    "target without url",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nname = \"api\"\n",
			wantErr: "url is required",
		},
		{
			name:    "target without name",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nurl = \"https://api.example.com\"\n",
			wantErr: "name is required",
		},
		{
			name:    "target url without scheme",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nname = \"api\"\nurl = \"api.example.com/health\"\n",
			wantErr: "must use the http, https or tcp scheme",
		},
		{
			// time.NewTicker panics on a non-positive interval.
			name:    "negative interval",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nname = \"api\"\nurl = \"https://api.example.com\"\ninterval = \"-5s\"\n",
			wantErr: "interval must be positive",
		},
		{
			name:    "expected status out of range",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nname = \"api\"\nurl = \"https://api.example.com\"\nexpected_status = 42\n",
			wantErr: "not a valid HTTP status code",
		},
		{
			name:    "duplicate target names",
			body:    "[app]\nmode = \"oneshot\"\n" + targetsBlock + targetsBlock,
			wantErr: "duplicate name",
		},
		{
			name:    "telegram alerter without token",
			body:    minimalConfig + "\n[alerters.raha]\ntype = \"telegram\"\nenabled = true\nchat_id = \"-100\"\n",
			wantErr: "bot_token is required",
		},
		{
			name:    "telegram alerter without chat id",
			body:    minimalConfig + "\n[alerters.raha]\ntype = \"telegram\"\nenabled = true\nbot_token = \"t\"\n",
			wantErr: "chat_id is required",
		},
		{
			name:    "mattermost alerter without webhook",
			body:    minimalConfig + "\n[alerters.team]\ntype = \"mattermost\"\nenabled = true\n",
			wantErr: "webhook_url is required",
		},
		{
			name:    "alerter without type",
			body:    minimalConfig + "\n[alerters.raha]\nenabled = true\n",
			wantErr: "type is required",
		},
		{
			name:    "unsupported alerter type",
			body:    minimalConfig + "\n[alerters.raha]\ntype = \"carrier-pigeon\"\nenabled = true\n",
			wantErr: "is not supported",
		},
		{
			// A non-positive timeout means "no timeout" to the HTTP client.
			name:    "negative alerter timeout",
			body:    minimalConfig + "\n[alerters.raha]\ntype = \"telegram\"\nenabled = true\nbot_token = \"t\"\nchat_id = \"-100\"\ntimeout = \"-1s\"\n",
			wantErr: "timeout must be positive",
		},
		{
			name:    "tcp target without a port",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nname = \"db\"\nurl = \"tcp://db.example.com\"\n",
			wantErr: "must name a port",
		},
		{
			// The proxy is inherited from http.proxy here.
			name:    "tcp target behind an http proxy",
			body:    "[app]\nmode = \"oneshot\"\n[http]\nproxy = \"http://127.0.0.1:3128\"\n[[targets]]\nname = \"db\"\nurl = \"tcp://db.example.com:5432\"\n",
			wantErr: "cannot carry a tcp:// check",
		},
		{
			name:    "negative global cert expiry warning",
			body:    "[app]\nmode = \"oneshot\"\n[http]\ncert_expiry_warning = \"-1h\"\n" + targetsBlock,
			wantErr: "http.cert_expiry_warning must not be negative",
		},
		{
			name:    "unsupported http proxy scheme",
			body:    "[app]\nmode = \"oneshot\"\n[http]\nproxy = \"ftp://127.0.0.1:21\"\n" + targetsBlock,
			wantErr: "http.proxy",
		},
		{
			name:    "target proxy without a scheme",
			body:    "[app]\nmode = \"oneshot\"\n[[targets]]\nname = \"api\"\nurl = \"https://api.example.com\"\nproxy = \"127.0.0.1:1080\"\n",
			wantErr: "target[0] (api): proxy",
		},
		{
			name:    "alerter proxy without a host",
			body:    minimalConfig + "\n[alerters.raha]\ntype = \"telegram\"\nenabled = true\nbot_token = \"t\"\nchat_id = \"-100\"\nproxy = \"socks5://\"\n",
			wantErr: "alerters.raha.proxy",
		},
		{
			name:    "smtp alerter without host",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\n",
			wantErr: "alerters.mail.host is required",
		},
		{
			name:    "smtp alerter without from",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nto = [\"ops@example.com\"]\n",
			wantErr: "alerters.mail.from is required",
		},
		{
			name:    "smtp alerter without recipients",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\n",
			wantErr: "alerters.mail.to needs at least one address",
		},
		{
			name:    "smtp alerter with a bad recipient",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"not an address\"]\n",
			wantErr: "is not a valid address",
		},
		{
			name:    "smtp alerter with an unknown tls mode",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\ntls = \"ssl\"\n",
			wantErr: "alerters.mail.tls",
		},
		{
			name:    "smtp alerter with a bad port",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\nport = 70000\n",
			wantErr: "alerters.mail.port",
		},
		{
			name:    "smtp alerter with an unknown auth",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\nusername = \"u\"\npassword = \"p\"\nauth = \"carrier-pigeon\"\n",
			wantErr: "alerters.mail.auth",
		},
		{
			name:    "smtp alerter with auth but no username",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\nauth = \"plain\"\n",
			wantErr: "username is required",
		},
		{
			name:    "smtp alerter with username but no password",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\nusername = \"u\"\n",
			wantErr: "password is required",
		},
		{
			name:    "smtp alerter behind an http proxy",
			body:    minimalConfig + "\n[alerters.mail]\ntype = \"smtp\"\nenabled = true\nhost = \"smtp.example.com\"\nfrom = \"joghd@example.com\"\nto = [\"ops@example.com\"]\nproxy = \"http://127.0.0.1:3128\"\n",
			wantErr: "cannot carry SMTP",
		},
		{
			name:    "alerter with an unknown kind",
			body:    minimalConfig + "\n[alerters.raha]\ntype = \"telegram\"\nenabled = true\nbot_token = \"t\"\nchat_id = \"c\"\nkinds = [\"failure\", \"digest\"]\n",
			wantErr: `alerters.raha.kinds: unknown kind "digest"`,
		},
		{
			name:    "report without a name",
			body:    minimalConfig + "\n[[reports]]\nschedule = \"@daily\"\n",
			wantErr: "reports[0]: name is required",
		},
		{
			name:    "reports sharing a name",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\nschedule = \"@daily\"\n[[reports]]\nname = \"daily\"\nschedule = \"@hourly\"\n",
			wantErr: `reports[1]: duplicate name "daily"`,
		},
		{
			name:    "report without a schedule",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\n",
			wantErr: "schedule is required",
		},
		{
			name:    "report with a bad schedule",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\nschedule = \"0 25 * * *\"\n",
			wantErr: "reports[0] (daily): schedule: cron hour field",
		},
		{
			// February 30 parses but never comes.
			name:    "report whose schedule never matches",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\nschedule = \"0 0 30 2 *\"\n",
			wantErr: "never matches",
		},
		{
			name:    "report with an unknown time zone",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\nschedule = \"@daily\"\ntime_zone = \"Mars/Olympus\"\n",
			wantErr: "reports[0] (daily): time_zone",
		},
		{
			name:    "report with an unknown include level",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\nschedule = \"@daily\"\ninclude = \"everything\"\n",
			wantErr: `include "everything"`,
		},
		{
			name:    "report naming a missing alerter",
			body:    minimalConfig + "\n[[reports]]\nname = \"daily\"\nschedule = \"@daily\"\nalerters = [\"nobody\"]\n",
			wantErr: `no alerter is named "nobody"`,
		},
		{
			name: "report naming an alerter that takes no reports",
			body: minimalConfig + `
[alerters.pager]
type = "telegram"
enabled = true
bot_token = "t"
chat_id = "c"
kinds = ["failure"]

[[reports]]
name = "daily"
schedule = "@daily"
alerters = ["pager"]
`,
			wantErr: `reports[0] (daily): alerters: alerter "pager" does not list "report" in its kinds`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil {
				t.Fatalf("expected an error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

// A TCP target needs no expected_status, and a SOCKS5 or direct route is fine.
func TestLoadAcceptsTCPTargets(t *testing.T) {
	cfg, err := Load(writeConfig(t, `
[app]
mode = "oneshot"

[http]
proxy = "socks5h://127.0.0.1:2081"

[[targets]]
name = "db"
url = "tcp://db.example.com:5432"
expected_status = 0

[[targets]]
name = "router"
url = "tcp://192.168.78.254:22"
proxy = "direct"
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Targets[0].IsTCP() || cfg.Targets[0].TCPAddress() != "db.example.com:5432" {
		t.Errorf("target[0] = %+v, want a TCP check of db.example.com:5432", cfg.Targets[0])
	}
}

// A disabled alerter is not validated, so operators can keep a
// half-configured block around.
func TestLoadAcceptsDisabledIncompleteAlerter(t *testing.T) {
	if _, err := Load(writeConfig(t, minimalConfig+`
[alerters.raha]
type = "telegram"
enabled = false
`)); err != nil {
		t.Errorf("Load: %v", err)
	}
}
