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
	} {
		if !strings.Contains(previewHTML, want) {
			t.Errorf("ServeHTTP(GET /?date=2026-11-20) body missing %q", want)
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
