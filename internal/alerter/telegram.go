package alerter

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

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

// telegramMessageLimit is the longest text, in UTF-16 code units, that the
// Bot API's sendMessage accepts after it parses the entities.
const telegramMessageLimit = 4096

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

// SendReport sends a report via Telegram, in as many messages as the Bot
// API's length limit needs.
func (t *TelegramAlerter) SendReport(ctx context.Context, report domain.Report) error {
	messages := formatTelegramReport(report)

	for i, text := range messages {
		if err := t.sendMessage(ctx, text); err != nil {
			return fmt.Errorf("report message %d of %d: %w", i+1, len(messages), err)
		}
	}

	return nil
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

	icon, words := heading(alert)
	header := fmt.Sprintf("%s <b>%s</b>\n<b>%s</b>", icon, words, alert.Target.Name)

	owlArt := sadOwlArt
	if alert.Type == domain.AlertTypeRecovery {
		owlArt = happyOwlArt
	}

	// A TCP connect has no status codes to compare.
	outcome := fmt.Sprintf("📊 <b>Expected:</b> %d → <b>Actual:</b> %d",
		alert.Target.ExpectedStatus, alert.Result.ActualStatus)
	if alert.Target.IsTCP() {
		outcome = fmt.Sprintf("🔌 <b>TCP connect</b> to <code>%s</code>", alert.Target.TCPAddress())
	}
	// Two equal status codes under an alert read as a contradiction: say what
	// is wrong, and that the target still answers.
	if alert.Type != domain.AlertTypeRecovery && alert.Result.CertExpiring() {
		outcome = fmt.Sprintf("📜 <b>%s</b>\n✅ <b>The service is up:</b> %d",
			html.EscapeString(alert.Result.Error.Error()), alert.Result.ActualStatus)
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

	if alert.Result.Error != nil && alert.Type != domain.AlertTypeRecovery && !alert.Result.CertExpiring() {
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
//
// A full report of many targets is longer than one message may be, so the
// target lines are split over several messages at line boundaries. Each one
// is valid HTML on its own, every one after the first starts with the title,
// and the last one carries the report's ID.
func formatTelegramReport(report domain.Report) []string {
	view := buildReportView(report)

	var head strings.Builder

	fmt.Fprintf(&head, "<b>%s</b>\n%s\n<i>%s</i>", html.EscapeString(view.Title), html.EscapeString(view.Alive),
		html.EscapeString(view.Period))

	if len(view.Summary) > 0 {
		head.WriteString("\n\n<blockquote>")

		for i, f := range view.Summary {
			if i > 0 {
				head.WriteString("\n")
			}

			fmt.Fprintf(&head, "<b>%s:</b> %s", f.Label, html.EscapeString(f.Value))
		}

		head.WriteString("</blockquote>")
	}

	if len(view.Lines) > 0 {
		head.WriteString("\n")
	}

	continued := fmt.Sprintf("<b>%s</b> <i>(continued)</i>\n", html.EscapeString(view.Title))
	footer := fmt.Sprintf("\n\n🆔 <code>%s</code>", html.EscapeString(view.Footer))

	var messages []string

	current := head.String()

	for _, l := range view.Lines {
		line := fmt.Sprintf("\n%s <b>%s</b> — %s", l.Icon, html.EscapeString(l.Name), html.EscapeString(l.Detail))

		if telegramLen(current)+telegramLen(line) > telegramMessageLimit {
			messages = append(messages, current)
			current = continued
		}

		current += line
	}

	if telegramLen(current)+telegramLen(footer) > telegramMessageLimit {
		messages = append(messages, current)
		current = continued
	}

	return append(messages, current+footer)
}

// telegramLen counts s the way the Bot API counts a message's length, in
// UTF-16 code units. It counts the HTML markup too, which the API strips
// before it counts, so the result is never less than the API's.
func telegramLen(s string) int {
	n := 0

	for _, r := range s {
		n += utf16.RuneLen(r)
	}

	return n
}
