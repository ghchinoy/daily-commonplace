package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const defaultResendEndpoint = "https://api.resend.com/emails"

// ResendMailer sends email via the Resend REST API.
type ResendMailer struct {
	APIKey   string
	Endpoint string
	Client   *http.Client
}

// NewResendMailer creates a ResendMailer.
func NewResendMailer(apiKey string, client *http.Client) *ResendMailer {
	return &ResendMailer{
		APIKey:   apiKey,
		Endpoint: defaultResendEndpoint,
		Client:   client,
	}
}

// Name returns the mailer provider name ("resend").
func (r *ResendMailer) Name() string {
	return "resend"
}

// Send delivers msg via the Resend REST API.
func (r *ResendMailer) Send(ctx context.Context, msg Message) (Receipt, error) {
	if strings.TrimSpace(msg.To) == "" {
		return Receipt{}, fmt.Errorf("resend: recipient email (EMAIL_TO) is required")
	}

	payload := map[string]any{
		"from":    msg.From,
		"to":      []string{msg.To},
		"subject": msg.Subject,
		"html":    msg.HTML,
		"text":    msg.Text,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Receipt{}, fmt.Errorf("resend marshal: %w", err)
	}

	endpoint := r.Endpoint
	if endpoint == "" {
		endpoint = defaultResendEndpoint
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return Receipt{}, err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.Client.Do(req)
	if err != nil {
		return Receipt{}, fmt.Errorf("resend request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Receipt{}, fmt.Errorf("resend read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Receipt{}, fmt.Errorf("resend returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var result struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &result)

	return Receipt{
		Provider: r.Name(),
		ID:       result.ID,
		To:       msg.To,
		Detail:   "sent via Resend API",
	}, nil
}
