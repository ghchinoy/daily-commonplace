package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

type countingSource struct {
	pillar model.Pillar
	calls  *atomic.Int64
	gate   <-chan struct{}
}

func (s countingSource) Pillar() model.Pillar { return s.pillar }

func (s countingSource) Fetch(ctx context.Context, date time.Time) (model.SourceItem, error) {
	s.calls.Add(1)
	if s.gate != nil {
		select {
		case <-s.gate:
		case <-ctx.Done():
			return model.SourceItem{}, ctx.Err()
		}
	}
	return model.SourceItem{
		Pillar:      s.pillar,
		PillarLabel: string(s.pillar),
		SourceName:  "Test Source",
		Date:        date.Format("2006-01-02"),
		Title:       fmt.Sprintf("%s-%s", s.pillar, date.Format("2006-01-02")),
		Summary:     "Summary text.",
		SourceURL:   "https://example.com/" + string(s.pillar),
	}, nil
}

type countingWriter struct {
	calls atomic.Int64
}

func (w *countingWriter) Compose(_ context.Context, date time.Time, items []model.SourceItem) (model.Edition, error) {
	n := w.calls.Add(1)
	sections := make([]model.Section, 0, len(items))
	for _, it := range items {
		sections = append(sections, model.Section{
			Pillar:            it.Pillar,
			Eyebrow:           it.PillarLabel,
			Headline:          it.Title,
			BodyParagraphs:    []string{it.Summary},
			GoDeeperURL:       it.SourceURL,
			SourceAttribution: it.SourceName,
			Raw:               it,
		})
	}
	return model.Edition{
		IssueDate:   date.Format("2006-01-02"),
		Subject:     fmt.Sprintf("Edition %s #%d", date.Format("2006-01-02"), n),
		GeneratedBy: "test-writer",
		Sections:    sections,
	}, nil
}

func newTestService(t *testing.T, cfg config.Config, gate <-chan struct{}) (*NewsletterService, *atomic.Int64, *countingWriter) {
	t.Helper()
	var srcCalls atomic.Int64
	reg := sources.NewRegistryFromSources(
		countingSource{pillar: model.PillarArt, calls: &srcCalls, gate: gate},
		countingSource{pillar: model.PillarSpace, calls: &srcCalls, gate: gate},
		countingSource{pillar: model.PillarHistory, calls: &srcCalls, gate: gate},
	)
	writer := &countingWriter{}
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	ml := mailer.NewDryRunMailer(t.TempDir())
	svc := New(cfg, reg, writer, renderer, ml, nil)
	return svc, &srcCalls, writer
}

func TestNewsletterService_BoundedLRUCache(t *testing.T) {
	cfg := config.Config{
		CacheMaxEntries: 4,
		CacheTTL:        time.Hour,
		RefreshCooldown: time.Minute,
	}
	svc, _, writer := newTestService(t, cfg, nil)

	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := range 6 {
		d := base.AddDate(0, 0, i)
		if _, err := svc.FetchEdition(context.Background(), d, false); err != nil {
			t.Fatalf("FetchEdition(%s) error = %v", d.Format("2006-01-02"), err)
		}
		if got := svc.CacheLen(); got > 4 {
			t.Fatalf("CacheLen() = %d, exceeds max 4", got)
		}
	}
	if got := svc.CacheLen(); got != 4 {
		t.Fatalf("CacheLen() = %d, want 4", got)
	}
	if got := writer.calls.Load(); got != 6 {
		t.Fatalf("writer calls = %d, want 6", got)
	}

	// Days 2..5 should be cached; access day 2 first so it becomes MRU.
	for _, offset := range []int{2, 3, 4, 5} {
		if _, err := svc.FetchEdition(context.Background(), base.AddDate(0, 0, offset), false); err != nil {
			t.Fatalf("FetchEdition(cached offset %d) error = %v", offset, err)
		}
	}
	if got := writer.calls.Load(); got != 6 {
		t.Fatalf("writer calls after cache hits = %d, want 6", got)
	}

	// Touch day 2 so day 3 becomes LRU, then insert day 6 -> day 3 must be evicted while day 2 stays.
	if _, err := svc.FetchEdition(context.Background(), base.AddDate(0, 0, 2), false); err != nil {
		t.Fatalf("FetchEdition(day 2) error = %v", err)
	}
	if _, err := svc.FetchEdition(context.Background(), base.AddDate(0, 0, 6), false); err != nil {
		t.Fatalf("FetchEdition(day 6) error = %v", err)
	}
	if got := writer.calls.Load(); got != 7 {
		t.Fatalf("writer calls after day 6 = %d, want 7", got)
	}

	// Day 2 should still be a cache hit.
	if _, err := svc.FetchEdition(context.Background(), base.AddDate(0, 0, 2), false); err != nil {
		t.Fatalf("FetchEdition(day 2 recheck) error = %v", err)
	}
	if got := writer.calls.Load(); got != 7 {
		t.Fatalf("expected day 2 to remain cached, writer calls = %d, want 7", got)
	}

	// Day 3 (evicted) should trigger a fresh build.
	if _, err := svc.FetchEdition(context.Background(), base.AddDate(0, 0, 3), false); err != nil {
		t.Fatalf("FetchEdition(day 3 recheck) error = %v", err)
	}
	if got := writer.calls.Load(); got != 8 {
		t.Fatalf("expected evicted day 3 to rebuild, writer calls = %d, want 8", got)
	}
}

func TestNewsletterService_CacheTTLExpiration(t *testing.T) {
	cfg := config.Config{
		CacheMaxEntries: 8,
		CacheTTL:        5 * time.Minute,
		RefreshCooldown: time.Minute,
	}
	svc, _, writer := newTestService(t, cfg, nil)

	current := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return current }
	date := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	if _, err := svc.FetchEdition(context.Background(), date, false); err != nil {
		t.Fatalf("FetchEdition(initial) error = %v", err)
	}
	current = current.Add(4 * time.Minute)
	if _, err := svc.FetchEdition(context.Background(), date, false); err != nil {
		t.Fatalf("FetchEdition(before TTL) error = %v", err)
	}
	if got := writer.calls.Load(); got != 1 {
		t.Fatalf("writer calls before TTL = %d, want 1", got)
	}

	current = current.Add(2 * time.Minute) // 6m total > 5m TTL
	if _, err := svc.FetchEdition(context.Background(), date, false); err != nil {
		t.Fatalf("FetchEdition(after TTL) error = %v", err)
	}
	if got := writer.calls.Load(); got != 2 {
		t.Fatalf("writer calls after TTL = %d, want 2", got)
	}
}

func TestNewsletterService_InFlightCoalescing(t *testing.T) {
	gate := make(chan struct{})
	cfg := config.Config{
		CacheMaxEntries: 8,
		CacheTTL:        time.Hour,
		RefreshCooldown: time.Minute,
	}
	svc, srcCalls, writer := newTestService(t, cfg, gate)
	date := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	subjects := make(chan string, workers)

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			entry, err := svc.FetchEdition(context.Background(), date, false)
			if err != nil {
				errs <- err
				return
			}
			subjects <- entry.Edition.Subject
		}()
	}

	// Wait until the first request has entered the source fetch, then release all.
	deadline := time.Now().Add(2 * time.Second)
	for srcCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(gate)
	wg.Wait()
	close(errs)
	close(subjects)

	for err := range errs {
		t.Fatalf("concurrent FetchEdition error = %v", err)
	}
	if got := writer.calls.Load(); got != 1 {
		t.Fatalf("concurrent writer calls = %d, want 1", got)
	}
	if got := srcCalls.Load(); got != 3 {
		t.Fatalf("concurrent source calls = %d, want 3 (one per pillar)", got)
	}
	if len(subjects) != workers {
		t.Fatalf("received %d subjects, want %d", len(subjects), workers)
	}
}

func TestNewsletterService_RefreshCooldown(t *testing.T) {
	cfg := config.Config{
		CacheMaxEntries: 8,
		CacheTTL:        time.Hour,
		RefreshCooldown: time.Minute,
	}
	svc, _, writer := newTestService(t, cfg, nil)

	current := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return current }
	date := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	// Initial non-refresh build populates cache.
	if _, err := svc.FetchEdition(context.Background(), date, false); err != nil {
		t.Fatalf("initial FetchEdition error = %v", err)
	}
	// First forced refresh succeeds.
	if _, err := svc.FetchEdition(context.Background(), date, true); err != nil {
		t.Fatalf("first refresh FetchEdition error = %v", err)
	}
	// Immediate second refresh is rate-limited.
	_, err := svc.FetchEdition(context.Background(), date, true)
	if !errors.Is(err, ErrRefreshCooldown) {
		t.Fatalf("second refresh error = %v, want ErrRefreshCooldown", err)
	}
	if got := writer.calls.Load(); got != 2 {
		t.Fatalf("writer calls during cooldown = %d, want 2", got)
	}

	// After cooldown elapses, refresh succeeds again.
	current = current.Add(61 * time.Second)
	if _, err := svc.FetchEdition(context.Background(), date, true); err != nil {
		t.Fatalf("refresh after cooldown error = %v", err)
	}
	if got := writer.calls.Load(); got != 3 {
		t.Fatalf("writer calls after cooldown = %d, want 3", got)
	}
}
