package alerter

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"

	"resty.dev/v3"

	"github.com/rahacloud/joghd/internal/domain"
)

const sadOwlArt = "<pre>" +
	" ,___,\n" +
	" (x,x)\n" +
	" /)_)\n" +
	"  \"\"\"" +
	"</pre>"

const happyOwlArt = "<pre>" +
	" ,___,\n" +
	" (^,^)\n" +
	" /)_)\n" +
	"  \"\"\"" +
	"</pre>"

type sendMessageRequest struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode"`
}

type telegramResponse struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
	ErrorCode   int    `json:"error_code"`
}

// TelegramAlerter sends alerts and reports via Telegram Bot API.
type TelegramAlerter struct {
	client *resty.Client
	name   string
	chatID string
}

// NewTelegramAlerter creates a new Telegram alerter instance. The name
// is an operator-chosen label used in logs and error messages.
func NewTelegramAlerter(name, botToken, chatID string, timeout time.Duration, opts ...Option) *TelegramAlerter {
	client := applyOptions(withJSONv2(resty.New().
		SetBaseURL(fmt.Sprintf("https://api.telegram.org/bot%s", botToken)).
		SetTimeout(timeout)), opts)

	return &TelegramAlerter{
		client: client,
		name:   name,
		chatID: chatID,
	}
}

// Send sends an alert via Telegram.
func (t *TelegramAlerter) Send(ctx context.Context, alert domain.Alert) error {
	return t.sendMessage(ctx, formatTelegramMessage(alert))
}

// SendReport sends a report via Telegram.
func (t *TelegramAlerter) SendReport(ctx context.Context, report domain.Report) error {
	return t.sendMessage(ctx, formatTelegramReport(report))
}

// sendMessage posts one HTML-formatted message to the chat.
func (t *TelegramAlerter) sendMessage(ctx context.Context, text string) error {
	var result telegramResponse

	resp, err := t.client.R().
		SetContext(ctx).
		SetBody(sendMessageRequest{
			ChatID:    t.chatID,
			Text:      text,
			ParseMode: "HTML",
		}).
		SetResult(&result).
		// Error responses carry the same shape; without this resty leaves
		// them undecoded and the reason for the failure is lost.
		SetResultError(&result).
		Post("/sendMessage")

	if err != nil {
		return fmt.Errorf("sending telegram message: %w", err)
	}

	defer releaseBody(resp)

	if resp.StatusCode() != http.StatusOK || !result.OK {
		description := result.Description
		if description == "" {
			description = strings.TrimSpace(resp.String())
		}

		return fmt.Errorf("telegram API error: http status %d, error_code %d: %s",
			resp.StatusCode(), result.ErrorCode, description)
	}

	return nil
}

// Name returns the alerter name in the form "telegram:<instance>".
func (t *TelegramAlerter) Name() string {
	return "telegram:" + t.name
}

func formatTelegramMessage(alert domain.Alert) string {
	company := alert.Target.Company
	contact := alert.Target.Contact

	var header string
	var owlArt string

	switch alert.Type {
	case domain.AlertTypeRecovery:
		header = fmt.Sprintf(""+
			"🟢 <b>RECOVERED</b>\n"+
			"<b>%s</b>",
			alert.Target.Name,
		)
		owlArt = happyOwlArt
	case domain.AlertTypeReminder:
		header = fmt.Sprintf(""+
			"🟡 <b>STILL DOWN</b>\n"+
			"<b>%s</b>",
			alert.Target.Name,
		)
		owlArt = sadOwlArt
	default:
		header = fmt.Sprintf(""+
			"🔴 <b>FAILURE</b>\n"+
			"<b>%s</b>",
			alert.Target.Name,
		)
		owlArt = sadOwlArt
	}

	// A TCP connect has no status codes to compare.
	outcome := fmt.Sprintf("📊 <b>Expected:</b> %d → <b>Actual:</b> %d",
		alert.Target.ExpectedStatus, alert.Result.ActualStatus)
	if alert.Target.IsTCP() {
		outcome = fmt.Sprintf("🔌 <b>TCP connect</b> to <code>%s</code>", alert.Target.TCPAddress())
	}

	details := fmt.Sprintf(""+
		"🔗 <code>%s</code>\n\n"+
		"%s\n"+
		"⏱ <b>Latency:</b> %s\n"+
		"🔄 <b>Attempts:</b> %d\n\n"+
		"🕐 <i>%s</i>\n"+
		"🆔 <code>%s</code>",
		alert.Target.URL,
		outcome,
		alert.Result.Latency.Round(time.Millisecond),
		alert.Result.Attempts,
		alert.Timestamp.Format("2006-01-02 15:04:05 MST"),
		alert.ID,
	)

	msg := header + "\n" + owlArt + "\n<blockquote>" + details + "</blockquote>"

	if alert.Result.Error != nil && (alert.Type == domain.AlertTypeFailure || alert.Type == domain.AlertTypeReminder) {
		msg += fmt.Sprintf("\n\n⚠️ <tg-spoiler>%s</tg-spoiler>", alert.Result.Error.Error())
	}

	var footer string
	if company != "" {
		footer += fmt.Sprintf("\n🏢 %s", company)
	}
	if contact != "" {
		footer += fmt.Sprintf("\n👤 %s", contact)
	}
	if footer != "" {
		msg += "\n\n<blockquote>" + footer + "\n</blockquote>"
	}

	return msg
}

// formatTelegramReport renders a report in Telegram's HTML. Names come from the
// configuration and are escaped, so a target called "a<b" cannot break the
// markup and make the Bot API refuse the message.
func formatTelegramReport(report domain.Report) string {
	view := buildReportView(report)

	var b strings.Builder

	fmt.Fprintf(&b, "<b>%s</b>\n%s\n<i>%s</i>", html.EscapeString(view.Title), html.EscapeString(view.Alive),
		html.EscapeString(view.Period))

	if len(view.Summary) > 0 {
		b.WriteString("\n\n<blockquote>")

		for i, f := range view.Summary {
			if i > 0 {
				b.WriteString("\n")
			}

			fmt.Fprintf(&b, "<b>%s:</b> %s", f.Label, html.EscapeString(f.Value))
		}

		b.WriteString("</blockquote>")
	}

	if len(view.Lines) > 0 {
		b.WriteString("\n")

		for _, l := range view.Lines {
			fmt.Fprintf(&b, "\n%s <b>%s</b> — %s", l.Icon, html.EscapeString(l.Name), html.EscapeString(l.Detail))
		}
	}

	fmt.Fprintf(&b, "\n\n🆔 <code>%s</code>", html.EscapeString(view.Footer))

	return b.String()
}
