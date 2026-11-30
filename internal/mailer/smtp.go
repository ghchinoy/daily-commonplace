package mailer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
)

// SMTPMailer sends multipart/alternative HTML+Text emails via STARTTLS SMTP
// (compatible with Gmail App Passwords and standard SMTP relays).
type SMTPMailer struct {
	Host     string
	Port     string
	Username string
	Password string
}

// NewSMTPMailer creates an SMTPMailer.
func NewSMTPMailer(host, port, username, password string) *SMTPMailer {
	if host == "" {
		host = "smtp.gmail.com"
	}
	if port == "" {
		port = "587"
	}
	return &SMTPMailer{
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
	}
}

// Name returns the mailer provider name ("smtp").
func (s *SMTPMailer) Name() string {
	return "smtp"
}

// Send delivers msg via STARTTLS SMTP.
func (s *SMTPMailer) Send(_ context.Context, msg Message) (Receipt, error) {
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
	auth := smtp.PlainAuth("", s.Username, s.Password, s.Host)
	if err := smtp.SendMail(addr, auth, fromAddr, []string{recipient}, rawMIME); err != nil {
		return Receipt{}, fmt.Errorf("smtp send %q: %w", addr, err)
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
