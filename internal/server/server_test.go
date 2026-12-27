package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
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

type fakeSource struct {
	pillar model.Pillar
	title  string
}

func (f fakeSource) Pillar() model.Pillar { return f.pillar }
func (f fakeSource) Fetch(_ context.Context, date time.Time) (model.SourceItem, error) {
	return model.SourceItem{
		Pillar:      f.pillar,
		PillarLabel: string(f.pillar),
		SourceName:  "Test Source",
		Date:        date.Format("2006-01-02"),
		Title:       f.title,
		Summary:     "A fascinating test summary for " + f.title + ".",
		SourceURL:   "https://example.com/" + string(f.pillar),
	}, nil
}

func newTestServer(t *testing.T, authToken string) *Server {
	t.Helper()
	cfg := config.Load()
	cfg.GeminiAPIKey = ""
	cfg.GoogleCloudProject = ""
	cfg.SendAuthToken = authToken
	cfg.EmailTo = "reader@example.com"
	cfg.AllowedSendRecipients = nil
	cfg.DryRunDir = t.TempDir()
	cfg.MailerProvider = "dryrun"

	reg := sources.NewRegistryFromSources(
		fakeSource{pillar: model.PillarArt, title: "Starry Night"},
		fakeSource{pillar: model.PillarSpace, title: "Orion Nebula"},
		fakeSource{pillar: model.PillarHistory, title: "Rosetta Stone"},
	)
	writer := editorial.NewWriter(cfg, nil, nil)
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	ml := mailer.NewDryRunMailer(cfg.DryRunDir)
	svc := service.New(cfg, reg, writer, renderer, ml, nil)
	return New(svc, nil)
}

func TestServer_Endpoints(t *testing.T) {
	srv := newTestServer(t, "secret-token")
	h := srv.Handler()

	// 1. GET /healthz
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(GET /healthz) status = %d, want %d", rec.Code, http.StatusOK)
	}

	// 2. GET / (HTML preview)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?date=2026-11-20", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("ServeHTTP(GET /?date=2026-11-20) status = %d, Content-Type = %q, want 200 text/html", rec.Code, rec.Header().Get("Content-Type"))
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("ServeHTTP(GET /) X-Frame-Options = %q, want %q", got, "DENY")
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
		t.Errorf("ServeHTTP(GET /) Content-Security-Policy = %q, want %q", got, "frame-ancestors 'none'")
	}
	previewHTML := rec.Body.String()
	for _, want := range []string{
		"Starry Night",
		"Send to my inbox",
		"scroll-padding-top: var(--cp-bar-height, 72px);",
		"@media (max-width: 640px)",
		"scroll-padding-top: 0;",
		"position: static;",
		"--cp-bar-height",
		"ResizeObserver",
		"const cpAuthRequired = true;",
		`<a class="cp-btn" href="/api/newsletter?date=2026-11-20" target="_blank" rel="noopener noreferrer">View issue JSON <span aria-hidden="true">&#8599;</span><span class="cp-sr-only"> (opens in new tab)</span></a>`,
		"#commonplace-preview-bar .cp-sr-only",
		"border: 1px solid #8A8177;",
		"color-scheme: dark;",
		"outline: 2px solid #FAF8F5; outline-offset: 2px;",
		`<form class="cp-date-form" method="GET" action="/">`,
		`<label for="cp-date">Issue date</label>`,
		`<input id="cp-date" name="date" type="date" value="2026-11-20">`,
		`<button type="submit">Load</button>`,
		`<span id="cp-status" role="status" aria-live="polite" aria-atomic="true"></span>`,
		`<span id="cp-error" role="alert" aria-live="assertive" aria-atomic="true"></span>`,
		`btn.setAttribute('aria-busy', 'true');`,
		`btn.removeAttribute('aria-busy');`,
		`<a class="cp-skip-link" href="#main-content">Skip to newsletter content</a>`,
		`<nav id="commonplace-preview-bar" aria-label="Preview toolbar">`,
		`<label for="cp-to">Recipient</label>`,
		`<input id="cp-to" type="email" autocomplete="email" value="" placeholder="Default recipient (or enter email)" style="min-width:190px;">`,
		`<main id="main-content" tabindex="-1">`,
	} {
		if !strings.Contains(previewHTML, want) {
			t.Errorf("ServeHTTP(GET /?date=2026-11-20) body missing %q", want)
		}
	}
	for _, forbidden := range []string{`onchange=`, `border: 1px solid #4A453F`, `reader@example.com`} {
		if strings.Contains(previewHTML, forbidden) {
			t.Errorf("ServeHTTP(GET /?date=2026-11-20) body unexpectedly contains %q", forbidden)
		}
	}

	// 2b. GET /text and rendered email HTML must remain free of preview toolbar markup
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/text?date=2026-11-20", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("ServeHTTP(GET /text?date=2026-11-20) status = %d, Content-Type = %q, want 200 text/plain", rec.Code, rec.Header().Get("Content-Type"))
	}
	textBody := rec.Body.String()
	for _, forbidden := range []string{"commonplace-preview-bar", "scroll-padding-top", "--cp-bar-height"} {
		if strings.Contains(textBody, forbidden) {
			t.Errorf("ServeHTTP(GET /text?date=2026-11-20) unexpectedly contains %q", forbidden)
		}
	}

	entry, err := srv.Service.FetchEdition(context.Background(), time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), false)
	if err != nil {
		t.Fatalf("FetchEdition(2026-11-20) error = %v", err)
	}
	for _, forbidden := range []string{"commonplace-preview-bar", "scroll-padding-top", "--cp-bar-height"} {
		if strings.Contains(entry.Rendered.HTML, forbidden) {
			t.Errorf("Rendered email HTML unexpectedly contains %q", forbidden)
		}
	}

	// 3. GET /api/newsletter
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/newsletter?date=2026-11-20", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(GET /api/newsletter?date=2026-11-20) status = %d, want %d", rec.Code, http.StatusOK)
	}
	var ed model.Edition
	if err := json.Unmarshal(rec.Body.Bytes(), &ed); err != nil {
		t.Fatalf("json.Unmarshal(GET /api/newsletter) error = %v", err)
	}
	if len(ed.Sections) != 3 {
		t.Errorf("len(GET /api/newsletter.Sections) = %d, want 3", len(ed.Sections))
	}

	// 4. GET /api/sources/art and unknown pillar
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sources/art?date=2026-11-20", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(GET /api/sources/art) status = %d, want %d", rec.Code, http.StatusOK)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sources/unknown", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("ServeHTTP(GET /api/sources/unknown) status = %d, want %d", rec.Code, http.StatusNotFound)
	}

	// 5. POST /send unauthorized vs authorized
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ServeHTTP(POST /send, no auth) status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20"}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(POST /send, valid auth) status = %d, want %d; body = %q", rec.Code, http.StatusOK, rec.Body.String())
	}
}

func assertNoDryRunFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("os.ReadDir(%q) error = %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no dry-run files in %q, found %d", dir, len(entries))
	}
}

func TestServer_SendHardening(t *testing.T) {
	t.Run("rejects cross-site Sec-Fetch-Site", func(t *testing.T) {
		srv := newTestServer(t, "")
		h := srv.Handler()

		req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20"}`))
		req.Header.Set("Origin", "https://untrusted.example")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d; body = %q", rec.Code, http.StatusForbidden, rec.Body.String())
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)
	})

	t.Run("rejects mismatched Origin header", func(t *testing.T) {
		srv := newTestServer(t, "")
		h := srv.Handler()

		req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20"}`))
		req.Host = "127.0.0.1:8080"
		req.Header.Set("Origin", "https://untrusted.example")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d; body = %q", rec.Code, http.StatusForbidden, rec.Body.String())
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)
	})

	t.Run("rejects non-JSON Content-Type", func(t *testing.T) {
		srv := newTestServer(t, "")
		h := srv.Handler()

		for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
			req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20"}`))
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("Content-Type=%q: status = %d, want %d; body = %q", ct, rec.Code, http.StatusUnsupportedMediaType, rec.Body.String())
			}
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)
	})

	t.Run("rejects URL query parameters on POST /send", func(t *testing.T) {
		srv := newTestServer(t, "")
		h := srv.Handler()

		req := httptest.NewRequest(http.MethodPost, "/send?to=reader@example.com&date=2026-11-20&refresh=true", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d; body = %q", rec.Code, http.StatusBadRequest, rec.Body.String())
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)
	})

	t.Run("rejects empty or invalid JSON body", func(t *testing.T) {
		srv := newTestServer(t, "")
		h := srv.Handler()

		for _, body := range []string{"", "{invalid", `{"unknown":true}`, `{}{}`} {
			req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body=%q: status = %d, want %d; resp = %q", body, rec.Code, http.StatusBadRequest, rec.Body.String())
			}
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)
	})

	t.Run("requires exact Bearer prefix", func(t *testing.T) {
		srv := newTestServer(t, "secret-token")
		h := srv.Handler()

		for _, auth := range []string{"", "secret-token", "bearer secret-token", "Basic secret-token", "Bearer wrong"} {
			req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20"}`))
			req.Header.Set("Content-Type", "application/json")
			if auth != "" {
				req.Header.Set("Authorization", auth)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("Authorization=%q: status = %d, want %d; body = %q", auth, rec.Code, http.StatusUnauthorized, rec.Body.String())
			}
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)
	})

	t.Run("rejects unauthorized to override and allows allowlisted recipient", func(t *testing.T) {
		srv := newTestServer(t, "")
		srv.Service.Config.AllowedSendRecipients = []string{"trusted@example.com"}
		h := srv.Handler()

		// Unauthorized recipient -> 403
		req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20","to":"csrf-marker@example.invalid"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("unauthorized to: status = %d, want %d; body = %q", rec.Code, http.StatusForbidden, rec.Body.String())
		}
		assertNoDryRunFiles(t, srv.Service.Config.DryRunDir)

		// Allowlisted recipient -> 200
		req = httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"date":"2026-11-20","to":"trusted@example.com"}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("allowlisted to: status = %d, want %d; body = %q", rec.Code, http.StatusOK, rec.Body.String())
		}
	})

	t.Run("preview toolbar prefills default recipient and sets cpAuthRequired false when SEND_AUTH_TOKEN is empty", func(t *testing.T) {
		srv := newTestServer(t, "")
		h := srv.Handler()

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?date=2026-11-20", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /: status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"const cpAuthRequired = false;",
			`<input id="cp-to" type="email" autocomplete="email" value="reader@example.com" placeholder="you@example.com" style="min-width:190px;">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("GET / body missing %q", want)
			}
		}
	})
}

type failingSource struct {
	pillar model.Pillar
	err    error
}

func (f failingSource) Pillar() model.Pillar { return f.pillar }
func (f failingSource) Fetch(_ context.Context, _ time.Time) (model.SourceItem, error) {
	return model.SourceItem{}, f.err
}

type timeoutReader struct{}

func (timeoutReader) Read(_ []byte) (int, error) { return 0, os.ErrDeadlineExceeded }
func (timeoutReader) Close() error               { return nil }

func TestServer_SanitizesUpstreamErrorsAndHandlesBodyTimeout(t *testing.T) {
	const leakedSecret = "NASA_KEY_SHOULD_NEVER_LEAK_42"
	secretErr := errors.New("Get https://api.nasa.gov/planetary/apod?api_key=" + leakedSecret + ": connection refused")

	cfg := config.Load()
	cfg.GeminiAPIKey = ""
	cfg.GoogleCloudProject = ""
	cfg.SendAuthToken = ""
	cfg.EmailTo = "reader@example.com"
	cfg.DryRunDir = t.TempDir()
	cfg.MailerProvider = "dryrun"

	reg := sources.NewRegistryFromSources(
		failingSource{pillar: model.PillarArt, err: secretErr},
		failingSource{pillar: model.PillarSpace, err: secretErr},
		failingSource{pillar: model.PillarHistory, err: secretErr},
	)
	writer := editorial.NewWriter(cfg, nil, nil)
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	svc := service.New(cfg, reg, writer, renderer, mailer.NewDryRunMailer(cfg.DryRunDir), nil)
	h := New(svc, nil).Handler()

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/?date=2026-11-20", ""},
		{http.MethodGet, "/text?date=2026-11-20", ""},
		{http.MethodGet, "/api/newsletter?date=2026-11-20", ""},
		{http.MethodGet, "/api/sources/space?date=2026-11-20", ""},
		{http.MethodPost, "/send", `{"date":"2026-11-20"}`},
	}

	for _, tc := range cases {
		var req *http.Request
		if tc.body != "" {
			req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
		} else {
			req = httptest.NewRequest(tc.method, tc.path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%s %s status = %d, want 502", tc.method, tc.path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), leakedSecret) || strings.Contains(rec.Body.String(), "api.nasa.gov") {
			t.Errorf("%s %s leaked upstream details in HTTP error body: %s", tc.method, tc.path, rec.Body.String())
		}
	}

	t.Run("send_body_read_timeout_returns_408", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/send", timeoutReader{})
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestTimeout {
			t.Errorf("POST /send timed-out body status = %d, want 408; body = %q", rec.Code, rec.Body.String())
		}
	})
}
