package alerter

import (
	"strings"
	"testing"
	"time"

	"github.com/rahacloud/joghd/internal/domain"
)

func certResult() domain.CheckResult {
	return domain.CheckResult{
		Target:       domain.Target{Name: "api", URL: "https://api.example.com/health", ExpectedStatus: 200},
		ActualStatus: 200,
		Attempts:     1,
		Error:        &domain.CertExpiryError{Host: "api.example.com", NotAfter: time.Now().Add(13*24*time.Hour + time.Hour)},
	}
}

// An expiring certificate is not an outage: no alerter may call it a failure
// or print two equal status codes as if they differed.
func TestAlertsDescribeExpiringCertificates(t *testing.T) {
	const reason = "certificate for api.example.com expires in 13 days"

	for wantTitle, alert := range map[string]domain.Alert{
		"CERTIFICATE EXPIRES SOON":      domain.NewFailureAlert(certResult()),
		"CERTIFICATE STILL NOT RENEWED": domain.NewReminderAlert(certResult()),
	} {
		attachment := buildMattermostAttachment(alert)
		if attachment.Color != mattermostColorCertificate {
			t.Errorf("%s: mattermost color = %q", wantTitle, attachment.Color)
		}

		mattermost := attachment.Title + "\n" + attachment.Text
		for _, f := range attachment.Fields {
			mattermost += "\n" + f.Title + ": " + f.Value
		}

		for name, msg := range map[string]string{
			"telegram":   formatTelegramMessage(alert),
			"mattermost": mattermost,
			"smtp":       formatSMTPBody(alert),
		} {
			for _, want := range []string{"🟠", wantTitle, reason, "ervice is up", "200"} {
				if !strings.Contains(msg, want) {
					t.Errorf("%s message is missing %q:\n%s", name, want, msg)
				}
			}

			for _, reject := range []string{"FAILURE", "STILL DOWN", "Expected", "tg-spoiler"} {
				if strings.Contains(msg, reject) {
					t.Errorf("%s message contains %q:\n%s", name, reject, msg)
				}
			}
		}
	}
}
