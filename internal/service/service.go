// Package service orchestrates concurrent source fetching, editorial synthesis,
// rendering, in-memory caching, and newsletter delivery.
package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/editorial"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

// ErrRefreshCooldown is returned when a forced refresh is requested for a date
// before its cooldown window has elapsed.
var ErrRefreshCooldown = errors.New("refresh rate limited for this date")

// CachedEdition stores a generated edition along with its pre-rendered HTML and text.
type CachedEdition struct {
	Edition  model.Edition
	Rendered render.Rendered
}

type inflightCall struct {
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

	now             func() time.Time
	refreshCooldown time.Duration

	mu          sync.Mutex
	cache       *editionCache
	inflight    map[string]*inflightCall
	lastRefresh map[string]time.Time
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
	cooldown := cfg.RefreshCooldown
	if cooldown <= 0 {
		cooldown = DefaultRefreshCooldown
	}
	return &NewsletterService{
		Config:          cfg,
		Sources:         srcs,
		Writer:          writer,
		Renderer:        renderer,
		Mailer:          ml,
		Logger:          logger,
		now:             time.Now,
		refreshCooldown: cooldown,
		cache:           newEditionCache(cfg.CacheMaxEntries, cfg.CacheTTL),
		inflight:        make(map[string]*inflightCall),
		lastRefresh:     make(map[string]time.Time),
	}
}

func (s *NewsletterService) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Today returns the current date in the configured timezone.
func (s *NewsletterService) Today() time.Time {
	return s.currentTime().In(s.Config.LoadLocation())
}

// CacheLen returns the number of editions currently stored in the bounded cache.
func (s *NewsletterService) CacheLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cache.len()
}

// FetchSource fetches a single public source pillar for the given date.
func (s *NewsletterService) FetchSource(ctx context.Context, pillar model.Pillar, date time.Time) (model.SourceItem, error) {
	return s.Sources.FetchOne(ctx, pillar, date)
}

// FetchEdition returns a generated and rendered Edition for date, using the
// bounded in-memory LRU cache unless refresh is true. Concurrent requests for
// the same date share a single in-flight build.
func (s *NewsletterService) FetchEdition(ctx context.Context, date time.Time, refresh bool) (CachedEdition, error) {
	key := date.Format("2006-01-02")

	cached, waitCall, ownCall, err := s.acquireEditionSlot(key, refresh)
	if err != nil {
		return CachedEdition{}, err
	}
	if waitCall != nil {
		select {
		case <-waitCall.done:
			return waitCall.entry, waitCall.err
		case <-ctx.Done():
			return CachedEdition{}, ctx.Err()
		}
	}
	if ownCall == nil {
		s.Logger.Info("serving cached newsletter edition",
			"date", key,
			"subject", cached.Edition.Subject,
			"generated_by", cached.Edition.GeneratedBy,
		)
		return cached, nil
	}

	defer func() {
		s.mu.Lock()
		delete(s.inflight, key)
		s.mu.Unlock()
		close(ownCall.done)
	}()

	entry, buildErr := s.buildEdition(ctx, date, key, refresh)
	ownCall.entry = entry
	ownCall.err = buildErr

	if buildErr == nil {
		s.mu.Lock()
		s.cache.set(key, entry, s.currentTime())
		s.mu.Unlock()
	}
	return entry, buildErr
}

func (s *NewsletterService) acquireEditionSlot(key string, refresh bool) (cached CachedEdition, waitCall *inflightCall, ownCall *inflightCall, err error) {
	now := s.currentTime()

	s.mu.Lock()
	defer s.mu.Unlock()

	if !refresh {
		if entry, ok := s.cache.get(key, now); ok {
			return entry, nil, nil, nil
		}
	}

	if existing, ok := s.inflight[key]; ok {
		return CachedEdition{}, existing, nil, nil
	}

	if refresh && s.refreshCooldown > 0 {
		if last, ok := s.lastRefresh[key]; ok {
			if elapsed := now.Sub(last); elapsed < s.refreshCooldown {
				remaining := (s.refreshCooldown - elapsed).Round(time.Second)
				if remaining < time.Second {
					remaining = time.Second
				}
				return CachedEdition{}, nil, nil, fmt.Errorf("%w: try again in %s", ErrRefreshCooldown, remaining)
			}
		}
		s.pruneRefreshHistoryLocked(now)
		s.lastRefresh[key] = now
	}

	call := &inflightCall{done: make(chan struct{})}
	s.inflight[key] = call
	return CachedEdition{}, nil, call, nil
}

func (s *NewsletterService) pruneRefreshHistoryLocked(now time.Time) {
	for k, ts := range s.lastRefresh {
		if now.Sub(ts) >= s.refreshCooldown {
			delete(s.lastRefresh, k)
		}
	}
}

func (s *NewsletterService) buildEdition(ctx context.Context, date time.Time, key string, refresh bool) (CachedEdition, error) {
	start := time.Now()
	s.Logger.Info("generating newsletter edition", "date", key, "refresh", refresh)

	fetchStart := time.Now()
	items, err := s.Sources.FetchAll(ctx, date)
	if err != nil {
		if len(items) == 0 {
			return CachedEdition{}, fmt.Errorf("fetch sources: %w", err)
		}
		// Partial success: log warning and continue with available pillars.
		s.Logger.Warn("partial source fetch failure; continuing with available pillars",
			"date", key,
			"available", len(items),
			"error", err,
		)
	}
	for _, it := range items {
		s.Logger.Info("fetched source",
			"pillar", it.Pillar,
			"source", it.SourceName,
			"title", it.Title,
			"image_url", it.ImageURL,
			"source_url", it.SourceURL,
			"is_video", it.IsVideo,
		)
	}
	s.Logger.Info("sources fetched", "count", len(items), "duration_ms", time.Since(fetchStart).Milliseconds())

	composeStart := time.Now()
	edition, err := s.Writer.Compose(ctx, date, items)
	if err != nil {
		return CachedEdition{}, fmt.Errorf("compose edition: %w", err)
	}
	s.Logger.Info("editorial composed",
		"generated_by", edition.GeneratedBy,
		"subject", edition.Subject,
		"read_time_min", edition.ReadTimeMin,
		"duration_ms", time.Since(composeStart).Milliseconds(),
	)

	rendered, err := s.Renderer.Render(edition)
	if err != nil {
		return CachedEdition{}, fmt.Errorf("render edition: %w", err)
	}

	s.Logger.Info("edition ready",
		"date", key,
		"html_bytes", len(rendered.HTML),
		"total_duration_ms", time.Since(start).Milliseconds(),
	)

	return CachedEdition{
		Edition:  edition,
		Rendered: rendered,
	}, nil
}

// SendEdition generates (or loads from cache) the Edition for date and delivers it via Mailer.
func (s *NewsletterService) SendEdition(ctx context.Context, date time.Time, toOverride string, refresh bool) (model.Edition, mailer.Receipt, error) {
	entry, err := s.FetchEdition(ctx, date, refresh)
	if err != nil {
		return model.Edition{}, mailer.Receipt{}, err
	}

	recipient := s.Config.EmailTo
	if toOverride != "" {
		recipient = toOverride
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
