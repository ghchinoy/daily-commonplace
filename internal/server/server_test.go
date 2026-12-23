package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	if !strings.Contains(rec.Body.String(), "Starry Night") {
		t.Errorf("ServeHTTP(GET /?date=2026-11-20) body missing %q", "Starry Night")
	}
	if !strings.Contains(rec.Body.String(), "Send to my inbox") {
		t.Errorf("ServeHTTP(GET /?date=2026-11-20) body missing %q", "Send to my inbox")
	}
	wantJSONLink := `<a class="cp-btn" href="/api/newsletter?date=2026-11-20" target="_blank" rel="noopener noreferrer">View issue JSON <span aria-hidden="true">&#8599;</span><span class="cp-sr-only"> (opens in new tab)</span></a>`
	if !strings.Contains(rec.Body.String(), wantJSONLink) {
		t.Errorf("ServeHTTP(GET /?date=2026-11-20) body missing accessible JSON link %q", wantJSONLink)
	}
	if !strings.Contains(rec.Body.String(), "#commonplace-preview-bar .cp-sr-only") {
		t.Errorf("ServeHTTP(GET /?date=2026-11-20) body missing scoped .cp-sr-only style")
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
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/send", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ServeHTTP(POST /send, no auth) status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}

	req := httptest.NewRequest(http.MethodPost, "/send?date=2026-11-20", nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP(POST /send?date=2026-11-20, valid auth) status = %d, want %d; body = %q", rec.Code, http.StatusOK, rec.Body.String())
	}
}
