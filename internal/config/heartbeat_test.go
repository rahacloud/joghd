package config

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Without a url the heartbeat is off and nothing else in the section is
// checked, so a half-written block does not stop Joghd.
func TestLoadHeartbeatDisabledByDefault(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+"\n[heartbeat]\ninterval = \"0s\"\nmethod = \"TRACE\"\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Heartbeat.URL != "" {
		t.Errorf("heartbeat.url = %q, want empty", cfg.Heartbeat.URL)
	}
}

func TestLoadHeartbeatDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+`
[http]
timeout = "7s"
proxy = "http://127.0.0.1:3128"

[heartbeat]
url = "https://hc-ping.com/5f1b2c3d"
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	hb := cfg.Heartbeat
	for name, tc := range map[string]struct {
		got, want string
	}{
		"method":   {hb.Method, http.MethodGet},
		"interval": {hb.Interval.String(), DefaultHeartbeatInterval.String()},
		"timeout":  {hb.Timeout.String(), (7 * time.Second).String()},
		"proxy":    {hb.Proxy, "http://127.0.0.1:3128"},
	} {
		if tc.got != tc.want {
			t.Errorf("heartbeat.%s = %q, want %q", name, tc.got, tc.want)
		}
	}
	if hb.FailSuffix {
		t.Error("heartbeat.fail_suffix = true, want false by default")
	}
}

func TestLoadHeartbeatExplicit(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+`
[heartbeat]
url = "https://hc-ping.com/5f1b2c3d"
interval = "30s"
method = "post"
proxy = "direct"
timeout = "3s"
fail_suffix = true
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := HeartbeatConfig{
		URL:        "https://hc-ping.com/5f1b2c3d",
		Interval:   30 * time.Second,
		Method:     http.MethodPost,
		Proxy:      "direct",
		Timeout:    3 * time.Second,
		FailSuffix: true,
	}
	if cfg.Heartbeat != want {
		t.Errorf("heartbeat = %+v, want %+v", cfg.Heartbeat, want)
	}
}

func TestLoadHeartbeatEnvOverrides(t *testing.T) {
	t.Setenv("JOGHD_HEARTBEAT__URL", "https://hc-ping.com/from-env")
	t.Setenv("JOGHD_HEARTBEAT__FAIL_SUFFIX", "true")

	cfg, err := Load(writeConfig(t, minimalConfig))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.Heartbeat.URL != "https://hc-ping.com/from-env" {
		t.Errorf("heartbeat.url = %q, want the env value", cfg.Heartbeat.URL)
	}
	if !cfg.Heartbeat.FailSuffix {
		t.Error("heartbeat.fail_suffix = false, want the env value true")
	}
}

// An invalid heartbeat is rejected with an error that names the key but not
// the url, whose path holds a secret token.
func TestLoadRejectsInvalidHeartbeat(t *testing.T) {
	const section = "\n[heartbeat]\n"

	tests := []struct {
		name    string
		body    string
		wantErr string
	}{
		{
			name:    "url without scheme",
			body:    `url = "hc-ping.com/5f1b2c3d"`,
			wantErr: "heartbeat.url must use the http or https scheme, got \"\"",
		},
		{
			name:    "url with another scheme",
			body:    `url = "ftp://hc-ping.com/5f1b2c3d"`,
			wantErr: "heartbeat.url must use the http or https scheme, got \"ftp\"",
		},
		{
			name:    "url without host",
			body:    `url = "https:///5f1b2c3d"`,
			wantErr: "heartbeat.url is missing a host",
		},
		{
			name:    "unparsable url",
			body:    `url = "https://hc-ping.com/5f1b2c3d%zz"`,
			wantErr: "heartbeat.url is not a valid url",
		},
		{
			// time.NewTicker panics on a non-positive interval.
			name:    "zero interval",
			body:    "url = \"https://hc-ping.com/5f1b2c3d\"\ninterval = \"0s\"",
			wantErr: "heartbeat.interval must be positive",
		},
		{
			name:    "negative timeout",
			body:    "url = \"https://hc-ping.com/5f1b2c3d\"\ntimeout = \"-1s\"",
			wantErr: "heartbeat.timeout must be positive",
		},
		{
			name:    "unsupported method",
			body:    "url = \"https://hc-ping.com/5f1b2c3d\"\nmethod = \"delete\"",
			wantErr: "heartbeat.method \"DELETE\" must be one of GET, HEAD, POST",
		},
		{
			name:    "bad proxy",
			body:    "url = \"https://hc-ping.com/5f1b2c3d\"\nproxy = \"ftp://proxy:21\"",
			wantErr: "heartbeat.proxy",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, minimalConfig+section+tc.body+"\n"))
			if err == nil {
				t.Fatalf("expected an error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %v, want it to contain %q", err, tc.wantErr)
			}
			// The url holds a secret token that must not reach the logs.
			if strings.Contains(err.Error(), "5f1b2c3d") {
				t.Errorf("error = %v, want it without the url's token", err)
			}
		})
	}
}

func TestProvideConfigExposesHeartbeat(t *testing.T) {
	sections, err := ProvideConfig(CLIParams{
		ConfigPath: writeConfig(t, minimalConfig+"\n[heartbeat]\nurl = \"https://hc-ping.com/5f1b2c3d\"\n"),
	})
	if err != nil {
		t.Fatalf("ProvideConfig: %v", err)
	}

	if sections.Heartbeat.URL != "https://hc-ping.com/5f1b2c3d" {
		t.Errorf("Sections.Heartbeat.URL = %q, want the configured url", sections.Heartbeat.URL)
	}
}
