package alerter

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wneessen/go-mail"

	"github.com/rahacloud/joghd/internal/domain"
)

// fakeSMTP is a minimal SMTP server that records the mail it accepts. It
// offers AUTH PLAIN only, and STARTTLS when startTLS is set.
type fakeSMTP struct {
	listener net.Listener
	tls      *tls.Config
	startTLS bool

	mu   sync.Mutex
	auth string
	from string
	to   []string
	data string
}

// testTLS returns a server certificate and a client configuration that
// trusts it, both taken from an httptest TLS server.
func testTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()

	srv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)

	transport, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatal("httptest client has no *http.Transport")
	}

	server = &tls.Config{Certificates: srv.TLS.Certificates, MinVersion: tls.VersionTLS12}
	client = &tls.Config{RootCAs: transport.TLSClientConfig.RootCAs, ServerName: "example.com", MinVersion: tls.VersionTLS12}

	return server, client
}

// startFakeSMTP serves on a local port. With implicitTLS the listener speaks
// TLS from the first byte.
func startFakeSMTP(t *testing.T, serverTLS *tls.Config, implicitTLS, startTLS bool) *fakeSMTP {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	if implicitTLS {
		ln = tls.NewListener(ln, serverTLS)
	}
	t.Cleanup(func() { _ = ln.Close() })

	f := &fakeSMTP{listener: ln, tls: serverTLS, startTLS: startTLS}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			go f.serve(conn)
		}
	}()

	return f
}

func (f *fakeSMTP) port() int {
	addr, _ := f.listener.Addr().(*net.TCPAddr)

	return addr.Port
}

func (f *fakeSMTP) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()

	tp := textproto.NewConn(conn)
	_ = tp.PrintfLine("220 fake ESMTP")

	_, encrypted := conn.(*tls.Conn)

	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}

		verb, arg, _ := strings.Cut(line, " ")

		switch strings.ToUpper(verb) {
		case "EHLO", "HELO":
			_ = tp.PrintfLine("250-fake")
			if f.startTLS && !encrypted {
				_ = tp.PrintfLine("250-STARTTLS")
			}
			_ = tp.PrintfLine("250 AUTH PLAIN")
		case "STARTTLS":
			_ = tp.PrintfLine("220 go ahead")

			tlsConn := tls.Server(conn, f.tls)
			if err := tlsConn.Handshake(); err != nil {
				return
			}

			conn, encrypted = tlsConn, true
			tp = textproto.NewConn(conn)
		case "AUTH":
			_, initial, _ := strings.Cut(arg, " ")

			decoded, err := base64.StdEncoding.DecodeString(initial)
			if err != nil {
				_ = tp.PrintfLine("501 bad encoding")

				continue
			}

			f.mu.Lock()
			f.auth = string(decoded)
			f.mu.Unlock()
			_ = tp.PrintfLine("235 ok")
		case "MAIL":
			f.mu.Lock()
			f.from = arg
			f.mu.Unlock()
			_ = tp.PrintfLine("250 ok")
		case "RCPT":
			f.mu.Lock()
			f.to = append(f.to, arg)
			f.mu.Unlock()
			_ = tp.PrintfLine("250 ok")
		case "DATA":
			_ = tp.PrintfLine("354 go ahead")

			data, err := tp.ReadDotLines()
			if err != nil {
				return
			}

			f.mu.Lock()
			f.data = strings.Join(data, "\n")
			f.mu.Unlock()
			_ = tp.PrintfLine("250 queued")
		case "QUIT":
			_ = tp.PrintfLine("221 bye")

			return
		default:
			_ = tp.PrintfLine("250 ok")
		}
	}
}

func (f *fakeSMTP) snapshot() (auth, from string, to []string, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.auth, f.from, append([]string(nil), f.to...), f.data
}

func TestSMTPAlerterSend(t *testing.T) {
	serverTLS, clientTLS := testTLS(t)

	tests := []struct {
		name        string
		mode        SMTPTLS
		auth        string
		implicitTLS bool
		startTLS    bool
	}{
		{name: "no tls with plain auth", mode: SMTPTLSNone, auth: "plain-noenc"},
		{name: "starttls with auto auth", mode: SMTPTLSStartTLS, auth: "auto", startTLS: true},
		// auto must still pick PLAIN: the connection is encrypted even though
		// joghd, not go-mail, did the handshake.
		{name: "implicit tls with auto auth", mode: SMTPTLSImplicit, auth: "auto", implicitTLS: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := startFakeSMTP(t, serverTLS, tc.implicitTLS, tc.startTLS)

			a, err := NewSMTPAlerter("ops", SMTPConfig{
				Host:      "127.0.0.1",
				Port:      srv.port(),
				TLS:       tc.mode,
				Auth:      tc.auth,
				Username:  "joghd",
				Password:  "s3cret",
				From:      "joghd@example.com",
				To:        []string{"oncall@example.com", "ops@example.com"},
				Timeout:   5 * time.Second,
				tlsConfig: clientTLS,
			})
			if err != nil {
				t.Fatalf("NewSMTPAlerter: %v", err)
			}

			if err := a.Send(t.Context(), alertFor("Acme")); err != nil {
				t.Fatalf("Send: %v", err)
			}

			auth, from, to, data := srv.snapshot()

			if want := "\x00joghd\x00s3cret"; auth != want {
				t.Errorf("auth = %q, want %q", auth, want)
			}
			if !strings.Contains(from, "<joghd@example.com>") {
				t.Errorf("MAIL FROM = %q", from)
			}
			if len(to) != 2 {
				t.Errorf("RCPT TO = %v, want two recipients", to)
			}
			for _, want := range []string{"Subject:", "https://api.example.com/health", "Acme", "status mismatch"} {
				if !strings.Contains(data, want) {
					t.Errorf("message does not contain %q:\n%s", want, data)
				}
			}
		})
	}
}

// STARTTLS is mandatory: a server that does not offer it must not receive
// the credentials in plain text.
func TestSMTPAlerterRequiresStartTLS(t *testing.T) {
	serverTLS, clientTLS := testTLS(t)
	srv := startFakeSMTP(t, serverTLS, false, false)

	a, err := NewSMTPAlerter("ops", SMTPConfig{
		Host:      "127.0.0.1",
		Port:      srv.port(),
		TLS:       SMTPTLSStartTLS,
		Auth:      "plain",
		Username:  "joghd",
		Password:  "s3cret",
		From:      "joghd@example.com",
		To:        []string{"oncall@example.com"},
		Timeout:   5 * time.Second,
		tlsConfig: clientTLS,
	})
	if err != nil {
		t.Fatalf("NewSMTPAlerter: %v", err)
	}

	if err := a.Send(t.Context(), alertFor("")); err == nil {
		t.Fatal("expected an error from a server without STARTTLS")
	}

	if auth, _, _, _ := srv.snapshot(); auth != "" {
		t.Errorf("credentials were sent without TLS: %q", auth)
	}
}

func TestNewSMTPAlerterRejectsHTTPProxy(t *testing.T) {
	_, err := NewSMTPAlerter("ops", SMTPConfig{
		Host:  "smtp.example.com",
		TLS:   SMTPTLSStartTLS,
		From:  "joghd@example.com",
		To:    []string{"oncall@example.com"},
		Proxy: "http://127.0.0.1:3128",
	})
	if err == nil {
		t.Fatal("expected an error for an HTTP proxy")
	}
}

func TestParseSMTPAuth(t *testing.T) {
	tests := []struct {
		name    string
		want    mail.SMTPAuthType
		wantErr bool
	}{
		{name: "", want: mail.SMTPAuthNoAuth},
		{name: "auto", want: mail.SMTPAuthAutoDiscover},
		{name: "PLAIN", want: mail.SMTPAuthPlain},
		{name: "login", want: mail.SMTPAuthLogin},
		{name: "scram-sha-256", want: mail.SMTPAuthSCRAMSHA256},
		{name: "custom", wantErr: true},
		{name: "carrier-pigeon", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSMTPAuth(tc.name)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %q", got)
				}

				return
			}
			if err != nil {
				t.Fatalf("ParseSMTPAuth: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSMTPTLSDefaultPort(t *testing.T) {
	for mode, want := range map[SMTPTLS]int{
		SMTPTLSStartTLS: 587,
		SMTPTLSImplicit: 465,
		SMTPTLSNone:     25,
		"bogus":         0,
	} {
		if got := mode.DefaultPort(); got != want {
			t.Errorf("%s: DefaultPort() = %d, want %d", mode, got, want)
		}
	}
}

func TestFormatSMTPBody(t *testing.T) {
	httpBody := formatSMTPBody(alertFor("Acme"))
	for _, want := range []string{"🔴 FAILURE — api", "Expected: 200", "Actual:   500", "Attempts: 3", "Company:  Acme", "Contact:  @oncall", "status mismatch"} {
		if !strings.Contains(httpBody, want) {
			t.Errorf("http body does not contain %q:\n%s", want, httpBody)
		}
	}

	tcp := domain.NewRecoveryAlert(domain.CheckResult{
		Target:  domain.Target{Name: "db", URL: "tcp://db.example.com:5432"},
		Success: true,
		Error:   errors.New("must not be shown on recovery"),
	})

	tcpBody := formatSMTPBody(tcp)
	if !strings.Contains(tcpBody, "Check:    TCP connect to db.example.com:5432") {
		t.Errorf("tcp body does not name the connect check:\n%s", tcpBody)
	}
	if strings.Contains(tcpBody, "Expected:") || strings.Contains(tcpBody, "must not be shown") {
		t.Errorf("tcp recovery body shows a status or an error:\n%s", tcpBody)
	}
	if !strings.HasPrefix(formatSMTPSubject(tcp), "🟢 RECOVERED") {
		t.Errorf("subject = %q", formatSMTPSubject(tcp))
	}
}
