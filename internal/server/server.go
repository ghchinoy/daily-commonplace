// Package server exposes HTTP endpoints for previewing, inspecting, and sending
// newsletter editions.
package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/service"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

const (
	// maxPastDays is the maximum number of days before today allowed in HTTP date queries.
	maxPastDays = 30
	// maxFutureDays is the maximum number of days after today allowed in HTTP date queries.
	maxFutureDays = 1
)

// Server wraps the HTTP handlers for querying, previewing, and sending the newsletter.
type Server struct {
	Service *service.NewsletterService
	Logger  *slog.Logger
}

// New creates a new HTTP Server.
func New(svc *service.NewsletterService, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		Service: svc,
		Logger:  logger,
	}
}

// Handler returns the configured http.Handler with all routes registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handlePreviewHTML)
	mux.HandleFunc("GET /text", s.handlePreviewText)
	mux.HandleFunc("GET /api/newsletter", s.handleNewsletterJSON)
	mux.HandleFunc("GET /api/sources/{pillar}", s.handleSourceJSON)
	mux.HandleFunc("POST /send", s.handleSend)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	return s.loggingMiddleware(mux)
}

func (s *Server) fetchEditionForRequest(w http.ResponseWriter, r *http.Request, logLabel string) (service.CachedEdition, bool) {
	refresh := parseBoolQuery(r, "refresh")
	if refresh && !s.isAuthorized(r) {
		writeJSONError(w, http.StatusUnauthorized, "missing or invalid bearer token")
		return service.CachedEdition{}, false
	}

	date, err := s.parseDateQuery(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return service.CachedEdition{}, false
	}

	entry, err := s.Service.FetchEdition(r.Context(), date, refresh)
	if err != nil {
		if errors.Is(err, service.ErrRefreshCooldown) {
			writeJSONError(w, http.StatusTooManyRequests, err.Error())
			return service.CachedEdition{}, false
		}
		s.Logger.Error(logLabel+" failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return service.CachedEdition{}, false
	}
	return entry, true
}

func (s *Server) handlePreviewHTML(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.fetchEditionForRequest(w, r, "preview html")
	if !ok {
		return
	}

	minDate, maxDate := s.allowedDateRange()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, injectPreviewToolbar(
		entry.Rendered.HTML,
		entry.Edition,
		s.Service.Config.EmailTo,
		s.Service.Mailer.Name(),
		s.Service.Config.SendAuthToken != "",
		minDate.Format("2006-01-02"),
		maxDate.Format("2006-01-02"),
	))
}

func (s *Server) handlePreviewText(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.fetchEditionForRequest(w, r, "preview text")
	if !ok {
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, entry.Rendered.Text)
}

func (s *Server) handleNewsletterJSON(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.fetchEditionForRequest(w, r, "newsletter json")
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, entry.Edition)
}

func (s *Server) handleSourceJSON(w http.ResponseWriter, r *http.Request) {
	date, err := s.parseDateQuery(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	pillar := model.Pillar(strings.ToLower(strings.TrimSpace(r.PathValue("pillar"))))
	item, err := s.Service.FetchSource(r.Context(), pillar, date)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, sources.ErrUnknownPillar) {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, item)
}

type sendRequest struct {
	Date    string `json:"date"`
	To      string `json:"to"`
	Refresh bool   `json:"refresh"`
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	if !s.isAuthorized(r) {
		writeJSONError(w, http.StatusUnauthorized, "missing or invalid bearer token")
		return
	}

	var body sendRequest
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body)
	}

	dateStr := strings.TrimSpace(r.URL.Query().Get("date"))
	if dateStr == "" {
		dateStr = strings.TrimSpace(body.Date)
	}

	date, err := s.parseDateString(dateStr)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	refresh := parseBoolQuery(r, "refresh") || body.Refresh
	toOverride := strings.TrimSpace(r.URL.Query().Get("to"))
	if toOverride == "" {
		toOverride = strings.TrimSpace(body.To)
	}

	edition, receipt, err := s.Service.SendEdition(r.Context(), date, toOverride, refresh)
	if err != nil {
		if errors.Is(err, service.ErrRefreshCooldown) {
			writeJSONError(w, http.StatusTooManyRequests, err.Error())
			return
		}
		s.Logger.Error("send newsletter failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "sent",
		"issue_date":   edition.IssueDate,
		"issue_number": edition.IssueNumber,
		"subject":      edition.Subject,
		"generated_by": edition.GeneratedBy,
		"receipt":      receipt,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"title":           s.Service.Config.NewsletterTitle,
		"mailer_provider": s.Service.Mailer.Name(),
		"timezone":        s.Service.Config.Location,
	})
}

func (s *Server) isAuthorized(r *http.Request) bool {
	token := s.Service.Config.SendAuthToken
	if token == "" {
		return true
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	provided := strings.TrimPrefix(auth, "Bearer ")
	return subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}

func (s *Server) allowedDateRange() (minDate, maxDate time.Time) {
	today := s.Service.Today()
	todayDate := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	return todayDate.AddDate(0, 0, -maxPastDays), todayDate.AddDate(0, 0, maxFutureDays)
}

func (s *Server) parseDateQuery(r *http.Request) (time.Time, error) {
	return s.parseDateString(strings.TrimSpace(r.URL.Query().Get("date")))
}

func (s *Server) parseDateString(raw string) (time.Time, error) {
	if raw == "" {
		return s.Service.Today(), nil
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q: expected YYYY-MM-DD", raw)
	}
	minDate, maxDate := s.allowedDateRange()
	if parsed.Before(minDate) || parsed.After(maxDate) {
		return time.Time{}, fmt.Errorf("date %q is out of allowed range (%s to %s)", raw, minDate.Format("2006-01-02"), maxDate.Format("2006-01-02"))
	}
	return parsed, nil
}

func parseBoolQuery(r *http.Request, key string) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key)))
	return v == "1" || v == "true" || v == "yes"
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{
		"error": msg,
	})
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.Logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// injectPreviewToolbar adds a sticky browser-only preview bar at the top of GET /
// with date navigation, regenerate, and one-click "Send to my inbox".
// The actual email HTML rendered by Renderer is never modified.
func injectPreviewToolbar(doc string, ed model.Edition, defaultTo, mailerName string, authRequired bool, minDate, maxDate string) string {
	safeDate := html.EscapeString(ed.IssueDate)
	safeGen := html.EscapeString(ed.GeneratedBy)
	safeMailer := html.EscapeString(mailerName)
	safeTo := html.EscapeString(defaultTo)
	safeMin := html.EscapeString(minDate)
	safeMax := html.EscapeString(maxDate)

	regenControl := fmt.Sprintf(`<a class="cp-btn" href="/?date=%s&refresh=true">Regenerate</a>`, safeDate)
	if authRequired {
		regenControl = `<span class="cp-badge" title="Set Authorization: Bearer &lt;SEND_AUTH_TOKEN&gt; to regenerate">Regenerate: auth required</span>`
	}

	toolbar := fmt.Sprintf(`
<style>
  @media print { #commonplace-preview-bar { display: none !important; } }
  #commonplace-preview-bar {
    position: sticky; top: 0; z-index: 9999;
    background: #1A1918; color: #F5F2EC;
    border-bottom: 2px solid #B4532A;
    font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif;
    font-size: 13px; padding: 10px 18px;
    display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px;
  }
  #commonplace-preview-bar .cp-group { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  #commonplace-preview-bar .cp-badge {
    background: #2E2B28; color: #D8CFC4; padding: 3px 8px; border-radius: 999px; font-size: 11px; letter-spacing: 0.3px;
  }
  #commonplace-preview-bar input {
    background: #2B2927; color: #FAF8F5; border: 1px solid #4A453F; border-radius: 4px;
    padding: 5px 8px; font-size: 12px;
  }
  #commonplace-preview-bar button, #commonplace-preview-bar a.cp-btn {
    background: #2E2B28; color: #FAF8F5; border: 1px solid #4A453F; border-radius: 4px;
    padding: 6px 11px; font-size: 12px; font-weight: 600; cursor: pointer; text-decoration: none;
  }
  #commonplace-preview-bar button.cp-primary {
    background: #B4532A; border-color: #B4532A; color: #FFFFFF;
  }
  #commonplace-preview-bar button.cp-primary:hover { background: #9C4420; }
  #commonplace-preview-bar button:disabled { opacity: 0.6; cursor: wait; }
  #cp-status { font-size: 12px; color: #D8CFC4; }
</style>
<div id="commonplace-preview-bar">
  <div class="cp-group">
    <strong style="letter-spacing:0.4px;">Preview Mode</strong>
    <span class="cp-badge">%s</span>
    <span class="cp-badge">mailer: %s</span>
    <input id="cp-date" type="date" value="%s" min="%s" max="%s" aria-label="Issue date" onchange="window.location='/?date='+this.value">
    %s
    <a class="cp-btn" href="/api/newsletter?date=%s" target="_blank">JSON</a>
  </div>
  <div class="cp-group">
    <input id="cp-to" type="email" value="%s" placeholder="you@example.com" aria-label="Recipient email" style="min-width:190px;">
    <button id="cp-send" class="cp-primary" type="button" onclick="cpSendEmail()">Send to my inbox</button>
    <span id="cp-status"></span>
  </div>
</div>
<script>
async function cpSendEmail() {
  const btn = document.getElementById('cp-send');
  const status = document.getElementById('cp-status');
  const to = document.getElementById('cp-to').value.trim();
  const date = document.getElementById('cp-date').value;
  btn.disabled = true;
  status.style.color = '#D8CFC4';
  status.textContent = 'Sending...';
  try {
    const res = await fetch('/send', {
      method: 'POST',
      headers: {'Content-Type': 'application/json'},
      body: JSON.stringify({date, to, refresh: false})
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
    status.style.color = '#8CD19D';
    status.textContent = 'Sent via ' + (data.receipt && data.receipt.provider ? data.receipt.provider : 'mailer') + ' \u2713';
  } catch (err) {
    status.style.color = '#F29B9B';
    status.textContent = 'Error: ' + err.message;
  } finally {
    btn.disabled = false;
  }
}
</script>
`, safeGen, safeMailer, safeDate, safeMin, safeMax, regenControl, safeDate, safeTo)

	if idx := strings.Index(doc, "<body"); idx >= 0 {
		if closeIdx := strings.Index(doc[idx:], ">"); closeIdx >= 0 {
			insertAt := idx + closeIdx + 1
			return doc[:insertAt] + toolbar + doc[insertAt:]
		}
	}
	return toolbar + doc
}
