package mailer

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDryRunMailer_Send(t *testing.T) {
	dir := t.TempDir()
	m := NewDryRunMailer(dir)
	msg := Message{
		From:      "The Daily Commonplace <test@example.com>",
		To:        "reader@example.com",
		Subject:   "Test Subject",
		HTML:      "<html><body>Hello</body></html>",
		Text:      "Hello",
		IssueDate: "2026-11-20",
	}

	receipt, err := m.Send(t.Context(), msg)
	if err != nil {
		t.Fatalf("DryRunMailer.Send(%+v) error = %v", msg, err)
	}
	if receipt.Provider != "dryrun" {
		t.Errorf("DryRunMailer.Send(%q).Provider = %q, want %q", msg.IssueDate, receipt.Provider, "dryrun")
	}

	htmlPath := filepath.Join(dir, "commonplace-2026-11-20.html")
	htmlBytes, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatalf("os.ReadFile(%q) error = %v", htmlPath, err)
	}
	if !strings.Contains(string(htmlBytes), "Hello") {
		t.Errorf("os.ReadFile(%q) = %q, want substring %q", htmlPath, string(htmlBytes), "Hello")
	}
}

func TestResendMailer_Send(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if got := r.Header.Get("Authorization"); got != "Bearer re_test_123" {
				t.Errorf("Resend request Authorization header = %q, want %q", got, "Bearer re_test_123")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"email_abc123"}`)),
			}, nil
		}),
	}

	m := NewResendMailer("re_test_123", client)
	msg := Message{
		From:    "The Daily Commonplace <onboarding@resend.dev>",
		To:      "reader@example.com",
		Subject: "Hello",
		HTML:    "<p>Hi</p>",
		Text:    "Hi",
	}
	receipt, err := m.Send(t.Context(), msg)
	if err != nil {
		t.Fatalf("ResendMailer.Send(%q) error = %v", msg.To, err)
	}
	if receipt.ID != "email_abc123" {
		t.Errorf("ResendMailer.Send(%q).ID = %q, want %q", msg.To, receipt.ID, "email_abc123")
	}
}

func TestSMTPMailer_RejectsHeaderInjection(t *testing.T) {
	m := NewSMTPMailer("smtp.gmail.com", "587", "user@gmail.com", "secret")
	tests := []struct {
		name string
		msg  Message
	}{
		{
			name: "newline_in_recipient",
			msg:  Message{From: "user@gmail.com", To: "a@example.com\r\nBcc: evil@example.com"},
		},
		{
			name: "newline_in_sender",
			msg:  Message{From: "user@gmail.com\nBcc: evil@example.com", To: "a@example.com"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := m.Send(t.Context(), tc.msg); err == nil {
				t.Errorf("SMTPMailer.Send(%+v) succeeded, want error for header injection", tc.msg)
			}
		})
	}
}

func TestBuildMIMEMessage(t *testing.T) {
	raw, err := buildMIMEMessage("Sender <a@example.com>", "b@example.com", "Morning Issue", "Plain text", "<p>HTML</p>")
	if err != nil {
		t.Fatalf("buildMIMEMessage(%q, %q, %q) error = %v", "Sender <a@example.com>", "b@example.com", "Morning Issue", err)
	}
	got := string(raw)
	for _, want := range []string{"MIME-Version: 1.0", "multipart/alternative", "text/plain", "text/html", "Plain text", "<p>HTML</p>"} {
		if !strings.Contains(got, want) {
			t.Errorf("buildMIMEMessage(...) missing substring %q", want)
		}
	}
}

func TestSMTPMailer_SendSkipsDialWhenCanceled(t *testing.T) {
	dialCalled := false
	m := NewSMTPMailer("localhost", "587", "sender@example.com", "secret")
	m.dialContext = func(context.Context, string, string) (net.Conn, error) {
		dialCalled = true
		return nil, errors.New("unexpected dial")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := m.Send(ctx, Message{
		From:    "sender@example.com",
		To:      "reader@example.com",
		Subject: "Canceled before dial",
		Text:    "Plain",
		HTML:    "<p>HTML</p>",
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SMTPMailer.Send(canceled) error = %v, want %v", err, context.Canceled)
	}
	if dialCalled {
		t.Error("SMTPMailer.Send(canceled) invoked dialContext, want dial skipped")
	}
}

func TestSMTPMailer_SendHonorsContextDeadlineOnStall(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Simulate a stalled SMTP relay that holds the connection open for 350ms without sending a banner.
		timer := time.NewTimer(350 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			_ = serverConn.Close()
		case <-t.Context().Done():
			_ = serverConn.Close()
		}
	}()

	m := NewSMTPMailer("localhost", "587", "sender@example.com", "secret")
	m.dialContext = func(context.Context, string, string) (net.Conn, error) {
		return clientConn, nil
	}

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := m.Send(ctx, Message{
		From:    "sender@example.com",
		To:      "reader@example.com",
		Subject: "Stalled Relay",
		Text:    "Plain",
		HTML:    "<p>HTML</p>",
	})
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SMTPMailer.Send(stalled) error = %v, want %v", err, context.DeadlineExceeded)
	}
	if elapsed >= 200*time.Millisecond {
		t.Errorf("SMTPMailer.Send(stalled) blocked for %v, want abort near 30ms deadline", elapsed)
	}
}

func TestSMTPMailer_SendMidFlightCancellation(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	stalled := make(chan struct{})
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		defer serverConn.Close()
		r := bufio.NewReader(serverConn)
		_, _ = io.WriteString(serverConn, "220 localhost ESMTP\r\n")
		// Read EHLO and respond, then stall before responding to the next command.
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		_, _ = io.WriteString(serverConn, "250-localhost\r\n250 AUTH PLAIN\r\n")
		if _, err := r.ReadString('\n'); err != nil {
			return
		}
		close(stalled)
		// Block until client closes the pipe due to cancellation.
		_, _ = r.ReadString('\n')
	}()

	m := NewSMTPMailer("localhost", "587", "sender@example.com", "secret")
	m.dialContext = func(context.Context, string, string) (net.Conn, error) {
		return clientConn, nil
	}

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-stalled
		cancel()
	}()

	_, err := m.Send(ctx, Message{
		From:    "sender@example.com",
		To:      "reader@example.com",
		Subject: "Mid-flight Cancel",
		Text:    "Plain",
		HTML:    "<p>HTML</p>",
	})
	<-serverDone

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("SMTPMailer.Send(mid-flight cancel) error = %v, want %v", err, context.Canceled)
	}
}

func TestSMTPMailer_SendSuccess(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	var (
		gotAuth    bool
		gotMail    string
		gotRcpt    string
		gotPayload strings.Builder
		serverErr  error
	)
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		defer serverConn.Close()

		r := bufio.NewReader(serverConn)
		writeLine := func(line string) bool {
			if _, err := io.WriteString(serverConn, line+"\r\n"); err != nil {
				serverErr = err
				return false
			}
			return true
		}

		if !writeLine("220 localhost ESMTP") {
			return
		}
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				if !errors.Is(err, io.EOF) {
					serverErr = err
				}
				return
			}
			cmd := strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(cmd, "EHLO "):
				if !writeLine("250-localhost") || !writeLine("250 AUTH PLAIN") {
					return
				}
			case strings.HasPrefix(cmd, "AUTH PLAIN "):
				gotAuth = true
				if !writeLine("235 2.7.0 Authentication successful") {
					return
				}
			case strings.HasPrefix(cmd, "MAIL FROM:"):
				gotMail = cmd
				if !writeLine("250 2.1.0 OK") {
					return
				}
			case strings.HasPrefix(cmd, "RCPT TO:"):
				gotRcpt = cmd
				if !writeLine("250 2.1.5 OK") {
					return
				}
			case cmd == "DATA":
				if !writeLine("354 End data with <CR><LF>.<CR><LF>") {
					return
				}
				for {
					dataLine, err := r.ReadString('\n')
					if err != nil {
						serverErr = err
						return
					}
					if dataLine == ".\r\n" {
						break
					}
					gotPayload.WriteString(dataLine)
				}
				if !writeLine("250 2.0.0 Queued") {
					return
				}
			case cmd == "QUIT":
				_ = writeLine("221 2.0.0 Bye")
				return
			default:
				serverErr = errors.New("unexpected SMTP command: " + cmd)
				_ = writeLine("500 unrecognized command")
				return
			}
		}
	}()

	m := NewSMTPMailer("localhost", "587", "sender@example.com", "secret")
	m.dialContext = func(context.Context, string, string) (net.Conn, error) {
		return clientConn, nil
	}

	msg := Message{
		From:    "The Daily Commonplace <sender@example.com>",
		To:      "reader@example.com",
		Subject: "Morning Edition",
		Text:    "Plain text edition body",
		HTML:    "<html><body><p>HTML edition body</p></body></html>",
	}

	receipt, err := m.Send(t.Context(), msg)
	<-serverDone

	if err != nil {
		t.Fatalf("SMTPMailer.Send() error = %v", err)
	}
	if serverErr != nil {
		t.Fatalf("mock SMTP server error = %v", serverErr)
	}
	if receipt.Provider != "smtp" {
		t.Errorf("receipt.Provider = %q, want %q", receipt.Provider, "smtp")
	}
	if receipt.To != "reader@example.com" {
		t.Errorf("receipt.To = %q, want %q", receipt.To, "reader@example.com")
	}
	if !strings.Contains(receipt.Detail, "localhost:587") {
		t.Errorf("receipt.Detail = %q, want substring %q", receipt.Detail, "localhost:587")
	}
	if !gotAuth {
		t.Error("mock SMTP server did not receive AUTH PLAIN")
	}
	if gotMail != "MAIL FROM:<sender@example.com>" {
		t.Errorf("MAIL FROM = %q, want %q", gotMail, "MAIL FROM:<sender@example.com>")
	}
	if gotRcpt != "RCPT TO:<reader@example.com>" {
		t.Errorf("RCPT TO = %q, want %q", gotRcpt, "RCPT TO:<reader@example.com>")
	}
	payload := gotPayload.String()
	for _, want := range []string{
		"From: The Daily Commonplace <sender@example.com>",
		"To: reader@example.com",
		"MIME-Version: 1.0",
		"Plain text edition body",
		"<p>HTML edition body</p>",
	} {
		if !strings.Contains(payload, want) {
			t.Errorf("delivered MIME payload missing %q", want)
		}
	}
}

func generateTestTLSConfigs(t *testing.T, dnsName string) (*tls.Config, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey() error = %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{dnsName},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("x509.CreateCertificate() error = %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("x509.ParseCertificate() error = %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	serverTLS := &tls.Config{
		Certificates: []tls.Certificate{{
			Certificate: [][]byte{der},
			PrivateKey:  priv,
		}},
	}
	clientTLS := &tls.Config{
		ServerName: dnsName,
		RootCAs:    pool,
	}
	return serverTLS, clientTLS
}

func TestSMTPMailer_SendWithSTARTTLS(t *testing.T) {
	serverTLS, clientTLS := generateTestTLSConfigs(t, "smtp.gmail.com")
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	var (
		gotStartTLS bool
		gotAuth     bool
		gotMail     string
		gotRcpt     string
		gotPayload  strings.Builder
		serverErr   error
	)
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn := serverConn
		defer func() { _ = conn.Close() }()

		r := bufio.NewReader(conn)
		writeLine := func(line string) bool {
			if _, err := io.WriteString(conn, line+"\r\n"); err != nil {
				serverErr = err
				return false
			}
			return true
		}

		if !writeLine("220 smtp.gmail.com ESMTP") {
			return
		}
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				if !errors.Is(err, io.EOF) {
					serverErr = err
				}
				return
			}
			cmd := strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(cmd, "EHLO "):
				if !gotStartTLS {
					if !writeLine("250-smtp.gmail.com") || !writeLine("250 STARTTLS") {
						return
					}
				} else {
					if !writeLine("250-smtp.gmail.com") || !writeLine("250 AUTH PLAIN") {
						return
					}
				}
			case cmd == "STARTTLS":
				if !writeLine("220 2.0.0 Ready to start TLS") {
					return
				}
				tlsConn := tls.Server(conn, serverTLS)
				if err := tlsConn.Handshake(); err != nil {
					serverErr = err
					return
				}
				conn = tlsConn
				r = bufio.NewReader(conn)
				gotStartTLS = true
			case strings.HasPrefix(cmd, "AUTH PLAIN "):
				if !gotStartTLS {
					serverErr = errors.New("AUTH attempted before STARTTLS")
					_ = writeLine("530 5.7.0 Must issue STARTTLS first")
					return
				}
				gotAuth = true
				if !writeLine("235 2.7.0 Accepted") {
					return
				}
			case strings.HasPrefix(cmd, "MAIL FROM:"):
				gotMail = cmd
				if !writeLine("250 2.1.0 OK") {
					return
				}
			case strings.HasPrefix(cmd, "RCPT TO:"):
				gotRcpt = cmd
				if !writeLine("250 2.1.5 OK") {
					return
				}
			case cmd == "DATA":
				if !writeLine("354 Go ahead") {
					return
				}
				for {
					dataLine, err := r.ReadString('\n')
					if err != nil {
						serverErr = err
						return
					}
					if dataLine == ".\r\n" {
						break
					}
					gotPayload.WriteString(dataLine)
				}
				if !writeLine("250 2.0.0 OK") {
					return
				}
			case cmd == "QUIT":
				_ = writeLine("221 2.0.0 Closing connection")
				// Drain the client's TLS closeNotify alert so unbuffered net.Pipe doesn't block c.Close().
				_, _ = io.Copy(io.Discard, conn)
				return
			default:
				serverErr = errors.New("unexpected SMTP command: " + cmd)
				_ = writeLine("500 unrecognized command")
				return
			}
		}
	}()

	m := NewSMTPMailer("smtp.gmail.com", "587", "account@gmail.com", "app-password")
	m.dialContext = func(context.Context, string, string) (net.Conn, error) {
		return clientConn, nil
	}
	m.tlsConfig = clientTLS

	msg := Message{
		From:    "The Daily Commonplace <onboarding@resend.dev>",
		To:      "reader@example.com",
		Subject: "STARTTLS Morning Edition",
		Text:    "Plain text over TLS",
		HTML:    "<p>HTML over TLS</p>",
	}

	receipt, err := m.Send(t.Context(), msg)
	<-serverDone

	if err != nil {
		t.Fatalf("SMTPMailer.Send() over STARTTLS error = %v", err)
	}
	if serverErr != nil {
		t.Fatalf("mock STARTTLS server error = %v", serverErr)
	}
	if !gotStartTLS {
		t.Error("expected STARTTLS upgrade before AUTH")
	}
	if !gotAuth {
		t.Error("expected AUTH PLAIN after STARTTLS")
	}
	if gotMail != "MAIL FROM:<account@gmail.com>" {
		t.Errorf("MAIL FROM = %q, want Gmail-rewritten %q", gotMail, "MAIL FROM:<account@gmail.com>")
	}
	if gotRcpt != "RCPT TO:<reader@example.com>" {
		t.Errorf("RCPT TO = %q, want %q", gotRcpt, "RCPT TO:<reader@example.com>")
	}
	if receipt.Provider != "smtp" || !strings.Contains(receipt.Detail, "smtp.gmail.com:587") {
		t.Errorf("unexpected receipt: %+v", receipt)
	}
	payload := gotPayload.String()
	for _, want := range []string{
		`From: "The Daily Commonplace" <account@gmail.com>`,
		"Plain text over TLS",
		"<p>HTML over TLS</p>",
	} {
		if !strings.Contains(payload, want) {
			t.Errorf("STARTTLS payload missing %q", want)
		}
	}
}

func TestResolveSMTPSender(t *testing.T) {
	tests := []struct {
		name       string
		rawFrom    string
		host       string
		username   string
		wantHeader string
		wantAddr   string
	}{
		{
			name:       "gmail_rewrites_mismatched_from_with_display_name",
			rawFrom:    "The Daily Commonplace <onboarding@resend.dev>",
			host:       "smtp.gmail.com",
			username:   "owner@gmail.com",
			wantHeader: `"The Daily Commonplace" <owner@gmail.com>`,
			wantAddr:   "owner@gmail.com",
		},
		{
			name:       "gmail_rewrites_mismatched_bare_address",
			rawFrom:    "onboarding@resend.dev",
			host:       "smtp.gmail.com",
			username:   "owner@gmail.com",
			wantHeader: "owner@gmail.com",
			wantAddr:   "owner@gmail.com",
		},
		{
			name:       "gmail_preserves_matching_address_case_insensitively",
			rawFrom:    "The Daily Commonplace <Owner@Gmail.com>",
			host:       "smtp.gmail.com",
			username:   "owner@gmail.com",
			wantHeader: "The Daily Commonplace <Owner@Gmail.com>",
			wantAddr:   "Owner@Gmail.com",
		},
		{
			name:       "non_gmail_relay_preserves_custom_from",
			rawFrom:    "The Daily Commonplace <news@example.com>",
			host:       "smtp.mailgun.org",
			username:   "postmaster@mg.example.com",
			wantHeader: "The Daily Commonplace <news@example.com>",
			wantAddr:   "news@example.com",
		},
		{
			name:       "unparseable_from_falls_back_to_username_envelope",
			rawFrom:    "not-an-email",
			host:       "smtp.gmail.com",
			username:   "owner@gmail.com",
			wantHeader: "not-an-email",
			wantAddr:   "owner@gmail.com",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotHeader, gotAddr := resolveSMTPSender(tc.rawFrom, tc.host, tc.username)
			if gotHeader != tc.wantHeader || gotAddr != tc.wantAddr {
				t.Errorf("resolveSMTPSender(%q, %q, %q) = (%q, %q), want (%q, %q)",
					tc.rawFrom, tc.host, tc.username, gotHeader, gotAddr, tc.wantHeader, tc.wantAddr)
			}
		})
	}
}

func TestNewMailer(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.Config
		wantName string
		wantErr  bool
	}{
		{
			name:     "auto_prefers_resend_when_configured",
			cfg:      config.Config{MailerProvider: "auto", ResendAPIKey: "re_123", SMTPUsername: "u", SMTPPassword: "p"},
			wantName: "resend",
		},
		{
			name:     "auto_selects_smtp_when_credentials_set",
			cfg:      config.Config{MailerProvider: "auto", SMTPUsername: "u@gmail.com", SMTPPassword: "secret"},
			wantName: "smtp",
		},
		{
			name:     "auto_falls_back_to_dryrun",
			cfg:      config.Config{MailerProvider: "auto", DryRunDir: t.TempDir()},
			wantName: "dryrun",
		},
		{
			name:     "explicit_local_alias_uses_dryrun",
			cfg:      config.Config{MailerProvider: "local", DryRunDir: t.TempDir()},
			wantName: "dryrun",
		},
		{
			name:    "explicit_resend_requires_api_key",
			cfg:     config.Config{MailerProvider: "resend"},
			wantErr: true,
		},
		{
			name:    "explicit_smtp_requires_credentials",
			cfg:     config.Config{MailerProvider: "smtp", SMTPUsername: "u@gmail.com"},
			wantErr: true,
		},
		{
			name:    "unsupported_provider_fails",
			cfg:     config.Config{MailerProvider: "postmark"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := New(tc.cfg, nil)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("New(%+v) succeeded with %q, want error", tc.cfg, m.Name())
				}
				return
			}
			if err != nil {
				t.Fatalf("New(%+v) error = %v", tc.cfg, err)
			}
			if m.Name() != tc.wantName {
				t.Errorf("New(%+v).Name() = %q, want %q", tc.cfg, m.Name(), tc.wantName)
			}
		})
	}
}
