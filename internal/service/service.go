// Package service orchestrates concurrent source fetching, editorial synthesis,
// rendering, in-memory caching, and newsletter delivery.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/editorial"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

const defaultGenerationTimeout = 90 * time.Second

// CachedEdition stores a generated edition along with its pre-rendered HTML and text.
type CachedEdition struct {
	Edition  model.Edition
	Rendered render.Rendered
}

type inFlightEdition struct {
	done  chan struct{}
	entry CachedEdition
	err   error
}

// NewsletterService orchestrates fetching, editorial synthesis, rendering,
// caching, and delivery.
type NewsletterService struct {
	Config   config.Config
	Sources  *sources.Registry
	Writer   editorial.Writer
	Renderer *render.Renderer
	Mailer   mailer.Mailer
	Logger   *slog.Logger

	// GenerationTimeout bounds detached in-flight edition builds so a stalled
	// upstream cannot leak a background goroutine. Defaults to 90s when <= 0.
	GenerationTimeout time.Duration

	mu       sync.RWMutex
	cache    map[string]CachedEdition
	inFlight map[string]*inFlightEdition
}

// New creates a NewsletterService.
func New(
	cfg config.Config,
	srcs *sources.Registry,
	writer editorial.Writer,
	renderer *render.Renderer,
	ml mailer.Mailer,
	logger *slog.Logger,
) *NewsletterService {
	if logger == nil {
		logger = slog.Default()
	}
	return &NewsletterService{
		Config:            cfg,
		Sources:           srcs,
		Writer:            writer,
		Renderer:          renderer,
		Mailer:            ml,
		Logger:            logger,
		GenerationTimeout: defaultGenerationTimeout,
		cache:             make(map[string]CachedEdition),
		inFlight:          make(map[string]*inFlightEdition),
	}
}

func (s *NewsletterService) logger() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s *NewsletterService) generationTimeout() time.Duration {
	if s.GenerationTimeout > 0 {
		return s.GenerationTimeout
	}
	return defaultGenerationTimeout
}

// Today returns the current date in the configured timezone.
func (s *NewsletterService) Today() time.Time {
	return time.Now().In(s.Config.LoadLocation())
}

// FetchSource fetches a single public source pillar for the given date.
func (s *NewsletterService) FetchSource(ctx context.Context, pillar model.Pillar, date time.Time) (model.SourceItem, error) {
	return s.Sources.FetchOne(ctx, pillar, date)
}

// FetchEdition returns a generated and rendered Edition for date, using the
// in-memory cache unless refresh is true. Concurrent cold-cache callers for
// the same date share a single in-flight build.
func (s *NewsletterService) FetchEdition(ctx context.Context, date time.Time, refresh bool) (CachedEdition, error) {
	key := date.Format("2006-01-02")

	if !refresh {
		s.mu.RLock()
		cached, ok := s.cache[key]
		s.mu.RUnlock()
		if ok {
			s.logCacheHit(key, cached)
			return cached, nil
		}
	}

	cached, hit, call, err := s.getOrStartInFlight(ctx, key, date, refresh)
	if err != nil {
		return CachedEdition{}, err
	}
	if hit {
		s.logCacheHit(key, cached)
		return cached, nil
	}

	select {
	case <-call.done:
		return call.entry, call.err
	case <-ctx.Done():
		return CachedEdition{}, ctx.Err()
	}
}

func (s *NewsletterService) logCacheHit(key string, cached CachedEdition) {
	s.logger().Info("serving cached newsletter edition",
		"date", key,
		"subject", cached.Edition.Subject,
		"generated_by", cached.Edition.GeneratedBy,
	)
}

func (s *NewsletterService) getOrStartInFlight(
	ctx context.Context,
	key string,
	date time.Time,
	refresh bool,
) (CachedEdition, bool, *inFlightEdition, error) {
	s.mu.Lock()
	if !refresh {
		if cached, ok := s.cache[key]; ok {
			s.mu.Unlock()
			return cached, true, nil, nil
		}
		if existing, ok := s.inFlight[key]; ok {
			s.mu.Unlock()
			return CachedEdition{}, false, existing, nil
		}
	}

	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return CachedEdition{}, false, nil, err
	}

	call := &inFlightEdition{done: make(chan struct{})}
	if s.inFlight == nil {
		s.inFlight = make(map[string]*inFlightEdition)
	}
	s.inFlight[key] = call
	s.mu.Unlock()

	genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.generationTimeout())
	go s.runInFlight(genCtx, cancel, key, date, refresh, call)

	return CachedEdition{}, false, call, nil
}

func (s *NewsletterService) runInFlight(
	ctx context.Context,
	cancel context.CancelFunc,
	key string,
	date time.Time,
	refresh bool,
	call *inFlightEdition,
) {
	defer cancel()
	defer func() {
		if r := recover(); r != nil {
			call.err = fmt.Errorf("edition generation panicked: %v", r)
		}
		s.mu.Lock()
		if call.err == nil {
			if s.cache == nil {
				s.cache = make(map[string]CachedEdition)
			}
			s.cache[key] = call.entry
		}
		if s.inFlight[key] == call {
			delete(s.inFlight, key)
		}
		s.mu.Unlock()
		close(call.done)
	}()

	call.entry, call.err = s.generateEdition(ctx, key, date, refresh)
}

func (s *NewsletterService) generateEdition(ctx context.Context, key string, date time.Time, refresh bool) (CachedEdition, error) {
	log := s.logger()
	start := time.Now()
	log.Info("generating newsletter edition", "date", key, "refresh", refresh)

	fetchStart := time.Now()
	items, err := s.Sources.FetchAll(ctx, date)
	if err != nil {
		if len(items) == 0 {
			return CachedEdition{}, fmt.Errorf("fetch sources: %w", err)
		}
		// Partial success: log warning and continue with available pillars.
		log.Warn("partial source fetch failure; continuing with available pillars",
			"date", key,
			"available", len(items),
			"error", err,
		)
	}
	for _, it := range items {
		log.Info("fetched source",
			"pillar", it.Pillar,
			"source", it.SourceName,
			"title", it.Title,
			"image_url", it.ImageURL,
			"source_url", it.SourceURL,
			"is_video", it.IsVideo,
		)
	}
	log.Info("sources fetched", "count", len(items), "duration_ms", time.Since(fetchStart).Milliseconds())

	composeStart := time.Now()
	edition, err := s.Writer.Compose(ctx, date, items)
	if err != nil {
		return CachedEdition{}, fmt.Errorf("compose edition: %w", err)
	}
	log.Info("editorial composed",
		"generated_by", edition.GeneratedBy,
		"subject", edition.Subject,
		"read_time_min", edition.ReadTimeMin,
		"duration_ms", time.Since(composeStart).Milliseconds(),
	)

	rendered, err := s.Renderer.Render(edition)
	if err != nil {
		return CachedEdition{}, fmt.Errorf("render edition: %w", err)
	}

	log.Info("edition ready",
		"date", key,
		"html_bytes", len(rendered.HTML),
		"total_duration_ms", time.Since(start).Milliseconds(),
	)

	return CachedEdition{
		Edition:  edition,
		Rendered: rendered,
	}, nil
}

// ErrRecipientNotAllowed is returned when an HTTP caller attempts to override the
// recipient email to an address not permitted by EMAIL_TO or ALLOWED_SEND_RECIPIENTS.
var ErrRecipientNotAllowed = errors.New("recipient not allowed")

// SendEdition generates (or loads from cache) the Edition for date and delivers it via Mailer.
func (s *NewsletterService) SendEdition(ctx context.Context, date time.Time, toOverride string, refresh bool) (model.Edition, mailer.Receipt, error) {
	entry, err := s.FetchEdition(ctx, date, refresh)
	if err != nil {
		return model.Edition{}, mailer.Receipt{}, err
	}

	recipient := s.Config.EmailTo
	if trimmed := strings.TrimSpace(toOverride); trimmed != "" {
		recipient = trimmed
	}

	receipt, err := s.Mailer.Send(ctx, mailer.Message{
		From:      s.Config.EmailFrom,
		To:        recipient,
		Subject:   entry.Edition.Subject,
		HTML:      entry.Rendered.HTML,
		Text:      entry.Rendered.Text,
		IssueDate: entry.Edition.IssueDate,
	})
	if err != nil {
		return entry.Edition, mailer.Receipt{}, fmt.Errorf("send edition: %w", err)
	}

	s.Logger.Info("newsletter delivered",
		"date", entry.Edition.IssueDate,
		"subject", entry.Edition.Subject,
		"provider", receipt.Provider,
		"to", receipt.To,
		"id", receipt.ID,
	)

	return entry.Edition, receipt, nil
}

// ResolveAllowedRecipient validates an HTTP recipient override against EMAIL_TO
// and ALLOWED_SEND_RECIPIENTS, returning EMAIL_TO when toOverride is empty.
func (s *NewsletterService) ResolveAllowedRecipient(toOverride string) (string, error) {
	override := strings.TrimSpace(toOverride)
	if override == "" {
		return s.Config.EmailTo, nil
	}
	if s.isRecipientAllowed(override) {
		return override, nil
	}
	return "", fmt.Errorf("%w: %q is not in EMAIL_TO or ALLOWED_SEND_RECIPIENTS", ErrRecipientNotAllowed, override)
}

func (s *NewsletterService) isRecipientAllowed(candidate string) bool {
	if s.Config.EmailTo != "" && strings.EqualFold(candidate, s.Config.EmailTo) {
		return true
	}
	for _, allowed := range s.Config.AllowedSendRecipients {
		if strings.EqualFold(candidate, strings.TrimSpace(allowed)) {
			return true
		}
	}
	return false
}
