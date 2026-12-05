package alerter

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/wneessen/go-mail"

	"github.com/rahacloud/joghd/internal/domain"
	"github.com/rahacloud/joghd/internal/proxy"
)

// SMTPTLS selects how an [SMTPAlerter] encrypts its connection.
type SMTPTLS string

// Encryption modes accepted by smtp alerters.
const (
	// SMTPTLSStartTLS connects in plain text and requires STARTTLS before
	// anything else is sent. It is the default.
	SMTPTLSStartTLS SMTPTLS = "starttls"
	// SMTPTLSImplicit speaks TLS from the first byte (SMTPS).
	SMTPTLSImplicit SMTPTLS = "tls"
	// SMTPTLSNone never encrypts. Use it only for a relay on a trusted network.
	SMTPTLSNone SMTPTLS = "none"
)

// DefaultPort returns the conventional port for the mode: 587 for STARTTLS,
// 465 for implicit TLS and 25 for no TLS. It returns 0 for an unknown mode.
func (m SMTPTLS) DefaultPort() int {
	switch m {
	case SMTPTLSStartTLS:
		return mail.DefaultPortTLS
	case SMTPTLSImplicit:
		return mail.DefaultPortSSL
	case SMTPTLSNone:
		return mail.DefaultPort
	default:
		return 0
	}
}

// ParseSMTPAuth resolves an SMTP authentication mechanism name such as
// "auto", "plain", "login", "cram-md5" or "scram-sha-256". An empty name means
// no authentication.
func ParseSMTPAuth(name string) (mail.SMTPAuthType, error) {
	if name == "" {
		return mail.SMTPAuthNoAuth, nil
	}

	var auth mail.SMTPAuthType
	if err := auth.UnmarshalString(name); err != nil {
		return "", fmt.Errorf("unknown smtp auth mechanism %q", name)
	}

	// A custom mechanism needs code, not configuration.
	if auth == mail.SMTPAuthCustom {
		return "", fmt.Errorf("smtp auth mechanism %q cannot be configured", name)
	}

	return auth, nil
}

// SMTPConfig holds the settings of an [SMTPAlerter].
type SMTPConfig struct {
	Host string
	// Port zero selects the default port of TLS.
	Port int
	TLS  SMTPTLS

	// Auth is a mechanism name for [ParseSMTPAuth]. Username and Password
	// are the credentials it uses.
	Auth     string
	Username string
	Password string

	From string
	To   []string

	Timeout time.Duration

	// Proxy is a proxy setting. SMTP is not HTTP, so only a SOCKS5 proxy or
	// none can carry it; an empty setting dials directly.
	Proxy string

	// tlsConfig replaces the default TLS configuration. Tests use it to
	// trust a self-signed certificate.
	tlsConfig *tls.Config
}

// SMTPAlerter sends alerts and reports as plain-text email through an SMTP server.
type SMTPAlerter struct {
	client *mail.Client
	name   string
	from   string
	to     []string
}

// NewSMTPAlerter creates a new SMTP alerter instance. The name is an
// operator-chosen label used in logs and error messages.
func NewSMTPAlerter(name string, cfg SMTPConfig) (*SMTPAlerter, error) {
	auth, err := ParseSMTPAuth(cfg.Auth)
	if err != nil {
		return nil, err
	}

	dialer, err := proxy.Dialer(cfg.Proxy, &net.Dialer{})
	if err != nil {
		return nil, err
	}

	port := cfg.Port
	if port == 0 {
		port = cfg.TLS.DefaultPort()
	}

	tlsConfig := cfg.tlsConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	}

	opts := []mail.Option{
		mail.WithPort(port),
		mail.WithTimeout(cfg.Timeout),
		mail.WithTLSConfig(tlsConfig),
		mail.WithSMTPAuth(auth),
		mail.WithUsername(cfg.Username),
		mail.WithPassword(cfg.Password),
	}

	switch cfg.TLS {
	case SMTPTLSStartTLS:
		opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory), mail.WithDialContextFunc(dialer.DialContext))
	case SMTPTLSImplicit:
		// go-mail does no TLS on a connection from a custom dialer, so the
		// dialer does the handshake. The opportunistic policy then finds a
		// TLS connection without STARTTLS on offer and records it as
		// encrypted, which auth = "auto" needs to consider PLAIN and LOGIN.
		opts = append(opts, mail.WithTLSPolicy(mail.TLSOpportunistic),
			mail.WithDialContextFunc(implicitTLSDialer(dialer, tlsConfig)))
	case SMTPTLSNone:
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS), mail.WithDialContextFunc(dialer.DialContext))
	default:
		return nil, fmt.Errorf("unknown smtp tls mode %q", cfg.TLS)
	}

	client, err := mail.NewClient(cfg.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("creating smtp client: %w", err)
	}

	return &SMTPAlerter{
		client: client,
		name:   name,
		from:   cfg.From,
		to:     cfg.To,
	}, nil
}

// implicitTLSDialer wraps dialer so that every connection completes a TLS
// handshake before the SMTP greeting is read.
func implicitTLSDialer(dialer proxy.ContextDialer, config *tls.Config) mail.DialContextFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}

		tlsConn := tls.Client(conn, config)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()

			return nil, fmt.Errorf("tls handshake: %w", err)
		}

		return tlsConn, nil
	}
}

// Send sends an alert as one email to every recipient.
func (s *SMTPAlerter) Send(ctx context.Context, alert domain.Alert) error {
	return s.sendMail(ctx, formatSMTPSubject(alert), formatSMTPBody(alert), alert.Timestamp)
}

// SendReport sends a report as one email to every recipient.
func (s *SMTPAlerter) SendReport(ctx context.Context, report domain.Report) error {
	return s.sendMail(ctx, buildReportView(report).Title, formatSMTPReport(report), report.Timestamp)
}

// sendMail sends one plain-text email to every recipient.
func (s *SMTPAlerter) sendMail(ctx context.Context, subject, body string, date time.Time) error {
	msg := mail.NewMsg()

	if err := msg.From(s.from); err != nil {
		return fmt.Errorf("setting smtp sender: %w", err)
	}
	if err := msg.To(s.to...); err != nil {
		return fmt.Errorf("setting smtp recipients: %w", err)
	}

	msg.Subject(subject)
	msg.SetDateWithValue(date)
	msg.SetMessageID()
	msg.SetBodyString(mail.TypeTextPlain, body)

	if err := s.client.DialAndSendWithContext(ctx, msg); err != nil {
		return fmt.Errorf("sending smtp mail: %w", err)
	}

	return nil
}

// Name returns the alerter name in the form "smtp:<instance>".
func (s *SMTPAlerter) Name() string {
	return "smtp:" + s.name
}

func formatSMTPSubject(alert domain.Alert) string {
	switch alert.Type {
	case domain.AlertTypeRecovery:
		return fmt.Sprintf("🟢 RECOVERED — %s", alert.Target.Name)
	case domain.AlertTypeReminder:
		return fmt.Sprintf("🟡 STILL DOWN — %s", alert.Target.Name)
	default:
		return fmt.Sprintf("🔴 FAILURE — %s", alert.Target.Name)
	}
}

func formatSMTPBody(alert domain.Alert) string {
	var b strings.Builder

	line := func(label, value string) {
		fmt.Fprintf(&b, "%-9s %s\n", label+":", value)
	}

	fmt.Fprintf(&b, "%s\n\n", formatSMTPSubject(alert))

	line("URL", alert.Target.URL)

	// A TCP connect has no status codes to compare.
	if alert.Target.IsTCP() {
		line("Check", "TCP connect to "+alert.Target.TCPAddress())
	} else {
		line("Expected", strconv.Itoa(alert.Target.ExpectedStatus))
		line("Actual", strconv.Itoa(alert.Result.ActualStatus))
	}

	line("Latency", alert.Result.Latency.Round(time.Millisecond).String())
	line("Attempts", strconv.Itoa(alert.Result.Attempts))

	if alert.Target.Company != "" {
		line("Company", alert.Target.Company)
	}
	if alert.Target.Contact != "" {
		line("Contact", alert.Target.Contact)
	}

	if alert.Result.Error != nil && (alert.Type == domain.AlertTypeFailure || alert.Type == domain.AlertTypeReminder) {
		fmt.Fprintf(&b, "\nError:\n%s\n", alert.Result.Error.Error())
	}

	fmt.Fprintf(&b, "\n%s • %s\n", alert.Timestamp.Format("2006-01-02 15:04:05 MST"), alert.ID)

	return b.String()
}

// formatSMTPReport renders a report as plain text.
func formatSMTPReport(report domain.Report) string {
	view := buildReportView(report)

	var b strings.Builder

	fmt.Fprintf(&b, "%s\n\n%s\n%s\n", view.Title, view.Alive, view.Period)

	if len(view.Summary) > 0 {
		b.WriteString("\n")

		for _, f := range view.Summary {
			fmt.Fprintf(&b, "%-15s %s\n", f.Label+":", f.Value)
		}
	}

	if len(view.Lines) > 0 {
		b.WriteString("\n")

		for _, l := range view.Lines {
			fmt.Fprintf(&b, "%s %s — %s\n", l.Icon, l.Name, l.Detail)
		}
	}

	fmt.Fprintf(&b, "\n%s\n", view.Footer)

	return b.String()
}
