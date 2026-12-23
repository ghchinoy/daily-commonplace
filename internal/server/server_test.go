package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
	calls  *atomic.Int64
}

func (f fakeSource) Pillar() model.Pillar { return f.pillar }
func (f fakeSource) Fetch(_ context.Context, date time.Time) (model.SourceItem, error) {
	if f.calls != nil {
		f.calls.Add(1)
	}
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

type countingWriter struct {
	inner editorial.Writer
	calls atomic.Int64
}

func (w *countingWriter) Compose(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error) {
	w.calls.Add(1)
	return w.inner.Compose(ctx, date, items)
}

func newTestServer(t *testing.T, authToken string) *Server {
	t.Helper()
	srv, _, _ := newInstrumentedTestServer(t, authToken)
	return srv
}

func newInstrumentedTestServer(t *testing.T, authToken string) (*Server, *atomic.Int64, *countingWriter) {
	t.Helper()
	cfg := config.Load()
	cfg.GeminiAPIKey = ""
	cfg.GoogleCloudProject = ""
	cfg.SendAuthToken = authToken
	cfg.DryRunDir = t.TempDir()
	cfg.MailerProvider = "dryrun"

	var srcCalls atomic.Int64
	reg := sources.NewRegistryFromSources(
		fakeSource{pillar: model.PillarArt, title: "Starry Night", calls: &srcCalls},
		fakeSource{pillar: model.PillarSpace, title: "Orion Nebula", calls: &srcCalls},
		fakeSource{pillar: model.PillarHistory, title: "Rosetta Stone", calls: &srcCalls},
	)
	writer := &countingWriter{inner: editorial.NewWriter(cfg, nil, nil)}
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	ml := mailer.NewDryRunMailer(cfg.DryRunDir)
	svc := service.New(cfg, reg, writer, renderer, ml, nil)
	return New(svc, nil), &srcCalls, writer
}

func TestServer_Endpoints(t *testing.T) {
	srv := newTestServer(t, "secret-token")
	h := srv.Handler()
	today := srv.Service.Today().Format("2006-01-02")

	// 1. GET /healthz
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(GET /healthz) status = %d, want %d", rec.Code, http.StatusOK)
	}

	// 2. GET / (HTML preview)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?date="+today, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("ServeHTTP(GET /?date=%s) status = %d, Content-Type = %q, want 200 text/html", today, rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "Starry Night") {
		t.Errorf("ServeHTTP(GET /?date=%s) body missing %q", today, "Starry Night")
	}
	if !strings.Contains(rec.Body.String(), "Send to my inbox") {
		t.Errorf("ServeHTTP(GET /?date=%s) body missing %q", today, "Send to my inbox")
	}

	// 3. GET /api/newsletter
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/newsletter?date="+today, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(GET /api/newsletter?date=%s) status = %d, want %d", today, rec.Code, http.StatusOK)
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
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sources/art?date="+today, nil))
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
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/send", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ServeHTTP(POST /send, no auth) status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	req := httptest.NewRequest(http.MethodPost, "/send?date="+today, nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(POST /send?date=%s, valid auth) status = %d, want %d; body = %q", today, rec.Code, http.StatusOK, rec.Body.String())
	}
}

func TestServer_DateWindowBounds(t *testing.T) {
	srv, srcCalls, writer := newInstrumentedTestServer(t, "secret-token")
	h := srv.Handler()

	// Part A: 200 distinct year-1800 dates must all return 400 with zero fetches or compose calls.
	start := time.Date(1800, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 200 {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/newsletter?date="+d, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET /api/newsletter?date=%s status = %d, want 400", d, rec.Code)
		}
	}
	if srcCalls.Load() != 0 || writer.calls.Load() != 0 {
		t.Fatalf("out-of-range dates triggered work: srcCalls=%d composeCalls=%d, want 0/0", srcCalls.Load(), writer.calls.Load())
	}

	// POST /send and GET /api/sources/art must also reject out-of-range dates.
	req := httptest.NewRequest(http.MethodPost, "/send?date=1800-01-01", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /send?date=1800-01-01 status = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sources/art?date=1800-01-01", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/sources/art?date=1800-01-01 status = %d, want 400", rec.Code)
	}

	// Exact window boundaries around today: [today-30d, today+1d] accepted; -31d and +2d rejected.
	today := srv.Service.Today()
	todayDate := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)

	cases := []struct {
		offset int
		want   int
	}{
		{-31, http.StatusBadRequest},
		{-30, http.StatusOK},
		{0, http.StatusOK},
		{1, http.StatusOK},
		{2, http.StatusBadRequest},
	}
	for _, tc := range cases {
		d := todayDate.AddDate(0, 0, tc.offset).Format("2006-01-02")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/newsletter?date="+d, nil))
		if rec.Code != tc.want {
			t.Errorf("GET /api/newsletter?date=%s (offset %d) status = %d, want %d", d, tc.offset, rec.Code, tc.want)
		}
	}
}

func TestServer_RefreshAuthenticationAndCooldown(t *testing.T) {
	srv, srcCalls, writer := newInstrumentedTestServer(t, "secret-token")
	h := srv.Handler()
	today := srv.Service.Today().Format("2006-01-02")

	// Part B: unauthenticated refresh=true on GET /, GET /text, GET /api/newsletter must return 401
	// with 0 compose calls and 0 source calls.
	unauthPaths := []string{
		"/?date=2026-06-01&refresh=true",
		"/text?date=2026-06-01&refresh=true",
		"/api/newsletter?date=2026-06-01&refresh=true",
		"/?date=" + today + "&refresh=true",
		"/text?date=" + today + "&refresh=true",
		"/api/newsletter?date=" + today + "&refresh=true",
	}
	for _, p := range unauthPaths {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s status = %d, want 401", p, rec.Code)
		}
	}

	// Missing "Bearer " prefix must also be rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/newsletter?date="+today+"&refresh=true", nil)
	req.Header.Set("Authorization", "secret-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("non-Bearer auth GET refresh status = %d, want 401", rec.Code)
	}

	if srcCalls.Load() != 0 || writer.calls.Load() != 0 {
		t.Fatalf("unauthenticated refresh triggered work: srcCalls=%d composeCalls=%d, want 0/0", srcCalls.Load(), writer.calls.Load())
	}

	// Authenticated refresh succeeds once, then hits per-date cooldown (429).
	req = httptest.NewRequest(http.MethodGet, "/api/newsletter?date="+today+"&refresh=true", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated refresh status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if writer.calls.Load() != 1 {
		t.Fatalf("composeCalls after first authenticated refresh = %d, want 1", writer.calls.Load())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/newsletter?date="+today+"&refresh=true", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("repeated refresh during cooldown status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
	if writer.calls.Load() != 1 {
		t.Fatalf("composeCalls after rate-limited refresh = %d, want 1", writer.calls.Load())
	}
}

func TestServer_PreviewToolbarAuthIndicator(t *testing.T) {
	// With SEND_AUTH_TOKEN set: show auth-required badge instead of unauthenticated refresh link.
	authSrv := newTestServer(t, "secret-token")
	rec := httptest.NewRecorder()
	authSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / (auth configured) status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Regenerate: auth required") {
		t.Errorf("preview toolbar missing auth-required indicator when SEND_AUTH_TOKEN is set")
	}
	if strings.Contains(body, "&refresh=true") {
		t.Errorf("preview toolbar should not expose unauthenticated &refresh=true link when SEND_AUTH_TOKEN is set")
	}

	// Without SEND_AUTH_TOKEN: show clickable Regenerate link.
	localSrv := newTestServer(t, "")
	rec = httptest.NewRecorder()
	localSrv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / (local mode) status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "&refresh=true\">Regenerate</a>") {
		t.Errorf("preview toolbar missing Regenerate link in local mode without SEND_AUTH_TOKEN")
	}
}
