package mailer

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
