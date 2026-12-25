package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/editorial"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/service"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

func TestIsLoopbackHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{host: "127.0.0.1", want: true},
		{host: "127.0.1.1", want: true},
		{host: "::1", want: true},
		{host: "[::1]", want: true},
		{host: "::ffff:127.0.0.1", want: true},
		{host: "localhost", want: true},
		{host: "LOCALHOST", want: true},
		{host: "", want: false},
		{host: "0.0.0.0", want: false},
		{host: "::", want: false},
		{host: "192.168.1.10", want: false},
		{host: "example.com", want: false},
	}

	for _, tc := range tests {
		if got := isLoopbackHost(tc.host); got != tc.want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

func TestValidateServeConfig(t *testing.T) {
	tests := []struct {
		name    string
		cfg     config.Config
		wantErr bool
	}{
		{
			name:    "loopback without token is allowed",
			cfg:     config.Config{Host: "127.0.0.1", SendAuthToken: ""},
			wantErr: false,
		},
		{
			name:    "ipv6 loopback without token is allowed",
			cfg:     config.Config{Host: "::1", SendAuthToken: ""},
			wantErr: false,
		},
		{
			name:    "all interfaces without token is rejected",
			cfg:     config.Config{Host: "0.0.0.0", SendAuthToken: ""},
			wantErr: true,
		},
		{
			name:    "empty host without token is rejected",
			cfg:     config.Config{Host: "", SendAuthToken: ""},
			wantErr: true,
		},
		{
			name:    "LAN ip without token is rejected",
			cfg:     config.Config{Host: "192.168.1.50", SendAuthToken: ""},
			wantErr: true,
		},
		{
			name:    "all interfaces with token is allowed",
			cfg:     config.Config{Host: "0.0.0.0", SendAuthToken: "strong-secret"},
			wantErr: false,
		},
	}

	for _, tc := range tests {
		err := validateServeConfig(tc.cfg)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: validateServeConfig(%+v) err = %v, wantErr = %v", tc.name, tc.cfg, err, tc.wantErr)
		}
	}
}

func TestResolveMode(t *testing.T) {
	t.Run("explicit_subcommand", func(t *testing.T) {
		mode, rest := resolveMode([]string{"JOB", "--dry-run"})
		if mode != "job" || len(rest) != 1 || rest[0] != "--dry-run" {
			t.Errorf("resolveMode([JOB --dry-run]) = (%q, %v), want (%q, [--dry-run])", mode, rest, "job")
		}
	})

	t.Run("env_fallback_when_flags_only", func(t *testing.T) {
		t.Setenv("COMMONPLACE_MODE", "job")
		mode, rest := resolveMode([]string{"--dry-run"})
		if mode != "job" || len(rest) != 1 || rest[0] != "--dry-run" {
			t.Errorf("resolveMode([--dry-run]) = (%q, %v), want (%q, [--dry-run])", mode, rest, "job")
		}
	})

	t.Run("defaults_to_serve", func(t *testing.T) {
		t.Setenv("COMMONPLACE_MODE", "")
		mode, rest := resolveMode(nil)
		if mode != "serve" || len(rest) != 0 {
			t.Errorf("resolveMode(nil) = (%q, %v), want (%q, [])", mode, rest, "serve")
		}
	})
}

func TestResolveLogFormatAndCloudLoggingSeverity(t *testing.T) {
	t.Run("cloud_run_job_uses_json_with_warning_severity", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")
		t.Setenv("K_SERVICE", "")
		t.Setenv("CLOUD_RUN_JOB", "daily-commonplace")

		if got := resolveLogFormat(); got != "json" {
			t.Fatalf("resolveLogFormat() = %q, want %q", got, "json")
		}

		var buf bytes.Buffer
		logger := newLoggerTo(&buf)
		logger.Warn("partial source failure", "pillar", "art")

		var entry map[string]any
		if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
			t.Fatalf("json.Unmarshal(%q) error = %v", buf.String(), err)
		}
		if entry["severity"] != "WARNING" {
			t.Errorf("JSON log severity = %v, want %q", entry["severity"], "WARNING")
		}
		if _, hasLevel := entry["level"]; hasLevel {
			t.Errorf("JSON log unexpectedly contains raw level key: %v", entry)
		}
	})

	t.Run("local_defaults_to_text", func(t *testing.T) {
		t.Setenv("LOG_FORMAT", "")
		t.Setenv("K_SERVICE", "")
		t.Setenv("CLOUD_RUN_JOB", "")

		if got := resolveLogFormat(); got != "text" {
			t.Fatalf("resolveLogFormat() = %q, want %q", got, "text")
		}
	})
}

type stubSource struct {
	pillar model.Pillar
	item   model.SourceItem
}

func (s stubSource) Pillar() model.Pillar { return s.pillar }

func (s stubSource) Fetch(_ context.Context, _ time.Time) (model.SourceItem, error) {
	return s.item, nil
}

func newTestInMemoryService(t *testing.T, cfg config.Config, logger *slog.Logger) (*service.NewsletterService, error) {
	t.Helper()
	srcs := sources.NewRegistryFromSources(
		stubSource{
			pillar: model.PillarArt,
			item: model.SourceItem{
				Pillar:       model.PillarArt,
				SourceName:   "Art Institute of Chicago",
				Title:        "A Sunday on La Grande Jatte",
				Summary:      "Georges Seurat's pointillist study of Parisian leisure.",
				ImageURL:     "https://example.com/art.jpg",
				ImageAlt:     "A Sunday on La Grande Jatte by Georges Seurat",
				ImageCaption: "Georges Seurat — Oil on canvas",
				SourceURL:    "https://www.artic.edu/artworks/27992",
			},
		},
		stubSource{
			pillar: model.PillarSpace,
			item: model.SourceItem{
				Pillar:     model.PillarSpace,
				SourceName: "NASA APOD",
				Title:      "Carina Nebula",
				Summary:    "Star-forming dust cliffs captured in infrared light.",
				ImageURL:   "https://example.com/space.jpg",
				ImageAlt:   "Carina Nebula star-forming dust cliffs",
				SourceURL:  "https://apod.nasa.gov/apod/astropix.html",
			},
		},
		stubSource{
			pillar: model.PillarHistory,
			item: model.SourceItem{
				Pillar:     model.PillarHistory,
				SourceName: "Wikipedia",
				Title:      "Voyager Golden Record",
				Summary:    "Phonograph records carried aboard both Voyager spacecraft.",
				SourceURL:  "https://en.wikipedia.org/wiki/Voyager_Golden_Record",
			},
		},
	)
	writer := editorial.NewWriter(cfg, nil, logger)
	renderer, err := render.New()
	if err != nil {
		return nil, err
	}
	ml, err := mailer.New(cfg, nil)
	if err != nil {
		return nil, err
	}
	return service.New(cfg, srcs, writer, renderer, ml, logger), nil
}

func TestRunJob_DryRunEndToEnd(t *testing.T) {
	origBuilder := serviceBuilder
	t.Cleanup(func() { serviceBuilder = origBuilder })

	var capturedCfg config.Config
	serviceBuilder = func(cfg config.Config, logger *slog.Logger) (*service.NewsletterService, error) {
		capturedCfg = cfg
		return newTestInMemoryService(t, cfg, logger)
	}

	outDir := t.TempDir()
	cfg := config.Config{
		NewsletterTitle:   "The Daily Commonplace",
		NewsletterTagline: "Curated daily.",
		Location:          "UTC",
		Host:              "0.0.0.0", // non-loopback without SEND_AUTH_TOKEN must NOT block job mode
		SendAuthToken:     "",
		MailerProvider:    "smtp", // overridden by --dry-run
		EmailFrom:         "The Daily Commonplace <sender@example.com>",
		EmailTo:           "default@example.com",
		DryRunDir:         outDir,
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := runJob(cfg, []string{"--date", "2026-11-20", "--to", "cli-override@example.com", "--dry-run"}, logger)
	if err != nil {
		t.Fatalf("runJob() error = %v", err)
	}
	if capturedCfg.MailerProvider != "dryrun" {
		t.Errorf("runJob(--dry-run) MailerProvider = %q, want %q", capturedCfg.MailerProvider, "dryrun")
	}

	htmlBytes, err := os.ReadFile(filepath.Join(outDir, "commonplace-2026-11-20.html"))
	if err != nil {
		t.Fatalf("expected dry-run HTML artifact: %v", err)
	}
	html := string(htmlBytes)
	// Verify PR #9 accessible palette and PR #7 non-linked featured image survive full job pipeline.
	if !strings.Contains(html, render.DefaultPalette().MutedText) {
		t.Errorf("rendered HTML missing WCAG 2.2 MutedText palette token %q", render.DefaultPalette().MutedText)
	}
	if strings.Contains(html, `<a href="https://www.artic.edu/artworks/27992" style="display:block;`) {
		t.Error("rendered HTML unexpectedly wraps featured image in redundant anchor")
	}
	if _, err := os.Stat(filepath.Join(outDir, "commonplace-2026-11-20.txt")); err != nil {
		t.Fatalf("expected dry-run TXT artifact: %v", err)
	}
}

func TestRunJob_InvalidDate(t *testing.T) {
	origBuilder := serviceBuilder
	t.Cleanup(func() { serviceBuilder = origBuilder })

	serviceBuilder = func(cfg config.Config, logger *slog.Logger) (*service.NewsletterService, error) {
		return newTestInMemoryService(t, cfg, logger)
	}

	cfg := config.Config{
		Location:       "UTC",
		MailerProvider: "dryrun",
		DryRunDir:      t.TempDir(),
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := runJob(cfg, []string{"--date", "11/20/2026"}, logger); err == nil {
		t.Fatal("runJob(--date 11/20/2026) succeeded, want date parse error")
	}
}

func TestNewHTTPServer_Timeouts(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:8080", http.NewServeMux())
	if srv.ReadHeaderTimeout <= 0 {
		t.Errorf("ReadHeaderTimeout = %v, want > 0", srv.ReadHeaderTimeout)
	}
	if srv.ReadTimeout <= 0 {
		t.Errorf("ReadTimeout = %v, want > 0", srv.ReadTimeout)
	}
	if srv.WriteTimeout < 95*time.Second {
		t.Errorf("WriteTimeout = %v, want >= 95s to accommodate cold edition builds", srv.WriteTimeout)
	}
	if srv.IdleTimeout <= 0 {
		t.Errorf("IdleTimeout = %v, want > 0", srv.IdleTimeout)
	}
}
