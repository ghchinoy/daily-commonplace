// Command commonplace runs The Daily Commonplace personal newsletter as either
// a local HTTP preview/API server or a one-shot Google Cloud Run Job.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/editorial"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/server"
	"github.com/ghchinoy/devfest2026/newsletter/internal/service"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

func resolveLogFormat() string {
	if format := strings.ToLower(strings.TrimSpace(os.Getenv("LOG_FORMAT"))); format != "" {
		return format
	}
	// Use structured JSON on Cloud Run; human-readable text locally.
	if os.Getenv("K_SERVICE") != "" || os.Getenv("CLOUD_RUN_JOB") != "" {
		return "json"
	}
	return "text"
}

func newLogger() *slog.Logger {
	return newLoggerTo(os.Stdout)
}

func newLoggerTo(w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	if resolveLogFormat() == "json" {
		// Map slog's "level" attribute to Cloud Logging's "severity" field so
		// Cloud Run logs display native INFO/WARNING/ERROR badges.
		opts.ReplaceAttr = func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.LevelKey {
				a.Key = "severity"
				if lvl, ok := a.Value.Any().(slog.Level); ok && lvl == slog.LevelWarn {
					a.Value = slog.StringValue("WARNING")
				}
			}
			return a
		}
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

func resolveMode(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return strings.ToLower(args[0]), args[1:]
	}
	if mode := strings.ToLower(strings.TrimSpace(os.Getenv("COMMONPLACE_MODE"))); mode != "" {
		return mode, args
	}
	return "serve", args
}

func main() {
	logger := newLogger()
	cfg := config.Load()

	mode, args := resolveMode(os.Args[1:])

	var err error
	switch mode {
	case "serve":
		err = runServe(cfg, args, logger)
	case "job":
		err = runJob(cfg, args, logger)
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		printUsage()
		err = fmt.Errorf("unknown subcommand %q", mode)
	}

	if err != nil {
		logger.Error("fatal error", "error", err)
		os.Exit(1)
	}
}

var serviceBuilder = buildService

func buildService(cfg config.Config, logger *slog.Logger) (*service.NewsletterService, error) {
	httpClient := &http.Client{Timeout: cfg.HTTPTimeout}
	srcs := sources.NewRegistry(cfg, httpClient)
	writer := editorial.NewWriter(cfg, &http.Client{Timeout: 60 * time.Second}, logger)
	renderer, err := render.New()
	if err != nil {
		return nil, err
	}
	ml, err := mailer.New(cfg, httpClient)
	if err != nil {
		return nil, err
	}
	return service.New(cfg, srcs, writer, renderer, ml, logger), nil
}

func normalizeBindHost(host string) string {
	h := strings.TrimSpace(host)
	return strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
}

func isLoopbackHost(host string) bool {
	h := normalizeBindHost(host)
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	if addr.Is4In6() {
		return addr.Unmap().IsLoopback()
	}
	return addr.IsLoopback()
}

func validateServeConfig(cfg config.Config) error {
	if !isLoopbackHost(cfg.Host) && strings.TrimSpace(cfg.SendAuthToken) == "" {
		return fmt.Errorf("refusing to bind non-loopback host %q without SEND_AUTH_TOKEN set", cfg.Host)
	}
	return nil
}

func newHTTPServer(listenAddr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              listenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func runServe(cfg config.Config, args []string, logger *slog.Logger) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	host := fs.String("host", cfg.Host, "HTTP host/interface to bind (defaults to 127.0.0.1)")
	port := fs.String("port", cfg.Port, "HTTP port to listen on")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg.Host = normalizeBindHost(*host)
	cfg.Port = strings.TrimSpace(*port)

	if err := validateServeConfig(cfg); err != nil {
		return err
	}

	svc, err := serviceBuilder(cfg, logger)
	if err != nil {
		return err
	}

	listenAddr := net.JoinHostPort(cfg.Host, cfg.Port)
	srv := server.New(svc, logger)
	httpServer := newHTTPServer(listenAddr, srv.Handler())

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting HTTP server",
			"addr", "http://"+listenAddr,
			"title", cfg.NewsletterTitle,
			"mailer", svc.Mailer.Name(),
		)
		if serveErr := httpServer.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case serveErr := <-errCh:
		return serveErr
	case <-ctx.Done():
		logger.Info("shutting down HTTP server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	}
}

func runJob(cfg config.Config, args []string, logger *slog.Logger) error {
	fs := flag.NewFlagSet("job", flag.ContinueOnError)
	dateFlag := fs.String("date", "", "Issue date in YYYY-MM-DD format (defaults to today)")
	toFlag := fs.String("to", "", "Override recipient email address")
	dryRun := fs.Bool("dry-run", false, "Force dry-run mode (write HTML/TXT to disk instead of sending)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *dryRun {
		cfg.MailerProvider = "dryrun"
	}

	svc, err := serviceBuilder(cfg, logger)
	if err != nil {
		return err
	}

	targetDate := svc.Today()
	if strings.TrimSpace(*dateFlag) != "" {
		parsed, parseErr := time.Parse("2006-01-02", strings.TrimSpace(*dateFlag))
		if parseErr != nil {
			return fmt.Errorf("invalid --date %q: expected YYYY-MM-DD", *dateFlag)
		}
		targetDate = parsed
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	edition, receipt, err := svc.SendEdition(ctx, targetDate, strings.TrimSpace(*toFlag), true)
	if err != nil {
		return err
	}

	logger.Info("cloud run job completed",
		"issue_date", edition.IssueDate,
		"issue_number", edition.IssueNumber,
		"subject", edition.Subject,
		"generated_by", edition.GeneratedBy,
		"provider", receipt.Provider,
		"detail", receipt.Detail,
	)
	return nil
}

func printUsage() {
	fmt.Println(`The Daily Commonplace — personal daily newsletter server & Cloud Run Job

Usage:
  commonplace serve [--host 127.0.0.1] [--port 8080]
  commonplace job   [--date YYYY-MM-DD] [--to you@example.com] [--dry-run]

Server Endpoints (serve mode):
  GET  /                         Substack-styled HTML preview (?date=YYYY-MM-DD&refresh=true)
  GET  /text                     Plain-text preview
  GET  /api/newsletter           Full newsletter edition as JSON
  GET  /api/sources/{pillar}     Query a single source (art, space, history)
  POST /send                     Generate and send today's edition
  GET  /healthz                  Health check`)
}
