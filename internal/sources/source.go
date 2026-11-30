// Package sources fetches daily public-knowledge items concurrently from the
// Art Institute of Chicago, NASA APOD, and Wikimedia REST APIs.
package sources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

// ErrUnknownPillar is returned when a requested pillar is not registered.
var ErrUnknownPillar = errors.New("unknown source pillar")

// Source fetches a single daily item for one learning pillar.
type Source interface {
	Pillar() model.Pillar
	Fetch(ctx context.Context, date time.Time) (model.SourceItem, error)
}

// Registry manages the configured public content sources.
type Registry struct {
	ordered []Source
	byID    map[model.Pillar]Source
}

// NewRegistry builds the default 3-pillar source registry.
func NewRegistry(cfg config.Config, client *http.Client) *Registry {
	if client == nil {
		client = &http.Client{Timeout: cfg.HTTPTimeout}
	}
	list := []Source{
		NewArticSource(client, cfg.WikimediaUserAgent),
		NewNASASource(client, cfg.NASAAPIKey),
		NewWikipediaSource(client, cfg.WikimediaUserAgent),
	}
	return NewRegistryFromSources(list...)
}

// NewRegistryFromSources creates a registry from explicit Source implementations (useful in tests).
func NewRegistryFromSources(srcs ...Source) *Registry {
	byID := make(map[model.Pillar]Source, len(srcs))
	for _, s := range srcs {
		byID[s.Pillar()] = s
	}
	return &Registry{
		ordered: srcs,
		byID:    byID,
	}
}

// FetchOne fetches a single pillar by ID ("art", "space", "history").
func (r *Registry) FetchOne(ctx context.Context, pillar model.Pillar, date time.Time) (model.SourceItem, error) {
	src, ok := r.byID[pillar]
	if !ok {
		return model.SourceItem{}, fmt.Errorf("%w %q (valid: art, space, history)", ErrUnknownPillar, pillar)
	}
	return src.Fetch(ctx, date)
}

// FetchAll fetches all registered sources concurrently and returns them in canonical order.
func (r *Registry) FetchAll(ctx context.Context, date time.Time) ([]model.SourceItem, error) {
	type result struct {
		idx  int
		item model.SourceItem
		err  error
	}

	results := make([]result, len(r.ordered))
	var wg sync.WaitGroup
	for i, src := range r.ordered {
		wg.Add(1)
		go func(idx int, s Source) {
			defer wg.Done()
			item, err := s.Fetch(ctx, date)
			results[idx] = result{idx: idx, item: item, err: err}
		}(i, src)
	}
	wg.Wait()

	items := make([]model.SourceItem, 0, len(r.ordered))
	var errs []string
	for _, res := range results {
		if res.err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", r.ordered[res.idx].Pillar(), res.err))
			continue
		}
		items = append(items, res.item)
	}

	if len(errs) > 0 {
		return items, fmt.Errorf("one or more sources failed: %s", strings.Join(errs, "; "))
	}
	return items, nil
}
