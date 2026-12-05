package alerter

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/rahacloud/joghd/internal/domain"
)

// testReport covers the period 2026-12-04 to 2026-12-05 in Madrid, with one
// target of each company up, down and unchecked.
func testReport(include domain.ReportInclude) domain.Report {
	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		panic(err)
	}

	now := time.Date(2026, 12, 5, 0, 0, 0, 0, madrid)

	return domain.Report{
		ID:         uuid.NewV7(),
		Name:       "daily",
		Include:    include,
		Since:      now.Add(-24 * time.Hour),
		Timestamp:  now,
		SinceStart: true,
		Targets: []domain.TargetStatus{
			{
				Target: domain.Target{Name: "api", Company: "Acme"}, Status: domain.StatusHealthy,
				Latency: 120 * time.Millisecond, Checks: 100, Failures: 3,
				LastFailure: time.Date(2026, 12, 4, 12, 30, 0, 0, time.UTC), LongestOutage: 90 * time.Second,
			},
			{
				Target: domain.Target{Name: "db<primary>", Company: "Globex"}, Status: domain.StatusUnhealthy,
				Checks: 50, Failures: 50, LastFailure: now.Add(-time.Minute), LongestOutage: 2 * time.Hour,
			},
			{Target: domain.Target{Name: "web", Company: "Acme"}, Status: domain.StatusUnknown},
		},
	}
}

func TestBuildReportViewLevels(t *testing.T) {
	tests := []struct {
		include     domain.ReportInclude
		wantSummary bool
		wantLines   bool
	}{
		{include: domain.ReportIncludeNone},
		{include: domain.ReportIncludeSummary, wantSummary: true},
		{include: domain.ReportIncludeFull, wantSummary: true, wantLines: true},
	}

	for _, tc := range tests {
		t.Run(string(tc.include), func(t *testing.T) {
			view := buildReportView(testReport(tc.include))

			if view.Title != "📋 REPORT — daily" {
				t.Errorf("Title = %q", view.Title)
			}
			if view.Alive != "Joghd is alive and watching 3 targets." {
				t.Errorf("Alive = %q", view.Alive)
			}
			if want := "2026-12-04 00:00 CET → 2026-12-05 00:00 CET (since Joghd started)"; view.Period != want {
				t.Errorf("Period = %q, want %q", view.Period, want)
			}
			if got := len(view.Summary) > 0; got != tc.wantSummary {
				t.Errorf("has summary = %v, want %v", got, tc.wantSummary)
			}
			if got := len(view.Lines) > 0; got != tc.wantLines {
				t.Errorf("has lines = %v, want %v", got, tc.wantLines)
			}
		})
	}
}

func TestBuildReportViewContent(t *testing.T) {
	view := buildReportView(testReport(domain.ReportIncludeFull))

	wantSummary := []reportField{
		{Label: "Targets", Value: "1 up, 1 down, 1 not checked yet"},
		{Label: "Checks", Value: "150"},
		{Label: "Failures", Value: "53"},
		{Label: "Longest outage", Value: "2h0m0s (db<primary>)"},
	}
	if len(view.Summary) != len(wantSummary) {
		t.Fatalf("Summary = %v, want %v", view.Summary, wantSummary)
	}
	for i, want := range wantSummary {
		if view.Summary[i] != want {
			t.Errorf("Summary[%d] = %v, want %v", i, view.Summary[i], want)
		}
	}

	// The last failure is shown in the report's zone, not in UTC.
	wantLines := []reportLine{
		{Icon: "🟢", Name: "api", Detail: "up · 120ms · 3/100 failed · last failure 2026-12-04 13:30 CET"},
		{Icon: "🔴", Name: "db<primary>", Detail: "down · 0s · 50/50 failed · last failure 2026-12-04 23:59 CET"},
		{Icon: "⚪", Name: "web", Detail: "not checked yet"},
	}
	if len(view.Lines) != len(wantLines) {
		t.Fatalf("Lines = %v, want %v", view.Lines, wantLines)
	}
	for i, want := range wantLines {
		if view.Lines[i] != want {
			t.Errorf("Lines[%d] = %v, want %v", i, view.Lines[i], want)
		}
	}
}

func TestBuildReportViewWithoutOutagesOrPreviousReport(t *testing.T) {
	r := testReport(domain.ReportIncludeSummary)
	r.SinceStart = false
	r.Targets = []domain.TargetStatus{{Target: domain.Target{Name: "api"}, Status: domain.StatusHealthy, Checks: 1}}

	view := buildReportView(r)

	if strings.Contains(view.Period, "started") {
		t.Errorf("Period = %q, want no mention of the start for a later report", view.Period)
	}
	if view.Alive != "Joghd is alive and watching 1 target." {
		t.Errorf("Alive = %q", view.Alive)
	}
	if got := view.Summary[3].Value; got != "none" {
		t.Errorf("Longest outage = %q, want none", got)
	}
}

func TestFormatOutage(t *testing.T) {
	cases := map[time.Duration]string{
		200 * time.Millisecond:       "<1s",
		1400 * time.Millisecond:      "1s",
		90*time.Minute + time.Second: "1h30m1s",
	}

	for d, want := range cases {
		if got := formatOutage(d); got != want {
			t.Errorf("formatOutage(%s) = %q, want %q", d, got, want)
		}
	}
}

// telegramReportText renders a report that fits one Telegram message.
func telegramReportText(t *testing.T, r domain.Report) string {
	t.Helper()

	messages := formatTelegramReport(r)
	if len(messages) != 1 {
		t.Fatalf("formatTelegramReport gave %d messages, want 1", len(messages))
	}

	return messages[0]
}

func TestFormatTelegramReportEscapesNames(t *testing.T) {
	msg := telegramReportText(t, testReport(domain.ReportIncludeFull))

	for _, want := range []string{"<b>📋 REPORT — daily</b>", "db&lt;primary&gt;", "<b>Checks:</b> 150", "since Joghd started"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message does not contain %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "db<primary>") {
		t.Errorf("message carries an unescaped target name:\n%s", msg)
	}
}

func TestFormatTelegramReportNone(t *testing.T) {
	msg := telegramReportText(t, testReport(domain.ReportIncludeNone))

	if strings.Contains(msg, "Checks") || strings.Contains(msg, "api") {
		t.Errorf("a none report carries counts or targets:\n%s", msg)
	}
	if !strings.Contains(msg, "Joghd is alive") {
		t.Errorf("message does not say Joghd is alive:\n%s", msg)
	}
}

// manyTargets returns a full report of n targets with long names, far more
// than one Telegram message holds.
func manyTargets(n int) domain.Report {
	r := testReport(domain.ReportIncludeFull)
	r.Targets = nil

	for i := range n {
		r.Targets = append(r.Targets, domain.TargetStatus{
			Target: domain.Target{Name: fmt.Sprintf("Production API %03d — Ünïcode ✅", i)}, Status: domain.StatusHealthy,
			Latency: 123 * time.Millisecond, Checks: 1440,
		})
	}

	return r
}

func TestFormatTelegramReportSplitsLongReports(t *testing.T) {
	r := manyTargets(200)
	messages := formatTelegramReport(r)

	if len(messages) < 2 {
		t.Fatalf("formatTelegramReport gave %d message, want the report split over several", len(messages))
	}

	all := strings.Join(messages, "\n")

	for i, msg := range messages {
		if n := telegramLen(msg); n > telegramMessageLimit {
			t.Errorf("message %d is %d UTF-16 units long, over the limit of %d", i, n, telegramMessageLimit)
		}
		if i > 0 && !strings.HasPrefix(msg, "<b>📋 REPORT — daily</b> <i>(continued)</i>") {
			t.Errorf("message %d does not start with the continued title:\n%s", i, msg)
		}
		if got := strings.Contains(msg, "🆔"); got != (i == len(messages)-1) {
			t.Errorf("message %d carries the ID: %v, want it only on the last message", i, got)
		}
	}

	if !strings.HasPrefix(messages[0], "<b>📋 REPORT — daily</b>\n") || !strings.Contains(messages[0], "<b>Checks:</b>") {
		t.Errorf("first message does not start with the title and summary:\n%s", messages[0])
	}

	for _, s := range r.Targets {
		if got := strings.Count(all, "<b>"+s.Target.Name+"</b>"); got != 1 {
			t.Errorf("target %q appears %d times, want once", s.Target.Name, got)
		}
	}
}

func TestTelegramLen(t *testing.T) {
	cases := map[string]int{
		"":     0,
		"abc":  3,
		"Ünï":  3,
		"—":    1,
		"🟢 up": 5,
		"📋\n✅": 4,
	}

	for s, want := range cases {
		if got := telegramLen(s); got != want {
			t.Errorf("telegramLen(%q) = %d, want %d", s, got, want)
		}
	}
}

func TestTelegramAlerterSendReportInParts(t *testing.T) {
	var texts []string

	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			t.Errorf("decoding request: %v", err)
		}

		texts = append(texts, req.Text)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	a := NewTelegramAlerter("raha", "token", "-100", 5*time.Second)
	a.client.SetTransport(srv.Client().Transport).SetBaseURL(srv.URL)

	r := manyTargets(200)
	if err := a.SendReport(t.Context(), r); err != nil {
		t.Fatalf("SendReport: %v", err)
	}

	want := formatTelegramReport(r)
	if len(texts) != len(want) {
		t.Fatalf("sent %d messages, want %d", len(texts), len(want))
	}
	for i := range want {
		if texts[i] != want[i] {
			t.Errorf("message %d was sent out of order or changed", i)
		}
	}
}

func TestTelegramAlerterSendReportStopsOnError(t *testing.T) {
	var calls atomic.Int32

	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`))
	}))

	a := NewTelegramAlerter("raha", "token", "-100", 5*time.Second)
	a.client.SetTransport(srv.Client().Transport).SetBaseURL(srv.URL)

	err := a.SendReport(t.Context(), manyTargets(200))
	if err == nil || !strings.Contains(err.Error(), "report message 1 of") || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("SendReport error = %v, want the first message's failure", err)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("sent %d requests, want to stop after the first failure", got)
	}
}

func TestTelegramAlerterSendReport(t *testing.T) {
	var body atomic.Value

	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body.Store(string(b))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	a := NewTelegramAlerter("raha", "token", "-100", 5*time.Second)
	a.client.SetTransport(srv.Client().Transport).SetBaseURL(srv.URL)

	if err := a.SendReport(t.Context(), testReport(domain.ReportIncludeSummary)); err != nil {
		t.Fatalf("SendReport: %v", err)
	}

	var req sendMessageRequest
	if err := json.Unmarshal([]byte(body.Load().(string)), &req); err != nil {
		t.Fatalf("decoding request: %v", err)
	}
	if req.ChatID != "-100" || req.ParseMode != "HTML" || !strings.Contains(req.Text, "REPORT — daily") {
		t.Errorf("request = %+v, want an HTML report to chat -100", req)
	}
}

func TestMattermostAlerterSendReport(t *testing.T) {
	var body atomic.Value

	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body.Store(string(b))
		_, _ = w.Write([]byte("ok"))
	}))

	transport := srv.Client().Transport

	a := NewMattermostAlerter("team", srv.URL+"/hooks/abc", "#alerts", "Joghd", "", 5*time.Second)
	a.client.SetTransport(transport)

	if err := a.SendReport(t.Context(), testReport(domain.ReportIncludeFull)); err != nil {
		t.Fatalf("SendReport: %v", err)
	}

	var payload mattermostPayload
	if err := json.Unmarshal([]byte(body.Load().(string)), &payload); err != nil {
		t.Fatalf("decoding payload: %v", err)
	}
	if payload.Channel != "#alerts" || len(payload.Attachments) != 1 {
		t.Fatalf("payload = %+v, want one attachment to #alerts", payload)
	}

	att := payload.Attachments[0]
	if att.Title != "📋 REPORT — daily" || att.Color != mattermostColorReport {
		t.Errorf("attachment title %q colour %q", att.Title, att.Color)
	}
	if !strings.Contains(att.Text, "- 🟢 **api** — up") {
		t.Errorf("attachment text has no Markdown line for api:\n%s", att.Text)
	}
	if len(att.Fields) != 4 || att.Fields[1].Title != "Checks" || att.Fields[1].Value != "150" {
		t.Errorf("fields = %+v, want the four summary fields", att.Fields)
	}
}

func TestFormatSMTPReport(t *testing.T) {
	body := formatSMTPReport(testReport(domain.ReportIncludeFull))

	for _, want := range []string{
		"📋 REPORT — daily\n\nJoghd is alive and watching 3 targets.\n",
		"Checks:         150\n",
		"Longest outage: 2h0m0s (db<primary>)\n",
		"🔴 db<primary> — down",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body does not contain %q:\n%s", want, body)
		}
	}
}

func TestSMTPAlerterSendReport(t *testing.T) {
	serverTLS, clientTLS := testTLS(t)
	srv := startFakeSMTP(t, serverTLS, false, false)

	a, err := NewSMTPAlerter("ops", SMTPConfig{
		Host:      "127.0.0.1",
		Port:      srv.port(),
		TLS:       SMTPTLSNone,
		From:      "joghd@example.com",
		To:        []string{"oncall@example.com"},
		Timeout:   5 * time.Second,
		tlsConfig: clientTLS,
	})
	if err != nil {
		t.Fatalf("NewSMTPAlerter: %v", err)
	}

	if err := a.SendReport(t.Context(), testReport(domain.ReportIncludeSummary)); err != nil {
		t.Fatalf("SendReport: %v", err)
	}

	_, _, to, data := srv.snapshot()
	if len(to) != 1 {
		t.Errorf("RCPT TO = %v, want one recipient", to)
	}
	for _, want := range []string{"Subject:", "Joghd is alive", "Failures:"} {
		if !strings.Contains(data, want) {
			t.Errorf("message does not contain %q:\n%s", want, data)
		}
	}
}

func TestCompanyFilterScopesReports(t *testing.T) {
	tests := []struct {
		name      string
		companies []string
		wantSent  bool
		wantNames []string
	}{
		{name: "catch-all gets every target", wantSent: true, wantNames: []string{"api", "db<primary>", "web"}},
		{name: "one company gets its own targets", companies: []string{"Acme"}, wantSent: true, wantNames: []string{"api", "web"}},
		{name: "a company without targets gets nothing", companies: []string{"Initech"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inner := &stubAlerter{name: "inner"}

			if err := NewCompanyFilter(inner, tc.companies).SendReport(t.Context(), testReport(domain.ReportIncludeFull)); err != nil {
				t.Fatalf("SendReport: %v", err)
			}

			if sent := len(inner.reports) == 1; sent != tc.wantSent {
				t.Fatalf("sent = %v, want %v", sent, tc.wantSent)
			}
			if !tc.wantSent {
				return
			}

			var names []string
			for _, s := range inner.reports[0].Targets {
				names = append(names, s.Target.Name)
			}
			if strings.Join(names, ",") != strings.Join(tc.wantNames, ",") {
				t.Errorf("targets = %v, want %v", names, tc.wantNames)
			}
		})
	}
}

func TestKindFilter(t *testing.T) {
	recovery := domain.NewRecoveryAlert(domain.CheckResult{Target: domain.Target{Name: "api"}, Success: true})

	tests := []struct {
		name         string
		kinds        []domain.Kind
		wantFailure  bool
		wantRecovery bool
		wantReport   bool
	}{
		{name: "empty list allows every kind", wantFailure: true, wantRecovery: true, wantReport: true},
		{name: "reports only", kinds: []domain.Kind{domain.KindReport}, wantReport: true},
		{name: "no reports", kinds: []domain.Kind{domain.KindFailure, domain.KindRecovery}, wantFailure: true, wantRecovery: true},
		{name: "failures only", kinds: []domain.Kind{domain.KindFailure}, wantFailure: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			check := func(what string, send func(Alerter) error, want bool) {
				inner := &stubAlerter{name: "inner"}
				if err := send(NewKindFilter(inner, tc.kinds)); err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				if got := inner.received.Load() == 1; got != want {
					t.Errorf("%s forwarded = %v, want %v", what, got, want)
				}
			}

			check("failure", func(a Alerter) error { return a.Send(t.Context(), alertFor("Acme")) }, tc.wantFailure)
			check("recovery", func(a Alerter) error { return a.Send(t.Context(), recovery) }, tc.wantRecovery)
			check("report", func(a Alerter) error {
				return a.SendReport(t.Context(), testReport(domain.ReportIncludeNone))
			}, tc.wantReport)
		})
	}
}

func TestReportFilter(t *testing.T) {
	inner := &stubAlerter{name: "inner"}
	f := NewReportFilter(inner, []string{"weekly"})

	daily := testReport(domain.ReportIncludeNone)
	weekly := daily
	weekly.Name = "weekly"

	for _, r := range []domain.Report{daily, weekly} {
		if err := f.SendReport(t.Context(), r); err != nil {
			t.Fatalf("SendReport: %v", err)
		}
	}
	if len(inner.reports) != 1 || inner.reports[0].Name != "weekly" {
		t.Errorf("forwarded %d reports, want only weekly", len(inner.reports))
	}

	// Alerts are not its business.
	if err := f.Send(t.Context(), alertFor("Acme")); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if inner.received.Load() != 2 {
		t.Errorf("received %d, want the alert forwarded too", inner.received.Load())
	}
	if f.Name() != "inner" {
		t.Errorf("Name = %q, want the wrapped name", f.Name())
	}
}

func TestCompositeAlerterSendReportAggregatesErrors(t *testing.T) {
	ok := &stubAlerter{name: "ok"}
	broken := &stubAlerter{name: "broken", err: errors.New("boom")}

	err := NewCompositeAlerter(broken, ok).SendReport(t.Context(), testReport(domain.ReportIncludeNone))
	if err == nil || !strings.Contains(err.Error(), "broken: boom") {
		t.Fatalf("SendReport error = %v, want broken's error", err)
	}
	if len(ok.reports) != 1 {
		t.Errorf("ok received %d reports, want 1 despite the other failing", len(ok.reports))
	}
}
