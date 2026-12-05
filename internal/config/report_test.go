package config

import (
	"slices"
	"testing"
	"time"

	"github.com/rahacloud/joghd/internal/domain"
)

func TestLoadReports(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimalConfig+`
[alerters.oncall_email]
type = "telegram"
enabled = true
bot_token = "t"
chat_id = "c"
kinds = ["failure", "report"]

[[reports]]
name = "daily"
schedule = "0 0 * * *"
time_zone = "Europe/Madrid"
include = "full"
alerters = ["oncall_email"]

[[reports]]
name = "hourly"
schedule = "@hourly"
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(cfg.Reports) != 2 {
		t.Fatalf("got %d reports, want 2", len(cfg.Reports))
	}

	daily := cfg.Reports[0]
	if daily.Name != "daily" || daily.Schedule != "0 0 * * *" || daily.TimeZone != "Europe/Madrid" ||
		daily.Include != domain.ReportIncludeFull || !slices.Equal(daily.Alerters, []string{"oncall_email"}) {
		t.Errorf("reports[0] = %+v", daily)
	}

	// Include defaults to summary and the zone to the host's.
	hourly := cfg.Reports[1]
	if hourly.Include != DefaultReportInclude || hourly.TimeZone != "" {
		t.Errorf("reports[1] = %+v, want the default include and zone", hourly)
	}

	if got := cfg.Alerters["oncall_email"].Kinds; !slices.Equal(got, []domain.Kind{domain.KindFailure, domain.KindReport}) {
		t.Errorf("kinds = %v, want failure and report", got)
	}
}

func TestProvideConfigExposesReports(t *testing.T) {
	sections, err := ProvideConfig(CLIParams{ConfigPath: writeConfig(t, minimalConfig+`
[[reports]]
name = "daily"
schedule = "@daily"
`)})
	if err != nil {
		t.Fatalf("ProvideConfig: %v", err)
	}

	if len(sections.Reports) != 1 || sections.Reports[0].Name != "daily" {
		t.Errorf("reports = %+v, want the daily report", sections.Reports)
	}
}

func TestReportConfigLocation(t *testing.T) {
	local, err := ReportConfig{}.Location()
	if err != nil || local != time.Local {
		t.Errorf("empty time_zone = %v, %v; want the local zone", local, err)
	}

	madrid, err := ReportConfig{TimeZone: "Europe/Madrid"}.Location()
	if err != nil || madrid.String() != "Europe/Madrid" {
		t.Errorf("Europe/Madrid = %v, %v", madrid, err)
	}

	if _, err := (ReportConfig{TimeZone: "Mars/Olympus"}).Location(); err == nil {
		t.Error("an unknown zone loaded without an error")
	}
}

func TestReportsFor(t *testing.T) {
	reports := []ReportConfig{
		{Name: "daily", Alerters: []string{"oncall_email"}},
		{Name: "weekly", Alerters: []string{"manager_chat", "oncall_email"}},
		{Name: "hourly"},
	}

	tests := []struct {
		alerter string
		want    []string
	}{
		{alerter: "oncall_email", want: []string{"daily", "weekly", "hourly"}},
		{alerter: "manager_chat", want: []string{"weekly", "hourly"}},
		{alerter: "rahacloud", want: []string{"hourly"}},
	}

	for _, tc := range tests {
		if got := ReportsFor(tc.alerter, reports); !slices.Equal(got, tc.want) {
			t.Errorf("ReportsFor(%s) = %v, want %v", tc.alerter, got, tc.want)
		}
	}
}

func TestReportConfigReceivers(t *testing.T) {
	alerters := map[string]AlerterConfig{
		"chat":     {Enabled: true},
		"email":    {Enabled: true, Kinds: []domain.Kind{domain.KindReport}},
		"pager":    {Enabled: true, Kinds: []domain.Kind{domain.KindFailure}},
		"disabled": {Enabled: false},
	}

	tests := []struct {
		name     string
		alerters []string
		want     []string
	}{
		{name: "every enabled alerter that takes reports", want: []string{"chat", "email"}},
		{name: "only the listed ones", alerters: []string{"email", "disabled"}, want: []string{"email"}},
		{name: "none when every listed one is disabled", alerters: []string{"disabled"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ReportConfig{Name: "daily", Alerters: tc.alerters}.Receivers(alerters)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Receivers = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoadKindsFromEnv(t *testing.T) {
	tests := []struct {
		value string
		want  []domain.Kind
	}{
		{value: "report", want: []domain.Kind{domain.KindReport}},
		{value: "failure,report", want: []domain.Kind{domain.KindFailure, domain.KindReport}},
		{value: " failure , recovery ,", want: []domain.Kind{domain.KindFailure, domain.KindRecovery}},
	}

	for _, tc := range tests {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("JOGHD_ALERTERS__TEAM_CHAT__KINDS", tc.value)

			cfg, err := Load(writeConfig(t, minimalConfig+`
[alerters.team_chat]
type = "telegram"
enabled = true
bot_token = "t"
chat_id = "c"
kinds = ["reminder"]
`))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			if got := cfg.Alerters["team_chat"].Kinds; !slices.Equal(got, tc.want) {
				t.Errorf("kinds = %v, want %v", got, tc.want)
			}
		})
	}
}
