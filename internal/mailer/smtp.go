package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strings"
	"time"
)

const defaultSMTPTimeout = 20 * time.Second

// SMTPMailer sends multipart/alternative HTML+Text emails via STARTTLS SMTP
// (compatible with Gmail App Passwords and standard SMTP relays).
type SMTPMailer struct {
	Host        string
	Port        string
	Username    string
	Password    string
	dialContext func(ctx context.Context, network, address string) (net.Conn, error)
	tlsConfig   *tls.Config
}

// NewSMTPMailer creates an SMTPMailer.
func NewSMTPMailer(host, port, username, password string) *SMTPMailer {
	if host == "" {
		host = "smtp.gmail.com"
	}
	if port == "" {
		port = "587"
	}
	dialer := &net.Dialer{Timeout: defaultSMTPTimeout}
	return &SMTPMailer{
		Host:        host,
		Port:        port,
		Username:    username,
		Password:    password,
		dialContext: dialer.DialContext,
	}
}

// Name returns the mailer provider name ("smtp").
func (s *SMTPMailer) Name() string {
	return "smtp"
}

// Send delivers msg via STARTTLS SMTP while honoring ctx deadlines and cancellation.
func (s *SMTPMailer) Send(ctx context.Context, msg Message) (Receipt, error) {
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}

	recipient := strings.TrimSpace(msg.To)
	if recipient == "" {
		return Receipt{}, fmt.Errorf("smtp: recipient email (EMAIL_TO) is required")
	}
	if strings.ContainsAny(recipient, "\r\n") {
		return Receipt{}, fmt.Errorf("smtp: recipient email %q contains invalid newline characters", recipient)
	}

	fromHeader, fromAddr := resolveSMTPSender(msg.From, s.Host, s.Username)
	if strings.ContainsAny(fromHeader, "\r\n") {
		return Receipt{}, fmt.Errorf("smtp: sender header %q contains invalid newline characters", fromHeader)
	}

	rawMIME, err := buildMIMEMessage(fromHeader, recipient, msg.Subject, msg.Text, msg.HTML)
	if err != nil {
		return Receipt{}, fmt.Errorf("build mime message: %w", err)
	}

	addr := net.JoinHostPort(s.Host, s.Port)
	dial := s.dialContext
	if dial == nil {
		dialer := &net.Dialer{Timeout: defaultSMTPTimeout}
		dial = dialer.DialContext
	}

	conn, err := dial(ctx, "tcp", addr)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Receipt{}, fmt.Errorf("smtp send %q: %w", addr, ctxErr)
		}
		return Receipt{}, fmt.Errorf("smtp send %q: %w", addr, err)
	}
	defer conn.Close()

	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(defaultSMTPTimeout))
	}

	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
		_ = conn.Close()
	})
	defer stop()

	wrapErr := func(err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fmt.Errorf("smtp send %q: %w", addr, ctxErr)
		}
		if hasDeadline && errors.Is(err, os.ErrDeadlineExceeded) {
			return fmt.Errorf("smtp send %q: %w", addr, context.DeadlineExceeded)
		}
		return fmt.Errorf("smtp send %q: %w", addr, err)
	}

	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return Receipt{}, wrapErr(err)
	}
	defer c.Close()

	if ok, _ := c.Extension("STARTTLS"); ok {
		tlsCfg := s.tlsConfig
		if tlsCfg == nil {
			tlsCfg = &tls.Config{ServerName: s.Host}
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return Receipt{}, wrapErr(err)
		}
	}

	if s.Username != "" || s.Password != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return Receipt{}, fmt.Errorf("smtp send %q: server does not support AUTH", addr)
		}
		auth := smtp.PlainAuth("", s.Username, s.Password, s.Host)
		if err := c.Auth(auth); err != nil {
			return Receipt{}, wrapErr(err)
		}
	}

	if err := c.Mail(fromAddr); err != nil {
		return Receipt{}, wrapErr(err)
	}
	if err := c.Rcpt(recipient); err != nil {
		return Receipt{}, wrapErr(err)
	}
	w, err := c.Data()
	if err != nil {
		return Receipt{}, wrapErr(err)
	}
	if _, err := w.Write(rawMIME); err != nil {
		return Receipt{}, wrapErr(err)
	}
	if err := w.Close(); err != nil {
		return Receipt{}, wrapErr(err)
	}
	if err := c.Quit(); err != nil {
		return Receipt{}, wrapErr(err)
	}

	return Receipt{
		Provider: s.Name(),
		To:       recipient,
		Detail:   fmt.Sprintf("sent via SMTP (%s)", addr),
	}, nil
}

func resolveSMTPSender(rawFrom, host, username string) (fromHeader, fromAddr string) {
	parsed, err := mail.ParseAddress(rawFrom)
	if err != nil || parsed.Address == "" {
		return rawFrom, username
	}
	// Gmail requires the envelope sender to match the authenticated account.
	if !strings.EqualFold(host, "smtp.gmail.com") || strings.EqualFold(parsed.Address, username) {
		return rawFrom, parsed.Address
	}
	if parsed.Name != "" {
		return (&mail.Address{Name: parsed.Name, Address: username}).String(), username
	}
	return username, username
}

func buildMIMEMessage(from, to, subject, textBody, htmlBody string) ([]byte, error) {
	boundary, err := randomBoundary()
	if err != nil {
		return nil, err
	}

	encodedSubject := mime.QEncoding.Encode("utf-8", subject)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "From: %s\r\n", from)
	fmt.Fprintf(&buf, "To: %s\r\n", to)
	fmt.Fprintf(&buf, "Subject: %s\r\n", encodedSubject)
	fmt.Fprintf(&buf, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: multipart/alternative; boundary=%q\r\n", boundary)
	fmt.Fprintf(&buf, "\r\n")

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	fmt.Fprintf(&buf, "Content-Type: text/plain; charset=utf-8\r\n")
	fmt.Fprintf(&buf, "Content-Transfer-Encoding: 8bit\r\n\r\n")
	buf.WriteString(textBody)
	buf.WriteString("\r\n")

	fmt.Fprintf(&buf, "--%s\r\n", boundary)
	fmt.Fprintf(&buf, "Content-Type: text/html; charset=utf-8\r\n")
	fmt.Fprintf(&buf, "Content-Transfer-Encoding: 8bit\r\n\r\n")
	buf.WriteString(htmlBody)
	buf.WriteString("\r\n")

	fmt.Fprintf(&buf, "--%s--\r\n", boundary)
	return buf.Bytes(), nil
}

func randomBoundary() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "commonplace_" + hex.EncodeToString(b), nil
}
