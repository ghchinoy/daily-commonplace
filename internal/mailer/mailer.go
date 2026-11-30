// Package mailer provides pluggable newsletter email delivery backends
// (Resend REST API, STARTTLS SMTP, and local dry-run file output).
package mailer

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
)

// Message represents an email ready to be sent.
type Message struct {
	From      string
	To        string
	Subject   string
	HTML      string
	Text      string
	IssueDate string
}

// Receipt describes the outcome of sending a Message.
type Receipt struct {
	Provider string `json:"provider"`
	ID       string `json:"id,omitempty"`
	To       string `json:"to"`
	Detail   string `json:"detail,omitempty"`
}

// Mailer delivers a rendered newsletter Message.
type Mailer interface {
	Name() string
	Send(ctx context.Context, msg Message) (Receipt, error)
}

// New constructs the configured Mailer implementation.
func New(cfg config.Config, client *http.Client) (Mailer, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}

	provider := resolveMailerProvider(cfg)
	switch provider {
	case "resend":
		if cfg.ResendAPIKey == "" {
			return nil, fmt.Errorf("MAILER_PROVIDER=resend requires RESEND_API_KEY")
		}
		return NewResendMailer(cfg.ResendAPIKey, client), nil
	case "smtp":
		if cfg.SMTPUsername == "" || cfg.SMTPPassword == "" {
			return nil, fmt.Errorf("MAILER_PROVIDER=smtp requires SMTP_USERNAME and SMTP_PASSWORD")
		}
		return NewSMTPMailer(cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUsername, cfg.SMTPPassword), nil
	case "dryrun", "dry-run", "local":
		return NewDryRunMailer(cfg.DryRunDir), nil
	default:
		return nil, fmt.Errorf("unsupported MAILER_PROVIDER %q (valid: auto, resend, smtp, dryrun)", provider)
	}
}

func resolveMailerProvider(cfg config.Config) string {
	provider := strings.ToLower(strings.TrimSpace(cfg.MailerProvider))
	if provider != "" && provider != "auto" {
		return provider
	}
	switch {
	case cfg.ResendAPIKey != "":
		return "resend"
	case cfg.SMTPUsername != "" && cfg.SMTPPassword != "":
		return "smtp"
	default:
		return "dryrun"
	}
}
