package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/editorial"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

type stubSource struct {
	pillar model.Pillar
}

func (s stubSource) Pillar() model.Pillar { return s.pillar }
func (s stubSource) Fetch(_ context.Context, date time.Time) (model.SourceItem, error) {
	return model.SourceItem{
		Pillar:      s.pillar,
		PillarLabel: string(s.pillar),
		SourceName:  "Stub",
		Date:        date.Format("2006-01-02"),
		Title:       "Stub Title",
		Summary:     "Stub summary.",
		SourceURL:   "https://example.com/" + string(s.pillar),
	}, nil
}

type recordingMailer struct {
	calls []mailer.Message
}

func (m *recordingMailer) Name() string { return "recording" }
func (m *recordingMailer) Send(_ context.Context, msg mailer.Message) (mailer.Receipt, error) {
	m.calls = append(m.calls, msg)
	return mailer.Receipt{Provider: "recording", To: msg.To}, nil
}

func newTestService(t *testing.T, emailTo string, allowlist []string) (*NewsletterService, *recordingMailer) {
	t.Helper()
	cfg := config.Config{
		NewsletterTitle:       "Test Newsletter",
		NewsletterTagline:     "Tagline",
		Location:              "UTC",
		EmailFrom:             "sender@example.com",
		EmailTo:               emailTo,
		AllowedSendRecipients: allowlist,
	}
	reg := sources.NewRegistryFromSources(
		stubSource{pillar: model.PillarArt},
		stubSource{pillar: model.PillarSpace},
		stubSource{pillar: model.PillarHistory},
	)
	writer := editorial.NewWriter(cfg, nil, nil)
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	ml := &recordingMailer{}
	return New(cfg, reg, writer, renderer, ml, nil), ml
}

func TestSendEdition_RecipientAllowlist(t *testing.T) {
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

	t.Run("defaults to EMAIL_TO when override is empty", func(t *testing.T) {
		svc, ml := newTestService(t, "owner@example.com", nil)
		_, receipt, err := svc.SendEdition(context.Background(), date, "", false)
		if err != nil {
			t.Fatalf("SendEdition() error = %v", err)
		}
		if receipt.To != "owner@example.com" || len(ml.calls) != 1 {
			t.Fatalf("got receipt.To=%q calls=%d, want owner@example.com and 1 call", receipt.To, len(ml.calls))
		}
	})

	t.Run("allows override matching EMAIL_TO case-insensitively", func(t *testing.T) {
		svc, ml := newTestService(t, "owner@example.com", nil)
		_, receipt, err := svc.SendEdition(context.Background(), date, "OWNER@example.com", false)
		if err != nil {
			t.Fatalf("SendEdition() error = %v", err)
		}
		if receipt.To != "OWNER@example.com" || len(ml.calls) != 1 {
			t.Fatalf("got receipt.To=%q calls=%d, want OWNER@example.com and 1 call", receipt.To, len(ml.calls))
		}
	})

	t.Run("allows override in ALLOWED_SEND_RECIPIENTS", func(t *testing.T) {
		svc, ml := newTestService(t, "owner@example.com", []string{"partner@example.com"})
		_, receipt, err := svc.SendEdition(context.Background(), date, "partner@example.com", false)
		if err != nil {
			t.Fatalf("SendEdition() error = %v", err)
		}
		if receipt.To != "partner@example.com" || len(ml.calls) != 1 {
			t.Fatalf("got receipt.To=%q calls=%d, want partner@example.com and 1 call", receipt.To, len(ml.calls))
		}
	})

	t.Run("rejects unauthorized override without invoking mailer", func(t *testing.T) {
		svc, ml := newTestService(t, "owner@example.com", []string{"partner@example.com"})
		_, _, err := svc.SendEdition(context.Background(), date, "attacker@example.invalid", false)
		if !errors.Is(err, ErrRecipientNotAllowed) {
			t.Fatalf("SendEdition() error = %v, want ErrRecipientNotAllowed", err)
		}
		if len(ml.calls) != 0 {
			t.Fatalf("mailer was invoked %d times for unauthorized recipient", len(ml.calls))
		}
	})
}
