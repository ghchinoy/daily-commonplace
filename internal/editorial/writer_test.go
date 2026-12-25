package editorial

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sampleItems() []model.SourceItem {
	return []model.SourceItem{
		{
			Pillar:      model.PillarArt,
			PillarLabel: "Art & Culture",
			SourceName:  "Art Institute of Chicago",
			Title:       "Nighthawks",
			Creator:     "Edward Hopper",
			Year:        "1942",
			Summary:     "Four figures sit inside a glowing late-night diner.",
			ImageURL:    "https://www.artic.edu/iiif/2/example/full/843,/0/default.jpg",
			SourceURL:   "https://www.artic.edu/artworks/111628",
		},
		{
			Pillar:      model.PillarSpace,
			PillarLabel: "Space & Science",
			SourceName:  "NASA APOD",
			Title:       "The Pillars of Creation",
			Summary:     "Towering columns of interstellar gas and dust in the Eagle Nebula.",
			ImageURL:    "https://apod.nasa.gov/apod/image/pillars.jpg",
			SourceURL:   "https://apod.nasa.gov/apod/ap261120.html",
		},
		{
			Pillar:      model.PillarHistory,
			PillarLabel: "History & Curiosities",
			SourceName:  "Wikipedia",
			Title:       "Library of Alexandria",
			Summary:     "One of the largest and most significant libraries of the ancient world.",
			SourceURL:   "https://en.wikipedia.org/wiki/Library_of_Alexandria",
		},
	}
}

func TestEditorialWriter_Fallback(t *testing.T) {
	cfg := config.Load()
	cfg.GeminiAPIKey = ""
	cfg.GoogleCloudProject = ""

	w := NewWriter(cfg, nil, nil)
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	ed, err := w.Compose(t.Context(), date, items)
	if err != nil {
		t.Fatalf("Compose(%v, %d items) error = %v", date, len(items), err)
	}
	if ed.GeneratedBy != "template-fallback" {
		t.Errorf("Compose(%v, %d items).GeneratedBy = %q, want %q", date, len(items), ed.GeneratedBy, "template-fallback")
	}
	if len(ed.Sections) != 3 {
		t.Fatalf("len(Compose(%v, %d items).Sections) = %d, want 3", date, len(items), len(ed.Sections))
	}
	if ed.ReadTimeMin < 2 {
		t.Errorf("Compose(%v, %d items).ReadTimeMin = %d, want >= 2", date, len(items), ed.ReadTimeMin)
	}
}

func TestEditorialWriter_GeminiMock(t *testing.T) {
	var gotAPIKeyHeader, gotRequestURL string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotAPIKeyHeader = r.Header.Get("x-goog-api-key")
			gotRequestURL = r.URL.String()
			body := `{
				"candidates": [{
					"content": {
						"parts": [{
							"text": "{\"subject\":\"Light in Dark Rooms\",\"preview_text\":\"A diner, a nebula, and an ancient library.\",\"opening_title\":\"Keeping the Lamp Lit\",\"opening_note\":[\"Three small sanctuaries of light against the dark.\"],\"sections\":[{\"pillar\":\"art\",\"eyebrow\":\"I. ART & CULTURE\",\"headline\":\"Hopper's Quiet Aquarium of Light\",\"kicker\":\"Edward Hopper · 1942\",\"body_paragraphs\":[\"Hopper paints solitude without loneliness.\"],\"takeaway\":\"Notice there is no visible door into the diner.\",\"go_deeper_label\":\"View at the Art Institute\"}],\"closing_note\":\"Carry a little light into your afternoon.\"}"
						}]
					}
				}]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	cfg := config.Load()
	cfg.GeminiAPIKey = "test-key"
	cfg.GeminiModel = "gemini-2.5-flash"

	w := NewWriter(cfg, client, nil)
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	ed, err := w.Compose(t.Context(), date, items)
	if err != nil {
		t.Fatalf("Compose(%v, %d items) error = %v", date, len(items), err)
	}
	if !strings.HasPrefix(ed.GeneratedBy, "gemini-api:") {
		t.Errorf("Compose(%v, %d items).GeneratedBy = %q, want prefix %q", date, len(items), ed.GeneratedBy, "gemini-api:")
	}
	if ed.Subject != "Light in Dark Rooms" {
		t.Errorf("Compose(%v, %d items).Subject = %q, want %q", date, len(items), ed.Subject, "Light in Dark Rooms")
	}
	wantURL := "https://www.artic.edu/artworks/111628"
	if ed.Sections[0].GoDeeperURL != wantURL {
		t.Errorf("Compose(%v, %d items).Sections[0].GoDeeperURL = %q, want %q", date, len(items), ed.Sections[0].GoDeeperURL, wantURL)
	}
	if gotAPIKeyHeader != "test-key" {
		t.Errorf("x-goog-api-key header = %q, want %q", gotAPIKeyHeader, "test-key")
	}
	if strings.Contains(gotRequestURL, "test-key") || strings.Contains(gotRequestURL, "key=") {
		t.Errorf("Gemini request URL %q unexpectedly contains API key query parameter", gotRequestURL)
	}
}

func TestEditorialWriter_RedactsSecretsOnTransportError(t *testing.T) {
	const secretKey = "SUPER_SECRET_GEMINI_KEY_12345"
	client := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp: connection refused")
		}),
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	cfg := config.Load()
	cfg.GeminiAPIKey = secretKey
	cfg.GeminiModel = "gemini-2.5-flash"

	w := NewWriter(cfg, client, logger)
	w.GeminiBaseURL = "https://generativelanguage.googleapis.com/v1beta?extra=secret"
	ed, err := w.Compose(t.Context(), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), sampleItems())
	if err != nil {
		t.Fatalf("Compose() unexpected error on fallback: %v", err)
	}
	if ed.GeneratedBy != "template-fallback" {
		t.Errorf("GeneratedBy = %q, want %q", ed.GeneratedBy, "template-fallback")
	}
	if strings.Contains(logBuf.String(), secretKey) || strings.Contains(logBuf.String(), "extra=secret") {
		t.Errorf("warning log leaked secret or query parameters: %s", logBuf.String())
	}
}

func TestBuildEditorialPrompt_CompactProjection(t *testing.T) {
	items := sampleItems()
	items[0].ImageAlt = "Four figures inside a glowing diner"
	items[0].ImageCaption = "Edward Hopper, 1942"
	items[0].Date = "2026-11-20"
	items[0].Metadata = map[string]string{"iiif_id": "secret-unused-meta"}
	items[1].IsVideo = true
	items[1].VideoURL = "https://www.youtube.com/watch?v=example1234"
	items[2].Highlights = []string{"1969: Apollo 12"}

	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	prompt, err := buildEditorialPrompt("The Daily Commonplace", date, items)
	if err != nil {
		t.Fatalf("buildEditorialPrompt() error = %v", err)
	}

	for _, want := range []string{
		`"pillar":"art"`,
		`"source_name":"Art Institute of Chicago"`,
		`"title":"Nighthawks"`,
		`"creator":"Edward Hopper"`,
		`"year":"1942"`,
		`"highlights":["1969: Apollo 12"]`,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("buildEditorialPrompt() missing compact editorial field %q", want)
		}
	}
	for _, forbidden := range []string{
		`"image_url"`,
		`"image_alt"`,
		`"image_caption"`,
		`"is_video"`,
		`"video_url"`,
		`"source_url"`,
		`"pillar_label"`,
		`"metadata"`,
		"secret-unused-meta",
	} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("buildEditorialPrompt() unexpectedly serialized unused field %q", forbidden)
		}
	}
}

func mockGeminiOKResponse() *http.Response {
	body := `{
		"candidates": [{
			"content": {
				"parts": [{
					"text": "{\"subject\":\"Light in Dark Rooms\",\"preview_text\":\"A diner, a nebula, and an ancient library.\",\"opening_title\":\"Keeping the Lamp Lit\",\"opening_note\":[\"Three small sanctuaries of light against the dark.\"],\"sections\":[{\"pillar\":\"art\",\"eyebrow\":\"I. ART & CULTURE\",\"headline\":\"Hopper's Quiet Aquarium of Light\",\"kicker\":\"Edward Hopper · 1942\",\"body_paragraphs\":[\"Hopper paints solitude without loneliness.\"],\"takeaway\":\"Notice there is no visible door into the diner.\",\"go_deeper_label\":\"View at the Art Institute\"}],\"closing_note\":\"Carry a little light into your afternoon.\"}"
				}]
			}
		}]
	}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func vertexTestConfig() config.Config {
	cfg := config.Load()
	cfg.GeminiAPIKey = ""
	cfg.GoogleCloudProject = "test-project"
	cfg.GoogleCloudLocation = "global"
	cfg.GeminiModel = "gemini-2.5-flash"
	return cfg
}

func TestEditorialWriter_VertexTokenCacheReuse(t *testing.T) {
	var metadataCalls atomic.Int32
	var vertexCalls atomic.Int32

	client := &http.Client{
		Timeout: 60 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == metadataTokenURL {
				if got := r.Header.Get("Metadata-Flavor"); got != "Google" {
					t.Errorf("Metadata-Flavor header = %q, want %q", got, "Google")
				}
				metadataCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"tok-1","expires_in":3599}`)),
				}, nil
			}
			if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
				t.Errorf("Authorization header = %q, want %q", got, "Bearer tok-1")
			}
			vertexCalls.Add(1)
			return mockGeminiOKResponse(), nil
		}),
	}

	now := time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC)
	w := NewWriter(vertexTestConfig(), client, nil)
	w.now = func() time.Time { return now }

	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	for i := range 5 {
		ed, err := w.Compose(t.Context(), date, items)
		if err != nil {
			t.Fatalf("Compose call %d error = %v", i+1, err)
		}
		if ed.GeneratedBy != "vertex-ai:gemini-2.5-flash" {
			t.Errorf("Compose call %d GeneratedBy = %q, want %q", i+1, ed.GeneratedBy, "vertex-ai:gemini-2.5-flash")
		}
	}

	if got := metadataCalls.Load(); got != 1 {
		t.Errorf("metadata token calls = %d, want 1", got)
	}
	if got := vertexCalls.Load(); got != 5 {
		t.Errorf("vertex calls = %d, want 5", got)
	}
}

func TestEditorialWriter_VertexTokenExpiryRefresh(t *testing.T) {
	var metadataCalls atomic.Int32
	var lastAuth atomic.Value

	client := &http.Client{
		Timeout: 60 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == metadataTokenURL {
				n := metadataCalls.Add(1)
				body := fmt.Sprintf(`{"access_token":"tok-%d","expires_in":3599}`, n)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			}
			lastAuth.Store(r.Header.Get("Authorization"))
			return mockGeminiOKResponse(), nil
		}),
	}

	current := time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC)
	w := NewWriter(vertexTestConfig(), client, nil)
	w.now = func() time.Time { return current }

	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	// Initial fetch caches tok-1 until t0 + (3599 - 60)s = t0 + 3539s.
	if _, err := w.Compose(t.Context(), date, items); err != nil {
		t.Fatalf("initial Compose error = %v", err)
	}
	if got := lastAuth.Load().(string); got != "Bearer tok-1" {
		t.Fatalf("initial Authorization = %q, want %q", got, "Bearer tok-1")
	}

	// 1 second before refresh window: still valid, reuses tok-1.
	current = current.Add(3538 * time.Second)
	if _, err := w.Compose(t.Context(), date, items); err != nil {
		t.Fatalf("pre-expiry Compose error = %v", err)
	}
	if got := metadataCalls.Load(); got != 1 {
		t.Fatalf("metadata calls before refresh window = %d, want 1", got)
	}
	if got := lastAuth.Load().(string); got != "Bearer tok-1" {
		t.Fatalf("pre-expiry Authorization = %q, want %q", got, "Bearer tok-1")
	}

	// At the 60-second refresh buffer: must refresh to tok-2.
	current = current.Add(1 * time.Second)
	if _, err := w.Compose(t.Context(), date, items); err != nil {
		t.Fatalf("post-expiry Compose error = %v", err)
	}
	if got := metadataCalls.Load(); got != 2 {
		t.Fatalf("metadata calls at refresh window = %d, want 2", got)
	}
	if got := lastAuth.Load().(string); got != "Bearer tok-2" {
		t.Fatalf("refreshed Authorization = %q, want %q", got, "Bearer tok-2")
	}
}

func TestEditorialWriter_VertexTokenShortExpiryNotCached(t *testing.T) {
	for _, expiresIn := range []int{0, -10, 60} {
		t.Run(fmt.Sprintf("expires_in_%d", expiresIn), func(t *testing.T) {
			var metadataCalls atomic.Int32
			client := &http.Client{
				Timeout: 60 * time.Second,
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.String() == metadataTokenURL {
						n := metadataCalls.Add(1)
						body := fmt.Sprintf(`{"access_token":"short-tok-%d","expires_in":%d}`, n, expiresIn)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(body)),
						}, nil
					}
					return mockGeminiOKResponse(), nil
				}),
			}

			now := time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC)
			w := NewWriter(vertexTestConfig(), client, nil)
			w.now = func() time.Time { return now }

			date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
			items := sampleItems()

			for i := range 2 {
				ed, err := w.Compose(t.Context(), date, items)
				if err != nil {
					t.Fatalf("Compose call %d error = %v", i+1, err)
				}
				if ed.GeneratedBy != "vertex-ai:gemini-2.5-flash" {
					t.Errorf("Compose call %d GeneratedBy = %q, want %q", i+1, ed.GeneratedBy, "vertex-ai:gemini-2.5-flash")
				}
			}
			if got := metadataCalls.Load(); got != 2 {
				t.Errorf("metadata calls for expires_in=%d: got %d, want 2", expiresIn, got)
			}
		})
	}
}

func TestEditorialWriter_VertexTokenConcurrentAccess(t *testing.T) {
	var metadataCalls atomic.Int32
	client := &http.Client{
		Timeout: 60 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == metadataTokenURL {
				metadataCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"concurrent-tok","expires_in":3599}`)),
				}, nil
			}
			if got := r.Header.Get("Authorization"); got != "Bearer concurrent-tok" {
				return nil, fmt.Errorf("unexpected Authorization header %q", got)
			}
			return mockGeminiOKResponse(), nil
		}),
	}

	w := NewWriter(vertexTestConfig(), client, nil)
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	const workers = 10
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ed, err := w.Compose(t.Context(), date, items)
			if err != nil {
				errs <- err
				return
			}
			if ed.GeneratedBy != "vertex-ai:gemini-2.5-flash" {
				errs <- fmt.Errorf("GeneratedBy = %q, want %q", ed.GeneratedBy, "vertex-ai:gemini-2.5-flash")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Subsequent concurrent wave must reuse the cached token with zero extra metadata calls.
	beforeWarm := metadataCalls.Load()
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := w.Compose(t.Context(), date, items); err != nil {
				t.Errorf("warm concurrent Compose error = %v", err)
			}
		}()
	}
	wg.Wait()
	if afterWarm := metadataCalls.Load(); afterWarm != beforeWarm {
		t.Errorf("metadata calls during warm concurrent wave increased from %d to %d", beforeWarm, afterWarm)
	}
}

func TestEditorialWriter_VertexTokenTimeoutFallback(t *testing.T) {
	var shouldStall atomic.Bool
	shouldStall.Store(true)
	var observedRemaining time.Duration

	client := &http.Client{
		Timeout: 60 * time.Second,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == metadataTokenURL {
				if shouldStall.Load() {
					deadline, ok := r.Context().Deadline()
					if !ok {
						t.Errorf("metadata request missing context deadline")
					} else {
						observedRemaining = time.Until(deadline)
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"recovered-tok","expires_in":3599}`)),
				}, nil
			}
			if got := r.Header.Get("Authorization"); got != "Bearer recovered-tok" {
				return nil, fmt.Errorf("unexpected Authorization header %q", got)
			}
			return mockGeminiOKResponse(), nil
		}),
	}

	w := NewWriter(vertexTestConfig(), client, nil)
	if got := w.metadataTokenTimeoutDuration(); got != metadataTokenTimeout {
		t.Fatalf("default metadataTokenTimeoutDuration() = %v, want %v", got, metadataTokenTimeout)
	}
	const testTimeout = 30 * time.Millisecond
	w.metadataTimeout = testTimeout
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	start := time.Now()
	ed, err := w.Compose(t.Context(), date, items)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Compose on metadata timeout error = %v", err)
	}
	if ed.GeneratedBy != "template-fallback" {
		t.Errorf("Compose on metadata timeout GeneratedBy = %q, want %q", ed.GeneratedBy, "template-fallback")
	}
	if observedRemaining <= 0 || observedRemaining > testTimeout+25*time.Millisecond {
		t.Errorf("metadata request context remaining = %v, want within (0, %v]", observedRemaining, testTimeout)
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("Compose on metadata timeout took %v, want fast fallback (< 500ms)", elapsed)
	}

	// Cache must remain clean after timeout so a subsequent call recovers via Vertex AI.
	shouldStall.Store(false)
	ed, err = w.Compose(t.Context(), date, items)
	if err != nil {
		t.Fatalf("Compose after recovery error = %v", err)
	}
	if ed.GeneratedBy != "vertex-ai:gemini-2.5-flash" {
		t.Errorf("Compose after recovery GeneratedBy = %q, want %q", ed.GeneratedBy, "vertex-ai:gemini-2.5-flash")
	}
}
