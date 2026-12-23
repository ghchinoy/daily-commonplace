// Package config loads runtime configuration from local .env files and environment variables.
package config

import (
	"bufio"
	"os"
	"strings"
	"time"
)

// Config holds all runtime settings loaded from environment variables.
type Config struct {
	// Newsletter identity
	NewsletterTitle   string
	NewsletterTagline string
	Location          string // IANA timezone, e.g. "America/New_York" or "UTC"

	// HTTP server
	Host          string
	Port          string
	SendAuthToken string

	// Public source APIs
	NASAAPIKey         string
	WikimediaUserAgent string
	HTTPTimeout        time.Duration

	// Editorial LLM (Gemini API or Vertex AI ADC)
	GeminiAPIKey        string
	GeminiModel         string
	GoogleCloudProject  string
	GoogleCloudLocation string

	// Email delivery
	MailerProvider        string // "auto", "resend", "smtp", "dryrun"
	EmailFrom             string
	EmailTo               string
	AllowedSendRecipients []string

	// Resend
	ResendAPIKey string

	// SMTP (e.g. Gmail App Password)
	SMTPHost     string
	SMTPPort     string
	SMTPUsername string
	SMTPPassword string

	// Dry-run output directory
	DryRunDir string
}

// Load reads configuration from an optional local .env file (without overriding
// already-set environment variables, and skipped on Cloud Run) and then from
// the process environment.
func Load() Config {
	if os.Getenv("CLOUD_RUN_JOB") == "" && os.Getenv("K_SERVICE") == "" {
		_ = loadDotEnv(".env")
	}

	defaultHost := "127.0.0.1"
	if os.Getenv("K_SERVICE") != "" {
		defaultHost = "0.0.0.0"
	}

	return Config{
		NewsletterTitle:       getEnv("NEWSLETTER_TITLE", "The Daily Commonplace"),
		NewsletterTagline:     getEnv("NEWSLETTER_TAGLINE", "Art, cosmos, and history — curated for the curious mind."),
		Location:              getEnv("NEWSLETTER_TIMEZONE", "UTC"),
		Host:                  getEnv("HOST", defaultHost),
		Port:                  getEnv("PORT", "8080"),
		SendAuthToken:         strings.TrimSpace(os.Getenv("SEND_AUTH_TOKEN")),
		NASAAPIKey:            getEnv("NASA_API_KEY", "DEMO_KEY"),
		WikimediaUserAgent:    getEnv("WIKIMEDIA_USER_AGENT", "TheDailyCommonplace/1.0 (personal-newsletter; Go-http-client)"),
		HTTPTimeout:           15 * time.Second,
		GeminiAPIKey:          strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModel:           getEnv("GEMINI_MODEL", "gemini-4-hydrogen"),
		GoogleCloudProject:    strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT")),
		GoogleCloudLocation:   getEnv("GOOGLE_CLOUD_LOCATION", "global"),
		MailerProvider:        strings.ToLower(getEnv("MAILER_PROVIDER", "auto")),
		EmailFrom:             getEnv("EMAIL_FROM", "The Daily Commonplace <onboarding@resend.dev>"),
		EmailTo:               strings.TrimSpace(os.Getenv("EMAIL_TO")),
		AllowedSendRecipients: parseCSVEnv("ALLOWED_SEND_RECIPIENTS"),
		ResendAPIKey:          strings.TrimSpace(os.Getenv("RESEND_API_KEY")),
		SMTPHost:              getEnv("SMTP_HOST", "smtp.gmail.com"),
		SMTPPort:              getEnv("SMTP_PORT", "587"),
		SMTPUsername:          strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:          strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
		DryRunDir:             getEnv("DRYRUN_DIR", "./out"),
	}
}

func parseCSVEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// LoadLocation returns the configured *time.Location, falling back to UTC.
func (c Config) LoadLocation() *time.Location {
	loc, err := time.LoadLocation(c.Location)
	if err != nil {
		return time.UTC
	}
	return loc
}

func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// loadDotEnv parses KEY=VALUE pairs from path and sets any keys not already
// present in the process environment.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		key, val, ok := parseDotEnvLine(scanner.Text())
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
	return scanner.Err()
}

func parseDotEnvLine(raw string) (key, val string, ok bool) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	line = strings.TrimPrefix(line, "export ")
	k, v, found := strings.Cut(line, "=")
	if !found {
		return "", "", false
	}
	k = strings.TrimSpace(k)
	if k == "" {
		return "", "", false
	}
	return k, stripMatchingQuotes(strings.TrimSpace(v)), true
}

func stripMatchingQuotes(s string) string {
	if len(s) < 2 {
		return s
	}
	if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}
