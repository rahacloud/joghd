package alerter

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"resty.dev/v3"

	"github.com/rahacloud/joghd/internal/domain"
)

const (
	mattermostColorFailure     = "#D24B4E"
	mattermostColorRecovery    = "#3DB887"
	mattermostColorReminder    = "#F2B622"
	mattermostColorCertificate = "#E8833A"
	mattermostColorReport      = "#1C58D9"
)

type mattermostField struct {
	Title string `json:"title"`
	Value string `json:"value"`
	Short bool   `json:"short"`
}

type mattermostAttachment struct {
	Fallback string            `json:"fallback"`
	Color    string            `json:"color"`
	Title    string            `json:"title"`
	Text     string            `json:"text,omitzero"`
	Fields   []mattermostField `json:"fields,omitzero"`
	Footer   string            `json:"footer,omitzero"`
}

type mattermostPayload struct {
	Channel     string                 `json:"channel,omitzero"`
	Username    string                 `json:"username,omitzero"`
	IconURL     string                 `json:"icon_url,omitzero"`
	Text        string                 `json:"text,omitzero"`
	Attachments []mattermostAttachment `json:"attachments"`
}

// MattermostAlerter sends alerts and reports via a Mattermost incoming webhook.
type MattermostAlerter struct {
	client     *resty.Client
	name       string
	webhookURL string
	channel    string
	username   string
	iconURL    string
}

// NewMattermostAlerter creates a new Mattermost alerter instance. The
// channel/username/iconURL arguments override the webhook defaults and
// may be empty.
func NewMattermostAlerter(name, webhookURL, channel, username, iconURL string, timeout time.Duration, opts ...Option) *MattermostAlerter {
	client := applyOptions(withJSONv2(resty.New().SetTimeout(timeout)), opts)

	return &MattermostAlerter{
		client:     client,
		name:       name,
		webhookURL: webhookURL,
		channel:    channel,
		username:   username,
		iconURL:    iconURL,
	}
}

// Send sends an alert via Mattermost.
func (m *MattermostAlerter) Send(ctx context.Context, alert domain.Alert) error {
	return m.post(ctx, buildMattermostAttachment(alert))
}

// SendReport sends a report via Mattermost.
func (m *MattermostAlerter) SendReport(ctx context.Context, report domain.Report) error {
	return m.post(ctx, buildMattermostReport(report))
}

// post sends one attachment to the webhook.
func (m *MattermostAlerter) post(ctx context.Context, attachment mattermostAttachment) error {
	payload := mattermostPayload{
		Channel:     m.channel,
		Username:    m.username,
		IconURL:     m.iconURL,
		Attachments: []mattermostAttachment{attachment},
	}

	resp, err := m.client.R().
		SetContext(ctx).
		SetBody(payload).
		Post(m.webhookURL)

	if err != nil {
		return fmt.Errorf("sending mattermost webhook: %w", err)
	}

	defer releaseBody(resp)

	if resp.StatusCode() != http.StatusOK {
		return fmt.Errorf("mattermost webhook error: status %d, body: %s", resp.StatusCode(), resp.String())
	}

	return nil
}

// Name returns the alerter name in the form "mattermost:<instance>".
func (m *MattermostAlerter) Name() string {
	return "mattermost:" + m.name
}

func buildMattermostAttachment(alert domain.Alert) mattermostAttachment {
	heading := title(alert)

	var color string

	switch {
	case alert.Type == domain.AlertTypeRecovery:
		color = mattermostColorRecovery
	case alert.Result.CertExpiring():
		color = mattermostColorCertificate
	case alert.Type == domain.AlertTypeReminder:
		color = mattermostColorReminder
	default:
		color = mattermostColorFailure
	}

	fields := []mattermostField{{Title: "URL", Value: fmt.Sprintf("`%s`", alert.Target.URL), Short: false}}

	// A TCP connect has no status codes to compare.
	if alert.Target.IsTCP() {
		fields = append(fields, mattermostField{
			Title: "Check", Value: fmt.Sprintf("TCP connect to `%s`", alert.Target.TCPAddress()), Short: false,
		})
	} else if alert.Result.CertExpiring() {
		fields = append(fields, mattermostField{
			Title: "Status", Value: fmt.Sprintf("%d, the service is up", alert.Result.ActualStatus), Short: false,
		})
	} else {
		fields = append(fields,
			mattermostField{Title: "Expected", Value: fmt.Sprintf("%d", alert.Target.ExpectedStatus), Short: true},
			mattermostField{Title: "Actual", Value: fmt.Sprintf("%d", alert.Result.ActualStatus), Short: true},
		)
	}

	fields = append(fields,
		mattermostField{Title: "Latency", Value: alert.Result.Latency.Round(time.Millisecond).String(), Short: true},
		mattermostField{Title: "Attempts", Value: fmt.Sprintf("%d", alert.Result.Attempts), Short: true},
	)

	if alert.Target.Company != "" {
		fields = append(fields, mattermostField{Title: "Company", Value: alert.Target.Company, Short: true})
	}
	if alert.Target.Contact != "" {
		fields = append(fields, mattermostField{Title: "Contact", Value: alert.Target.Contact, Short: true})
	}

	var text string
	if alert.Result.Error != nil && (alert.Type == domain.AlertTypeFailure || alert.Type == domain.AlertTypeReminder) {
		text = fmt.Sprintf("```\n%s\n```", alert.Result.Error.Error())
	}

	return mattermostAttachment{
		Fallback: heading,
		Color:    color,
		Title:    heading,
		Text:     text,
		Fields:   fields,
		Footer:   fmt.Sprintf("%s • %s", alert.Timestamp.Format("2006-01-02 15:04:05 MST"), alert.ID),
	}
}

// buildMattermostReport renders a report as an attachment whose text is
// Markdown and whose fields carry the summary.
func buildMattermostReport(report domain.Report) mattermostAttachment {
	view := buildReportView(report)

	var text strings.Builder

	fmt.Fprintf(&text, "%s\n_%s_", view.Alive, view.Period)

	if len(view.Lines) > 0 {
		text.WriteString("\n")

		for _, l := range view.Lines {
			fmt.Fprintf(&text, "\n- %s **%s** — %s", l.Icon, l.Name, l.Detail)
		}
	}

	fields := make([]mattermostField, 0, len(view.Summary))
	for _, f := range view.Summary {
		fields = append(fields, mattermostField{Title: f.Label, Value: f.Value, Short: true})
	}

	return mattermostAttachment{
		Fallback: view.Title,
		Color:    mattermostColorReport,
		Title:    view.Title,
		Text:     text.String(),
		Fields:   fields,
		Footer:   view.Footer,
	}
}
